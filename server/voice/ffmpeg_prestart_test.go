package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const ffmpegPrestartTestLongInput = 30 * 22050 * 2

func TestFFmpegPrestartHelper(t *testing.T) {
	mode := os.Getenv("VASILIY_TEST_FFMPEG_MODE")
	if mode == "" {
		return
	}
	if marker := os.Getenv("VASILIY_TEST_FFMPEG_MARKER"); marker != "" {
		if err := os.WriteFile(marker, nil, 0600); err != nil {
			os.Exit(2)
		}
	}
	switch mode {
	case "duplex":
		// Force stdout beyond pipe capacity before reading anything on stdin.
		if _, err := os.Stdout.Write(bytes.Repeat([]byte{0x3d}, 128<<10)); err != nil {
			os.Exit(3)
		}
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			os.Exit(4)
		}
	case "no-input":
		// Produce valid output and exit without draining stdin.
		if _, err := os.Stdout.Write([]byte{0x04, 0x12}); err != nil {
			os.Exit(5)
		}
	case "overflow":
		// Exit cleanly so os/exec reports the writer error, rather than the
		// deliberate broken stdout pipe from the output limit.
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			os.Exit(6)
		}
		_, _ = os.Stdout.Write(make([]byte, speechOutputByteLimit+2))
	case "failed":
		os.Exit(7)
	case "block":
		time.Sleep(time.Minute)
	default:
		os.Exit(8)
	}
	os.Exit(0)
}

func ffmpegPrestartHelper(ctx context.Context, mode, marker string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFFmpegPrestartHelper$")
	cmd.Env = append(os.Environ(), "VASILIY_TEST_FFMPEG_MODE="+mode,
		"VASILIY_TEST_FFMPEG_MARKER="+marker, "GORACE=atexit_sleep_ms=0")
	return cmd
}

func waitFFmpegPrestartMarker(ctx context.Context, marker string) error {
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(marker); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func requireReapedFFmpegPrestart(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if cmd.ProcessState == nil {
		t.Fatal("filter child was not waited on")
	}
}

func TestFFmpegPrestartDuplexBeforeSynthesis(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	marker := filepath.Join(t.TempDir(), "started")
	cmd := ffmpegPrestartHelper(ctx, "duplex", marker)
	pcm := bytes.Repeat([]byte{0x2d}, 256<<10)
	calls := 0
	got, err := renderSpeechPrestart(ctx, cmd, func(ctx context.Context) ([]byte, error) {
		calls++
		return pcm, waitFFmpegPrestartMarker(ctx, marker)
	})
	if err != nil {
		t.Fatal(err)
	}
	want := append(bytes.Repeat([]byte{0x3d}, 128<<10), pcm...)
	if calls != 1 || !bytes.Equal(got, want) {
		t.Fatalf("synthesis calls=%d, output bytes=%d, want=%d", calls, len(got), len(want))
	}
	requireReapedFFmpegPrestart(t, cmd)
}

func TestFFmpegPrestartCleansUpFailures(t *testing.T) {
	synthErr := errors.New("test synthesis failure")
	for _, tc := range []struct {
		name, mode string
		pcm        []byte
		err        error
	}{
		{name: "synthesis fails after filter started", mode: "block", err: synthErr},
		{name: "odd input is rejected", mode: "block", pcm: []byte{0}},
		{name: "process fails", mode: "failed", pcm: []byte{0, 0}},
		{name: "output cap is enforced", mode: "overflow", pcm: []byte{0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			marker := filepath.Join(t.TempDir(), "started")
			cmd := ffmpegPrestartHelper(ctx, tc.mode, marker)
			out, err := renderSpeechPrestart(ctx, cmd, func(ctx context.Context) ([]byte, error) {
				if err := waitFFmpegPrestartMarker(ctx, marker); err != nil {
					return nil, err
				}
				return tc.pcm, tc.err
			})
			if err == nil || out != nil || errors.Is(err, context.DeadlineExceeded) ||
				(tc.err != nil && !errors.Is(err, tc.err)) {
				t.Fatalf("expected prompt failure, got %d bytes, %v", len(out), err)
			}
			requireReapedFFmpegPrestart(t, cmd)
		})
	}
}

func TestFFmpegPrestartCancellationWithBlockedInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	marker := filepath.Join(t.TempDir(), "started")
	cmd := ffmpegPrestartHelper(ctx, "block", marker)
	out, err := renderSpeechPrestart(ctx, cmd, func(ctx context.Context) ([]byte, error) {
		if err := waitFFmpegPrestartMarker(ctx, marker); err != nil {
			return nil, err
		}
		timer := time.AfterFunc(30*time.Millisecond, cancel)
		t.Cleanup(func() { timer.Stop() })
		return make([]byte, ffmpegPrestartTestLongInput), nil
	})
	if !errors.Is(err, context.Canceled) || out != nil {
		t.Fatalf("cancellation: got %d bytes, %v", len(out), err)
	}
	requireReapedFFmpegPrestart(t, cmd)
}

func TestFFmpegPrestartStartFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(t.TempDir(), "no-executable"))
	called := false
	out, err := renderSpeechPrestart(ctx, cmd, func(context.Context) ([]byte, error) {
		called = true
		return []byte{0, 0}, nil
	})
	if err == nil || out != nil || called {
		t.Fatalf("failed command should not run synthesis: %v %v %t", out, err, called)
	}
}

func TestFFmpegPrestartCleanStdinEarlyClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := ffmpegPrestartHelper(ctx, "no-input", "")
	out, err := renderSpeechPrestart(ctx, cmd, func(context.Context) ([]byte, error) {
		return make([]byte, ffmpegPrestartTestLongInput), nil
	})
	if err != nil || !bytes.Equal(out, []byte{0x04, 0x12}) {
		t.Fatalf("expected clean early filter exit, got %v, %v", out, err)
	}
	requireReapedFFmpegPrestart(t, cmd)
}

func TestFFmpegPrestartPCMParity(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg required for exact PCM parity")
	}
	for _, tc := range []struct {
		mood, style string
		samples     int
	}{
		{"neutral", "", 22050 / 2},
		{"neutral", "warm", 22050 / 2},
		{"curious", "expressive", 22050 / 2},
		{"surprised", "expressive", 22050 / 2},
		{"sleepy", "expressive", 22050 / 2},
		{"sleepy", "expressive", ffmpegPrestartTestLongInput / 2},
	} {
		t.Run(tc.mood+"_"+tc.style, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			pcm := make([]byte, 2*tc.samples)
			for i := range tc.samples {
				sample := int16(24000 * math.Sin(float64(i)*2*math.Pi*233/22050))
				binary.LittleEndian.PutUint16(pcm[2*i:], uint16(sample))
			}
			legacy := speechFilterCommand(ctx, tc.mood, tc.style)
			legacy.Stdin = bytes.NewReader(pcm)
			want, err := legacy.Output()
			if err != nil {
				t.Fatal(err)
			}
			got, err := renderSpeechPrestart(ctx, speechFilterCommand(ctx, tc.mood, tc.style),
				func(context.Context) ([]byte, error) { return pcm, nil })
			if err != nil {
				t.Fatal(err)
			}
			if len(want) == 0 || !bytes.Equal(got, want) {
				t.Fatalf("filtered PCM mismatch: got %d bytes, want %d", len(got), len(want))
			}
		})
	}
}
