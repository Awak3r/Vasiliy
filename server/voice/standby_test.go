package main

import (
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStandbyActivation(t *testing.T) {
	b := &bridge{deviceToken: "test", deviceID: "device", active: make(chan struct{}, 1)}
	srv := httptest.NewServer(b.routes())
	defer srv.Close()
	dial := func(standby bool) (*websocket.Conn, int) {
		h := http.Header{"Authorization": {"Bearer test"}, "Device-Id": {"device"}, "Protocol-Version": {"1"}}
		if standby {
			h.Set("X-Voice-Standby", "1")
		}
		c, r, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/voice/ws", h)
		if r == nil {
			t.Fatal(e)
		}
		if c != nil {
			c.SetReadDeadline(time.Now().Add(time.Second))
			t.Cleanup(func() { c.Close() })
		}
		return c, r.StatusCode
	}
	c, status := dial(true)
	if status != 101 {
		t.Fatal(status)
	}
	if len(b.active) != 0 {
		t.Fatal("idle socket occupies conversation")
	}
	if _, status = dial(true); status != 429 {
		t.Fatal(status)
	}
	for _, want := range []string{"empty", "ready"} {
		if want == "ready" {
			b.intercom.mu.Lock()
			b.intercom.state = "queued"
			b.intercom.text = "private"
			b.intercom.expires = time.Now().Add(time.Minute)
			b.intercom.mu.Unlock()
		}
		if err := c.WriteMessage(1, []byte("inbox")); err != nil {
			t.Fatal(err)
		}
		_, out, e := c.ReadMessage()
		if e != nil || string(out) != want {
			t.Fatal(e, string(out))
		}
	}
	if e := c.WriteJSON(map[string]any{"type": "hello", "version": 1, "transport": "websocket", "audio_params": map[string]any{"format": "opus", "channels": 1, "sample_rate": 16000, "frame_duration": 60}}); e != nil {
		t.Fatal(e)
	}
	var m message
	if e := c.ReadJSON(&m); e != nil || m.Type != "hello" || len(b.active) != 1 {
		t.Fatal(e, m.Type)
	}
	if _, status = dial(false); status != 429 {
		t.Fatal("busy voice slot not enforced")
	}
}
