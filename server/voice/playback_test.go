package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestPlaybackSequence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	chunks := make(chan spokenChunk, 5)
	for _, p := range []struct {
		text, mood string
		n          int
	}{{"Ура!", "happy", 13}, {"А теперь?", "curious", 2}} {
		if err := encodePhrase(ctx, sampleSpeech(960*p.n), p.text, p.mood, func(c spokenChunk) error { chunks <- c; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	close(chunks)
	done := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		s := session{conn: c}
		done <- s.play(ctx, time.Now(), chunks)
	}))
	defer server.Close()
	c, _, err := websocket.DefaultDialer.DialContext(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	c.SetReadDeadline(deadline)
	var events []string
	frames := 0
	for {
		k, data, err := c.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if k == websocket.BinaryMessage {
			frames++
			continue
		}
		var e struct{ State, Emotion, Text string }
		if err := json.Unmarshal(data, &e); err != nil {
			t.Fatal(err)
		}
		events = append(events, fmt.Sprintf("%d:%s%s%s", frames, e.State, e.Emotion, e.Text))
		if e.State == "stop" {
			break
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(events, " "); got != "0:start 0:happy 0:sentence_startУра! 13:curious 13:sentence_startА теперь? 15:stop" {
		t.Fatal(got)
	}
}

func sampleSpeech(n int) []int16 {
	pcm := make([]int16, n)
	for i := range pcm {
		pcm[i] = int16((i%80 - 40) * 100)
	}
	return pcm
}

func BenchmarkFirstOpusBatch(b *testing.B) {
	for _, seconds := range []int{1, 5, 15} {
		pcm := sampleSpeech(16000 * seconds)
		b.Run(fmt.Sprintf("%ds", seconds), func(b *testing.B) {
			var total time.Duration
			for range b.N {
				start := time.Now()
				if err := encodePhrase(context.Background(), pcm, "Фраза", "neutral", func(c spokenChunk) error {
					if c.text != "" {
						total += time.Since(start)
					}
					return nil
				}); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(total.Microseconds())/float64(b.N), "us/first-batch")
		})
	}
}

func TestPlaybackCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := encodePhrase(ctx, sampleSpeech(9600), "Стоп", "sad", func(spokenChunk) error { t.Fatal("emitted after cancellation"); return nil }); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestEarlyOpusKeepsPackets(t *testing.T) {
	for _, n := range []int{1, 4, 5, 12, 80} {
		pcm := sampleSpeech(n*960 - 1)
		var want, got [][]byte
		if err := encodeAudio(pcm, func(p []byte) error { want = append(want, bytes.Clone(p)); return nil }); err != nil {
			t.Fatal(err)
		}
		err := encodePhrase(context.Background(), pcm, "Ура!", "happy", func(c spokenChunk) error {
			if len(got) == 0 {
				if c.text != "Ура!" || c.mood != "happy" || len(c.packets) != min(4, n) {
					t.Fatal("wrong first batch")
				}
			} else if c.text != "" || len(c.packets) == 0 || len(c.packets) > 8 {
				t.Fatal("bad continuation")
			}
			got = append(got, c.packets...)
			return nil
		})
		if err != nil || len(got) != len(want) {
			t.Fatal(n, err, len(got))
		}
		for i := range want {
			if !bytes.Equal(want[i], got[i]) {
				t.Fatal(n, i)
			}
		}
	}
}
