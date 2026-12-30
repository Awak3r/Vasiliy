package main

import (
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStandbyInboxPush(t *testing.T) {
	b := &bridge{deviceToken: "test", deviceID: "device", active: make(chan struct{}, 1)}
	srv := httptest.NewServer(b.routes())
	defer srv.Close()
	h := http.Header{"Authorization": {"Bearer test"}, "Device-Id": {"device"}, "Protocol-Version": {"1"}, "X-Voice-Standby": {"1"}}
	c, _, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/voice/ws", h)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(time.Second))
	if e = c.WriteMessage(1, []byte("watch")); e != nil {
		t.Fatal(e)
	}
	_, out, e := c.ReadMessage()
	if e != nil || string(out) != "empty" {
		t.Fatal(string(out), e)
	}
	if !b.intercom.put("private test", time.Now()) {
		t.Fatal("not queued")
	}
	_, out, e = c.ReadMessage()
	if e != nil || string(out) != "wake!" || len(b.active) != 0 {
		t.Fatal(string(out), e)
	}
	if e = c.WriteJSON(map[string]any{"type": "hello", "version": 1, "transport": "websocket", "audio_params": map[string]any{"format": "opus", "channels": 1, "sample_rate": 16000, "frame_duration": 60}}); e != nil {
		t.Fatal(e)
	}
	var m message
	if e = c.ReadJSON(&m); e != nil || m.Type != "hello" || len(b.active) != 1 {
		t.Fatal(e, m.Type)
	}
}
