package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

const speechOutputByteLimit = 25 * 16000 * 2

func speechFilterCommand(ctx context.Context, mood, style string) *exec.Cmd {
	return exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-f", "s16le", "-ar", strconv.Itoa(speechRate(mood, style)), "-ac", "1", "-i", "pipe:0", "-t", "25", "-ar", "16000", "-af", "volume=4dB,alimiter=limit=0.85:level=0:latency=1", "-f", "s16le", "pipe:1")
}

type boundedSpeechOutput struct{ buf bytes.Buffer }

func (b *boundedSpeechOutput) Write(p []byte) (int, error) {
	if len(p) > speechOutputByteLimit-b.buf.Len() {
		return 0, errors.New("speech filter exceeded PCM output limit")
	}
	return b.buf.Write(p)
}

// renderSpeechPrestart overlaps filter startup with the one existing synthesis
// call. ff must be created with this context; if it is canceled while stdin is
// blocked, CommandContext kills the child and the write is unblocked.
// Keep os/exec in charge of concurrently draining stdout. Treat stderr as a
// discard sink rather than accumulating potentially unbounded diagnostics.
func renderSpeechPrestart(ctx context.Context, ff *exec.Cmd, synth func(context.Context) ([]byte, error)) ([]byte, error) {
	var stdout boundedSpeechOutput
	ff.Stdout = &stdout
	ff.WaitDelay = time.Second
	stdin, err := ff.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := ff.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	var inputClosed, waited bool
	defer func() {
		if !inputClosed {
			_ = stdin.Close()
		}
		if !waited {
			_ = ff.Process.Kill()
			_ = ff.Wait()
		}
	}()
	speechPCM, err := synth(ctx)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The warm worker already caps its response; retain the legacy PCM
	// handling for valid longer cold-Piper output. Write without copying it.
	if len(speechPCM) == 0 || len(speechPCM)%2 != 0 {
		return nil, errors.New("invalid speech filter input")
	}
	// FFmpeg can close stdin early at the 25 second output cap, e.g. when the
	// same bytes are interpreted at a slower clock. Preserve Cmd.Output's
	// behavior: an EPIPE is not a failure if the filter itself exits cleanly.
	if _, err := stdin.Write(speechPCM); err != nil && !errors.Is(err, syscall.EPIPE) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	err = stdin.Close()
	inputClosed = true
	if err != nil {
		return nil, err
	}
	err = ff.Wait()
	waited = true
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return stdout.buf.Bytes(), nil
}
