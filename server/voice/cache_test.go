package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestSpeechCache(t *testing.T) {
	var c speechCache
	now := time.Now()
	key := speechKey{text: "Сейчас посмотрю.", mood: "thinking", style: "warm", version: "eugene-A"}
	c.put(key, []int16{21, 22}, now)
	got := c.get(key, now)
	if len(got) != 2 || got[0] != 21 {
		t.Fatal("missing hit")
	}
	for _, k := range []speechKey{{key.text, "happy", key.style, key.version}, {key.text, key.mood, "expressive", key.version}, {key.text, key.mood, key.style, "eugene-B"}} {
		if c.get(k, now) != nil {
			t.Fatal("stale voice")
		}
	}
	for _, text := range []string{"Меня зовут Ваня.", "Сейчас посмотрю. Личный текст.", "Сейчас в Москве минус пять градусов."} {
		private := key
		private.text = text
		c.put(private, []int16{1}, now)
		if c.get(private, now) != nil {
			t.Fatal("unexpected retention")
		}
	}
	if c.get(key, now.Add(31*time.Minute)) != nil {
		t.Fatal("expired")
	}
	c.put(key, make([]int16, 16000*5), now)
	if c.get(key, now) != nil {
		t.Fatal("oversize buffer")
	}
}

func TestSpeechCacheCancelled(t *testing.T) {
	t.Setenv("VOICE_WORKER", "1")
	var b bridge
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.speech(ctx, "Сейчас посмотрю.", "thinking"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// Run only with disposable loopback workers and a robot with memory disabled.
func TestLocalVoiceLatency(t *testing.T) {
	if os.Getenv("VOICE_TEST_LOOPBACK") != "1" {
		t.Skip("requires local GigaAM, Silero and robot")
	}
	t.Setenv("VOICE_WORKER", "1")
	t.Setenv("VOICE_TEST_DIRECT", "")
	t.Setenv("VOICE_TEST_MOOD", "")
	b := &bridge{deviceID: "loopback", deviceToken: "loopback", robotToken: os.Getenv("ROBOT_TOKEN"), active: make(chan struct{}, 1), asr: "http://127.0.0.1:8793/transcribe"}
	if len(b.robotToken) < 32 {
		t.Fatal("set a disposable ROBOT_TOKEN")
	}
	input, err := renderSpeech(t.Context(), "Сколько минут в одном часе?", "neutral", "")
	if err != nil {
		t.Fatal(err)
	}
	pcm := append(input, make([]int16, 16000)...)
	h := http.Header{"Authorization": {"Bearer " + b.deviceToken}, "Device-Id": {b.deviceID}, "Protocol-Version": {"1"}}
	srv := httptest.NewServer(b.routes())
	defer srv.Close()
	for _, mode := range []struct{ name, adaptive, cache string }{{"baseline", "0", "0"}, {"adaptive", "1", "1"}, {"repeat", "1", "1"}} {
		t.Run(mode.name, func(t *testing.T) {
			t.Setenv("VOICE_ADAPTIVE_END", mode.adaptive)
			t.Setenv("VOICE_CACHE", mode.cache)
			c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/voice/ws", h)
			if err != nil {
				t.Fatal(err)
			}
			checkVoiceReply(t, c, pcm)
			deadline := time.Now().Add(time.Second)
			for len(b.active) != 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if len(b.active) != 0 {
				t.Fatal("session did not exit")
			}
			if mode.cache == "1" {
				key := speechKey{"В одном часе 60 минут.", "neutral", os.Getenv("VOICE_STYLE"), os.Getenv("VOICE_CACHE_VERSION")}
				first := b.cache.get(key, time.Now())
				if len(first) == 0 {
					t.Fatal("answer not cached")
				}
				start := time.Now()
				hit, err := b.speech(t.Context(), key.text, key.mood)
				elapsed := time.Since(start)
				if err != nil || len(hit) != len(first) || &first[0] != &hit[0] {
					t.Fatal("cached PCM not reused", err)
				}
				t.Logf("cached PCM: %v", elapsed)
			}
		})
	}
}
