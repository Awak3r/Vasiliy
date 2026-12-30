package main

/*
#include <stdint.h>
void *opus_encoder_create(int,int,int,int *);
void opus_encoder_destroy(void *);
int opus_encode(void *, const int16_t *, int, unsigned char *, int);
*/
import "C"
import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
	"unsafe"
)

func encodeLive(ctx context.Context, r io.Reader, n int64, text, mood string, send func(spokenChunk) error) error {
	if n <= 0 || n%2 != 0 || n > 25*32000 {
		return errors.New("invalid stream size")
	}
	var status C.int
	opus := C.opus_encoder_create(16000, 1, 2048, &status)
	if opus == nil {
		return errors.New("opus")
	}
	defer C.opus_encoder_destroy(opus)
	chunk := spokenChunk{text: text, mood: mood}
	var packet [1275]byte
	for n > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		var buf [1920]byte
		size := min(n, int64(len(buf)))
		if _, err := io.ReadFull(r, buf[:size]); err != nil {
			return err
		}
		n -= size
		var frame [960]int16
		for i := range frame {
			frame[i] = int16(binary.LittleEndian.Uint16(buf[i*2:]))
		}
		k := C.opus_encode(opus, (*C.int16_t)(unsafe.Pointer(&frame[0])), 960, (*C.uchar)(unsafe.Pointer(&packet[0])), 1275)
		if k <= 0 {
			return errors.New("bad opus")
		}
		chunk.packets = append(chunk.packets, bytes.Clone(packet[:k]))
		if len(chunk.packets) == 4 || n == 0 {
			if err := send(chunk); err != nil {
				return err
			}
			chunk = spokenChunk{mood: mood}
		}
	}
	return nil
}
func livePhrase(ctx context.Context, text, mood string, send func(spokenChunk) error) error {
	t := time.Now()
	job, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(job, "POST", "http://127.0.0.1:8794/stream", strings.NewReader(text))
	if err != nil {
		return err
	}
	r, err := client.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return errors.New("stream unavailable")
	}
	first := true
	return encodeLive(job, r.Body, r.ContentLength, text, mood, func(c spokenChunk) error {
		if first {
			log.Printf("voice synthesis %v", time.Since(t))
			first = false
		}
		return send(c)
	})
}

// Retry only before playback. Replaying a partial sentence would repeat words.
func withStreamFallback(stream func(func(spokenChunk) error) error, send func(spokenChunk) error, fallback func() error) error {
	started := false
	err := stream(func(c spokenChunk) error { started = true; return send(c) })
	if err != nil && !started {
		log.Print("voice: stream unavailable, retrying whole sentence")
		return fallback()
	}
	return err
}
