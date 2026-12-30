package main

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"
)

func TestLivePackets(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	out := make(chan spokenChunk, 8)
	done := make(chan error, 1)
	go func() {
		done <- encodeLive(context.Background(), r, 9600, "привет", "happy", func(c spokenChunk) error { out <- c; return nil })
	}()
	go func() { w.Write(make([]byte, 7680)) }()
	select {
	case c := <-out:
		if len(c.packets) != 4 || c.text != "привет" {
			t.Fatal("bad prefix")
		}
	case <-time.After(time.Second):
		t.Fatal("waited for full waveform")
	}
	go func() { w.Write(make([]byte, 1920)); w.Close() }()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 {
		t.Fatal("missing tail")
	}
	if c := <-out; c.text != "" || len(c.packets) != 1 {
		t.Fatal("duplicate event")
	}
	for _, n := range []int64{0, 5, 16000 * 51, 1920} {
		if encodeLive(context.Background(), bytes.NewReader([]byte{1, 2}), n, "x", "neutral", func(spokenChunk) error { return nil }) == nil {
			t.Fatal("accepted bad PCM", n)
		}
	}
}

func TestStreamFallback(t *testing.T) {
	for _, started := range []bool{false, true} {
		calls := 0
		err := withStreamFallback(func(send func(spokenChunk) error) error {
			if started {
				send(spokenChunk{})
			}
			return io.ErrUnexpectedEOF
		}, func(spokenChunk) error { return nil }, func() error { calls++; return nil })
		if started && (calls != 0 || err != io.ErrUnexpectedEOF) || !started && (calls != 1 || err != nil) {
			t.Fatalf("started=%v fallback=%d err=%v", started, calls, err)
		}
	}
}
