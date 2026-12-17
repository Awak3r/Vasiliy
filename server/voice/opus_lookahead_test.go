package main

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"slices"
	"testing"
	"time"
)

// Use the same 16 kHz, 60 ms frame format as encodeAudio. This is synthetic
// PCM already returned from renderSpeech, so no TTS, FFmpeg or audio upload.
func opusLookaheadPCM(n int) []int16 {
	pcm := make([]int16, n)
	for i := range pcm {
		x := float64(i) / 16000.0
		envelope := 0.5 + 0.4*math.Sin(2*math.Pi*3*x)
		pcm[i] = int16(envelope * (14000*math.Sin(2*math.Pi*190*x) +
			5000*math.Sin(2*math.Pi*380*x) + 2500*math.Sin(2*math.Pi*1760*x)))
	}
	return pcm
}

// Stage a replay as the four-packet priming window plus the remaining
// packets, without changing encoder state or packet ownership.
func opusLookaheadReplay(pcm []int16) (head, tail [][]byte, err error) {
	err = encodeAudio(pcm, func(p []byte) error {
		if len(head) < 4 {
			head = append(head, bytes.Clone(p))
		} else {
			tail = append(tail, bytes.Clone(p))
		}
		return nil
	})
	return head, tail, err
}

func TestOpusLookaheadPacketEquivalence(t *testing.T) {
	for _, n := range []int{1, 960, 960*3 + 1, 960 * 4, 960*4 + 1, 16000 * 3, 16000 * 25} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			pcm := opusLookaheadPCM(n)
			var want [][]byte
			if err := encodeAudio(pcm, func(p []byte) error {
				want = append(want, bytes.Clone(p))
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			head, tail, err := opusLookaheadReplay(pcm)
			if err != nil {
				t.Fatal(err)
			}
			frames := (n + 959) / 960
			if len(head) != min(4, frames) || len(tail) != max(0, frames-4) {
				t.Fatalf("unexpected head/tail: %d/%d for %d frames", len(head), len(tail), frames)
			}
			if !slices.EqualFunc(slices.Concat(head, tail), want, bytes.Equal) {
				t.Fatal("packet bytes, padding, or order changed")
			}
		})
	}
}

type opusLookaheadTiming struct {
	all, four, avoidable time.Duration
}

func measureOpusLookahead(pcm []int16) (opusLookaheadTiming, error) {
	var (
		count  int
		fourth time.Time
	)
	start := time.Now()
	err := encodeAudio(pcm, func(packet []byte) error {
		count++
		if count == 4 {
			fourth = time.Now()
		}
		return nil
	})
	end := time.Now()
	if fourth.IsZero() {
		fourth = end
	}
	return opusLookaheadTiming{end.Sub(start), fourth.Sub(start), end.Sub(fourth)}, err
}

func opusLookaheadPctl(values []time.Duration, percentage int) time.Duration {
	slices.Sort(values)
	return values[(len(values)*percentage+99)/100-1]
}

func TestOpusLookaheadEncodingBudget(t *testing.T) {
	if os.Getenv("VOICE_OPUS_BENCH") != "1" {
		t.Skip("set VOICE_OPUS_BENCH=1 for local encoder measurements")
	}
	// Duration is at the fixed 16 kHz output rate; 25 s is renderSpeech's cap,
	// not a claim that any routine sentence is 25 s long.
	for _, ms := range []int{180, 600, 1200, 3000, 8000, 25000} {
		t.Run(fmt.Sprintf("%dms", ms), func(t *testing.T) {
			pcm := opusLookaheadPCM(16 * ms)
			for i := 0; i < 5; i++ {
				if _, err := measureOpusLookahead(pcm); err != nil {
					t.Fatal(err)
				}
			}
			const samples = 100
			var all, four, avoidable [samples]time.Duration
			for i := range all {
				s, err := measureOpusLookahead(pcm)
				if err != nil {
					t.Fatal(err)
				}
				all[i], four[i], avoidable[i] = s.all, s.four, s.avoidable
			}
			t.Logf("encoder only: n=%d, frames=%d, serial p50/p95=%v/%v, four-ready p50/p95=%v/%v, theoretical head-start p50/p95=%v/%v",
				samples, (len(pcm)+959)/960, opusLookaheadPctl(all[:], 50), opusLookaheadPctl(all[:], 95),
				opusLookaheadPctl(four[:], 50), opusLookaheadPctl(four[:], 95),
				opusLookaheadPctl(avoidable[:], 50), opusLookaheadPctl(avoidable[:], 95))
		})
	}
}
