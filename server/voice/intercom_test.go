package main

import (
	"encoding/json"
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestIntercomBoundaries(t *testing.T) {
	secret := strings.Repeat("a", 64)
	b := bridge{deviceToken: "device", deviceID: "test-board", active: make(chan struct{}, 1)}
	b.intercom.key = secret
	h := b.routes()
	req := func(method, path, key, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Device-Id", "test-board")
		r.Header.Set("Protocol-Version", "1")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if got := req("GET", "/voice/ws?inbox=1", "wrong", ""); got.Code != 401 {
		t.Fatal(got.Code)
	}
	if got := req("GET", "/voice/ws?inbox=1", "device", ""); got.Code != 204 {
		t.Fatal(got.Code)
	}
	if got := req("POST", "/internal/intercom", "wrong", `{"text":"Привет"}`); got.Code != 404 {
		t.Fatal(got.Code)
	}
	if got := req("POST", "/internal/intercom", secret, `{"text":"Привет","id":1}`); got.Code != 400 {
		t.Fatal(got.Code)
	}
	if got := req("POST", "/internal/intercom", secret, `{"text":"Привет, пора обедать!"}`); got.Code != 202 || strings.Contains(got.Body.String(), "обедать") {
		t.Fatal(got.Code, got.Body.String())
	}
	if got := req("GET", "/voice/ws?inbox=1", "device", ""); got.Code != 200 || strings.Contains(got.Body.String(), "обедать") {
		t.Fatal(got.Code, got.Body.String())
	}
	if got := req("POST", "/internal/intercom", secret, `{"text":"Второе сообщение"}`); got.Code != 409 {
		t.Fatal(got.Code)
	}
	msg, ok := b.intercom.take(time.Now())
	if !ok || msg != "Привет, пора обедать!" {
		t.Fatal(ok, msg)
	}
	if _, ok = b.intercom.take(time.Now()); ok {
		t.Fatal("claimed twice")
	}
	if got := req("GET", "/voice/ws?inbox=1", "device", ""); got.Code != 204 {
		t.Fatal(got.Code)
	}
	b.intercom.finish(false)
	var state intercomStatus
	got := req("GET", "/internal/intercom", secret, "")
	if json.Unmarshal(got.Body.Bytes(), &state) != nil || state.State != "failed" {
		t.Fatal(got.Body.String())
	}
}
func TestIntercomExpiryAndCancel(t *testing.T) {
	var q intercomQueue
	now := time.Unix(1, 0)
	if !q.put("secret", now) {
		t.Fatal("not queued")
	}
	if _, ok := q.take(now.Add(intercomTTL)); ok || q.status(now.Add(intercomTTL)).State != "expired" {
		t.Fatal("expired text sent")
	}
	if !q.put("next", now.Add(intercomTTL)) || !q.cancel(now.Add(intercomTTL)) || q.status(now.Add(intercomTTL)).State != "cancelled" {
		t.Fatal("cancel failed")
	}
}

func TestIntercomSpoken(t *testing.T) {
	if os.Getenv("VOICE_INTERCOM_SMOKE") != "1" {
		t.Skip("requires local Eugene worker")
	}
	t.Setenv("VOICE_WORKER", "1")
	t.Setenv("VOICE_CACHE", "0")
	b := bridge{deviceToken: "device", deviceID: "test-board", active: make(chan struct{}, 1)}
	text := "Привет! Это проверка связи."
	push := os.Getenv("VOICE_INTERCOM_PUSH_SMOKE") == "1"
	b.intercom.key = strings.Repeat("a", 64)
	var submitted time.Time
	if !push {
		b.intercom.put(text, time.Now())
	}
	srv := httptest.NewServer(b.routes())
	defer srv.Close()
	headers := http.Header{"Authorization": {"Bearer device"}, "Device-Id": {"test-board"}, "Protocol-Version": {"1"}}
	if push {
		headers.Set("X-Voice-Standby", "1")
	}
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/voice/ws", headers)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(20 * time.Second))
	if push {
		if err := c.WriteMessage(websocket.TextMessage, []byte("watch")); err != nil {
			t.Fatal(err)
		}
		if _, p, err := c.ReadMessage(); err != nil || string(p) != "empty" {
			t.Fatal(err, string(p))
		}
		var payload, _ = json.Marshal(map[string]string{"text": text})
		r, _ := http.NewRequest("POST", srv.URL+"/internal/intercom", strings.NewReader(string(payload)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+b.intercom.key)
		submitted = time.Now().Round(0)
		res, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 202 {
			t.Fatal(res.StatusCode)
		}
		if _, p, err := c.ReadMessage(); err != nil || string(p) != "wake!" {
			t.Fatal(err, string(p))
		}
		// Budget a measured-class WAN RTT to kick off promotion; physical playout is separate.
		time.Sleep(150 * time.Millisecond)
	}
	if err = c.WriteJSON(map[string]any{"type": "hello", "version": 1, "transport": "websocket", "features": map[string]bool{"intercom": true}, "audio_params": map[string]any{"format": "opus", "sample_rate": 16000, "channels": 1}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = c.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	if err = c.WriteJSON(map[string]string{"type": "intercom", "state": "receive"}); err != nil {
		t.Fatal(err)
	}
	d, err := newDecoder(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	var started, stopped, voiced bool
	var count int
	var spoken []string
	for !stopped {
		kind, raw, err := c.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.BinaryMessage {
			if !started {
				t.Fatal("audio before tts start")
			}
			count++
			if _, err = d.feed(raw, false); err != nil {
				t.Fatal(err)
			}
			for _, sample := range d.samples {
				if sample > 400 || sample < -400 {
					if !voiced && push {
						ms := time.Now().Round(0).Sub(submitted).Milliseconds()
						t.Logf("post_to_voiced_opus_ms=%d", ms)
						if ms >= 2000 {
							t.Error("2 second intercom target missed")
						}
					}
					voiced = true
					break
				}
			}
			d.samples = d.samples[:0]
			continue
		}
		var ev struct{ Type, State, Text string }
		if json.Unmarshal(raw, &ev) != nil {
			t.Fatal("bad event")
		}
		if ev.Type == "stt" || ev.Type == "listen" {
			t.Fatal("unexpected microphone event")
		}
		if ev.Type == "tts" {
			switch ev.State {
			case "start":
				started = true
			case "stop":
				stopped = true
			case "sentence_start":
				spoken = append(spoken, ev.Text)
			}
		}
	}
	if _, _, err = c.ReadMessage(); err == nil {
		t.Fatal("session not closed")
	}
	if !voiced || count < 5 || strings.Join(spoken, " ") != text || b.intercom.status(time.Now()).State != "sent" {
		t.Fatal(count, voiced, spoken, b.intercom.status(time.Now()))
	}
	t.Logf("decoded %d voiced Opus packets; exact text sent", count)
}
