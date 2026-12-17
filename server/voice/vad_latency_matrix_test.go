package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

const matrixFrameMS = 60
const matrixSamples = 16 * matrixFrameMS // 16 kHz

// Perfect VAD labels, not recorded speech. Exercise the actual capture state
// machine first; the other rows ask what a silence-only policy would do on
// exactly the same frames. Times are positions on the input media timeline.
func TestVADEndpointPauseMatrix(t *testing.T) {
	pauses := []int{180, 300, 420, 540, 660, 900}
	for _, p := range []struct {
		name                        string
		candidateMS, wantEndpointMS int // zero selects production
		wantPremature               []int
	}{
		{"production", 0, 720, []int{900}},
		{"candidate_540", 540, 540, []int{540, 660, 900}},
		{"candidate_480", 480, 480, []int{540, 660, 900}},
		{"candidate_420", 420, 420, []int{420, 540, 660, 900}},
	} {
		t.Run(p.name, func(t *testing.T) {
			var premature []int
			for _, gapMS := range pauses {
				var c capture
				feed := func(active bool) bool {
					productionEnd := c.detect(matrixSamples, true, active)
					if p.candidateMS == 0 {
						return productionEnd
					}
					// Compare only the trailing silence setting for these
					// speech-containing fixtures; no changes to runtime.
					return c.voiced >= 2880 && c.quiet >= p.candidateMS*16
				}
				voice := func() {
					for range 5 {
						if feed(true) {
							t.Fatalf("gap=%d: cut in speech", gapMS)
						}
					}
				}
				voice()
				cut := false
				for ms := matrixFrameMS; ms <= gapMS; ms += matrixFrameMS {
					if feed(false) {
						if ms != p.wantEndpointMS {
							t.Fatalf("inside gap: got %d ms, want %d", ms, p.wantEndpointMS)
						}
						premature = append(premature, gapMS)
						cut = true
						break
					}
				}
				if cut {
					continue
				} // second speech segment would be lost
				voice()
				endMS := 0
				for ms := matrixFrameMS; ms <= 1200; ms += matrixFrameMS {
					if feed(false) {
						endMS = ms
						break
					}
				}
				if endMS != p.wantEndpointMS {
					t.Fatalf("gap=%d: final silence %d ms, want %d", gapMS, endMS, p.wantEndpointMS)
				}
			}
			if !reflect.DeepEqual(premature, p.wantPremature) {
				t.Fatalf("cuts=%v, want %v", premature, p.wantPremature)
			}
			t.Logf("endpoint=%d ms on 60-ms frames; premature=%d/%d at internal gaps %v ms (synthetic)", p.wantEndpointMS, len(premature), len(pauses), premature)
		})
	}
}

// This is a different branch from the normal trailing-silence gate.
// It bounds interpretations of the table above for very short or quiet speech.
func TestVADShortUtteranceSilence(t *testing.T) {
	for _, tc := range []struct{ voicedFrames, wantMS int }{{2, 6000}, {3, 720}} {
		var c capture
		for range tc.voicedFrames {
			c.detect(matrixSamples, true, true)
		}
		got := 0
		for ms := matrixFrameMS; ms <= 6100; ms += matrixFrameMS {
			if c.detect(matrixSamples, true, false) {
				got = ms
				break
			}
		}
		if got != tc.wantMS {
			t.Fatalf("%d voiced frames: endpoint at %d ms, want %d", tc.voicedFrames, got, tc.wantMS)
		}
		t.Logf("voiced=%d ms, trailing silence to endpoint=%d ms", tc.voicedFrames*matrixFrameMS, got)
	}
}

// Loopback only, synthetic PCM; the mock echoes a length instead of
// transcribing. A resumed utterance must retire the first in-flight job.
// Only the resumed utterance's preview is consumed on endpoint.
func TestVADEarlyASRResumeMatrix(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			return
		}
		if calls.Add(1) == 1 {
			close(started)
			<-r.Context().Done()
			close(cancelled)
			return
		}
		fmt.Fprintf(w, `{"text":"samples %d"}`, n/2)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var draft earlyASR
	defer draft.clear()
	d := &decoder{silero: true}
	feed := func(active bool) bool {
		d.samples = append(d.samples, make([]int16, matrixSamples)...)
		end := d.detect(matrixSamples, true, active)
		draft.observe(ctx, server.URL, d, true)
		return end
	}
	for range 5 {
		feed(true)
	}
	for range 5 {
		feed(false)
	}
	if draft.done != nil {
		t.Fatal("preview started before 360 ms")
	}
	feed(false)
	if draft.done == nil {
		t.Fatal("no preview after 360 ms")
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("first HTTP request missing")
	}
	old := draft.done
	feed(true)
	if draft.done != nil {
		t.Fatal("pause preview still attached after speech resumed")
	}
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("obsolete HTTP request not cancelled")
	}
	select {
	case <-old:
	case <-ctx.Done():
		t.Fatal("obsolete job did not exit")
	}
	for range 6 {
		feed(false)
	}
	if draft.done == nil || draft.done == old {
		t.Fatal("new pause lacks independent preview")
	}
	expected := fmt.Sprintf("samples %d", len(d.samples))
	for i := 1; i <= 6; i++ {
		if end := feed(false); end != (i == 6) {
			t.Fatalf("unexpected end=%t after %d further quiet frames", end, i)
		}
	}
	got, err := draft.finish(ctx, server.URL, d)
	if err != nil || got != expected || calls.Load() != 2 || draft.done != nil {
		t.Fatalf("got %q, err=%v, calls=%d, reset=%t; expected %q, two HTTP calls and reset", got, err, calls.Load(), draft.done == nil, expected)
	}
}
