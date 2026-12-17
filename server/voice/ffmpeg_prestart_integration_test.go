package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"
)

const prestartTestFlag = "VOICE_FFMPEG_PRESTART"

func prestartTestTransport(t *testing.T, sentence opusPlaybackSentence, delay time.Duration) {
	t.Helper()
	opusPlaybackTransport(t, []opusPlaybackSentence{sentence})
	next := client
	if delay == 0 {
		return
	}
	client = &http.Client{Timeout: next.Timeout, Transport: offlineTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "127.0.0.1:8794" && r.URL.Path == "/speak" && !offlineDelay(r.Context(), delay) {
			r.Body.Close()
			return nil, r.Context().Err()
		}
		return next.Transport.RoundTrip(r)
	})}
	t.Cleanup(func() { client = next })
}

func TestFFmpegPrestartExactPCM(t *testing.T) {
	for _, c := range []struct {
		mood, style string
		duration    time.Duration
	}{
		{"neutral", "", 170 * time.Millisecond},
		{"happy", "expressive", 730 * time.Millisecond},
		{"sad", "expressive", 730 * time.Millisecond},
		{"neutral", "warm", 730 * time.Millisecond},
	} {
		t.Run(c.mood+"/"+c.style, func(t *testing.T) {
			const sentence = "Синтетическая фраза."
			prestartTestTransport(t, opusPlaybackSentence{c.mood, sentence, c.duration}, 0)
			var pcm [2][]int16
			var opus [2][][]byte
			for arm := range pcm {
				t.Setenv(prestartTestFlag, strconv.Itoa(arm))
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				data, err := renderSpeech(ctx, sentence, c.mood, c.style)
				cancel()
				if err != nil || len(data) == 0 {
					t.Fatalf("arm %d cannot render speech: %v", arm, err)
				}
				pcm[arm] = data
				if err := encodeAudio(data, func(p []byte) error {
					opus[arm] = append(opus[arm], bytes.Clone(p))
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(pcm[0], pcm[1]) || !slices.EqualFunc(opus[0], opus[1], bytes.Equal) {
				t.Fatalf("PCM or encoded packet mismatch, samples=%d/%d packets=%d/%d", len(pcm[0]), len(pcm[1]), len(opus[0]), len(opus[1]))
			}
		})
	}
}

func TestFFmpegPrestartWireContract(t *testing.T) {
	t.Setenv(prestartTestFlag, "1")
	TestOpusPlaybackWireContract(t)
	TestOpusPlaybackContextCancel(t)
}

func assertPrestartChildReaped(t *testing.T, command *exec.Cmd) {
	t.Helper()
	if command.Process == nil || command.ProcessState == nil {
		t.Fatal("expected a started and reaped child")
	}
	if err := command.Process.Signal(syscall.Signal(0)); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("child is not marked reaped: %v", err)
	}
}

func TestFFmpegPrestartChildCleanup(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("child lifecycle integration requires FFmpeg")
	}
	t.Run("synth-error", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := speechFilterCommand(ctx, "neutral", "")
		synthErr := errors.New("fixture TTS failure")
		pcm, err := renderSpeechPrestart(ctx, cmd, func(context.Context) ([]byte, error) { return nil, synthErr })
		if !errors.Is(err, synthErr) || len(pcm) != 0 {
			t.Fatalf("got bytes=%d err=%v", len(pcm), err)
		}
		assertPrestartChildReaped(t, cmd)
	})
	t.Run("context-cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cmd := speechFilterCommand(ctx, "neutral", "")
		pcm, err := renderSpeechPrestart(ctx, cmd, func(job context.Context) ([]byte, error) {
			cancel()
			<-job.Done()
			return nil, job.Err()
		})
		if !errors.Is(err, context.Canceled) || len(pcm) != 0 {
			t.Fatalf("got bytes=%d err=%v", len(pcm), err)
		}
		assertPrestartChildReaped(t, cmd)
	})
	t.Run("invalid-filter", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "ffmpeg", "-definitely-invalid-vasiliy-fixture")
		pcm, err := renderSpeechPrestart(ctx, cmd, func(context.Context) ([]byte, error) { return make([]byte, 32768), nil })
		if err == nil || len(pcm) != 0 {
			t.Fatalf("failed filter returned bytes=%d err=%v", len(pcm), err)
		}
		assertPrestartChildReaped(t, cmd)
	})
}

func prestartFirstVoice(t *testing.T, trace opusPlaybackTrace) time.Time {
	t.Helper()
	d, err := newDecoder(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	for i, p := range trace.pkts {
		if _, err := d.feed(p, false); err != nil {
			t.Fatal(err)
		}
		for _, sample := range d.samples {
			if sample > 400 || sample < -400 {
				return trace.packetTimes[i]
			}
		}
		d.samples = d.samples[:0]
	}
	t.Fatal("missing decoded signal in startup packets")
	return time.Time{}
}

func TestFFmpegPrestartPairedTiming(t *testing.T) {
	raw := os.Getenv("VASILIY_FFMPEG_PRESTART_PAIRS")
	if raw == "" {
		t.Skip("set VASILIY_FFMPEG_PRESTART_PAIRS for timed loopback A/B")
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 30 {
		t.Fatalf("invalid pair count %q", raw)
	}
	q := func(d []time.Duration, percentile int) float64 {
		values := slices.Clone(d)
		slices.Sort(values)
		return float64(values[(len(values)*percentile+99)/100-1]) / float64(time.Millisecond)
	}
	for _, delay := range []time.Duration{80 * time.Millisecond, 150 * time.Millisecond} {
		t.Run(delay.String(), func(t *testing.T) {
			var observed [2][]time.Duration
			var delta []time.Duration
			var wins int
			for i := -1; i < n; i++ {
				var pair [2]time.Duration
				for j := range 2 {
					arm := (i + 1 + j) % 2 // alternate order, discard the warm-up pair
					t.Run(fmt.Sprintf("pair%d/arm%d", i, arm), func(t *testing.T) {
						t.Setenv(prestartTestFlag, strconv.Itoa(arm))
						prestartTestTransport(t, opusPlaybackSentence{"happy", "Синтетическая фраза.", 730 * time.Millisecond}, delay)
						fixture := opusPlaybackConnect(t, &bridge{})
						trace := opusPlaybackRead(t, fixture, 4)
						if got := trace.packetTimes[0].Sub(trace.atStart); trace.atStart.IsZero() || got < 45*time.Millisecond {
							t.Fatalf("priming shorter than planned: %s", got)
						}
						pair[arm] = prestartFirstVoice(t, trace).Sub(<-fixture.onset)
					})
				}
				if i < 0 {
					continue
				}
				if pair[0] <= 0 || pair[1] <= 0 {
					t.Fatal("incomplete timed pair")
				}
				for arm, d := range pair {
					observed[arm] = append(observed[arm], d)
				}
				difference := pair[0] - pair[1] // positive means enabled is faster
				delta = append(delta, difference)
				if difference > 0 {
					wins++
				}
			}
			t.Logf("response_start_to_first_voiced_opus TTS_delay=%s n=%d off_p50=%.2fms off_p95=%.2fms on_p50=%.2fms on_p95=%.2fms paired_gain_p25/p50/p75=%.2f/%.2f/%.2fms wins=%d/%d", delay, n, q(observed[0], 50), q(observed[0], 95), q(observed[1], 50), q(observed[1], 95), q(delta, 25), q(delta, 50), q(delta, 75), wins, n)
		})
	}
}
