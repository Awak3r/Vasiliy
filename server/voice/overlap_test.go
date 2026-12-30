package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"
)

func TestOverlapSpeech(t *testing.T) {
	for _, fail := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "cat")
		data := bytes.Repeat([]byte{1, 2, 3, 4}, 65536)
		problem := errors.New("no speech")
		raw, warm, err := convertSpeech(cmd, func() ([]byte, bool, error) {
			if cmd.Process == nil {
				t.Error("converter not started during synthesis")
			}
			if fail {
				return nil, false, problem
			}
			return data, true, nil
		})
		if cmd.ProcessState == nil {
			t.Fatal("converter not reaped")
		}
		if fail {
			if !errors.Is(err, problem) || warm || len(raw) != 0 {
				t.Fatal("lost synthesis error")
			}
		} else if err != nil || !warm || !bytes.Equal(data, raw) {
			t.Fatalf("PCM mismatch %v", err)
		}
	}
}

func TestOverlapFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	for _, rate := range []string{"22050", "20400"} {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		data := bytes.Repeat([]byte{1, 2, 3, 4}, 25*22050/2)
		cmd := func() *exec.Cmd {
			return exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-f", "s16le", "-ar", rate, "-ac", "1", "-i", "pipe:0", "-t", "25", "-ar", "16000", "-af", "volume=4dB,alimiter=limit=0.85:level=0:latency=1", "-f", "s16le", "pipe:1")
		}
		old := cmd()
		old.Stdin = bytes.NewReader(data)
		want, err := old.Output()
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := convertSpeech(cmd(), func() ([]byte, bool, error) { return data, true, nil })
		if err != nil || len(want) == 0 || !bytes.Equal(got, want) {
			t.Fatalf("rate=%s: %v got=%d want=%d", rate, err, len(got), len(want))
		}
	}
}
