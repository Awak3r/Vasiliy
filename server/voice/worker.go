package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"time"
)

func worker(ctx context.Context, route string, data []byte, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", "http://127.0.0.1:8794/"+route, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	r, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, errors.New("worker unavailable")
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || len(b) == 0 || int64(len(b)) > limit {
		return nil, errors.New("invalid worker response")
	}
	return b, nil
}

func speechFrame(pcm []int16, reset bool) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	data, err := binary.Append(nil, binary.LittleEndian, pcm)
	if err != nil {
		return false, err
	}
	route := "vad"
	if reset {
		route = "start"
	}
	out, err := worker(ctx, route, data, 1)
	return string(out) == "1", err
}

func vadFallback() { log.Print("Silero unavailable; energy fallback for this turn") }

// The flag distinguishes the selected worker voice from the emergency CLI.
func synthPCM(ctx context.Context, text string) ([]byte, bool, error) {
	if os.Getenv("VOICE_WORKER") == "1" {
		deadline, cancel := context.WithTimeout(ctx, 10*time.Second)
		b, err := worker(deadline, "speak", []byte(text), 25*22050*2)
		cancel()
		if err == nil && len(b)%2 == 0 {
			return b, true, nil
		}
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		log.Print("speech worker unavailable; CLI fallback")
	}
	pcm, err := coldPiper(ctx, text)
	return pcm, false, err
}

// One explicit, time-limited microphone check in private tmpfs; no normal recording.
func diagnosticSample(pcm []int16) {
	const dir = "/run/vasiliy-mic/"
	info, err := os.Stat(dir + "arm")
	if err != nil || len(pcm) == 0 || time.Since(info.ModTime()) > 90*time.Second || os.Remove(dir+"arm") != nil {
		return
	}
	b, err := binary.Append(nil, binary.LittleEndian, pcm)
	if err != nil {
		return
	}
	f, err := os.OpenFile(dir+"sample.part", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	_, err = f.Write(b)
	closeErr := f.Close()
	if err == nil && closeErr == nil {
		os.Rename(dir+"sample.part", dir+"sample.pcm")
	}
	time.AfterFunc(5*time.Minute, func() { os.Remove(dir + "sample.pcm"); os.Remove(dir + "sample.part") })
}
