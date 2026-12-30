package main

import (
	"bytes"
	"context"
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStandbyWakeLink(t *testing.T) {
	b := &bridge{deviceToken: "test", deviceID: "device", active: make(chan struct{}, 1)}
	packet := bytes.Repeat([]byte{27}, 61476)
	b.wakeRelay = func(_ context.Context, data []byte) []byte {
		if !bytes.Equal(data, packet) {
			t.Error("sealed frame changed")
		}
		return append(append([]byte("WA1"), bytes.Repeat([]byte{7}, 29)...), []byte("123,250")...)
	}
	srv := httptest.NewServer(b.routes())
	defer srv.Close()
	h := http.Header{"Authorization": {"Bearer test"}, "Device-Id": {"device"}, "Protocol-Version": {"1"}, "X-Voice-Standby": {"1"}, "X-Voice-Wake-Link": {"1"}}
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/voice/ws", h)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(4 * time.Second))
	send := func(kind int, in []byte, wk int, want string) {
		t.Helper()
		if err := c.WriteMessage(kind, in); err != nil {
			t.Fatal(err)
		}
		k, out, err := c.ReadMessage()
		if err != nil || k != wk || string(out) != want {
			t.Fatalf("type=%d len=%d err=%v", k, len(out), err)
		}
	}
	send(1, []byte("watch"), 1, "empty2")
	send(2, []byte("WQ1"), 2, "WE1")
	send(2, append([]byte("WQ1"), packet...), 2, "WA1"+strings.Repeat("\x07", 29)+"123,250")
	if len(b.active) != 0 {
		t.Fatal("wake entered dialogue")
	}
	send(1, []byte("watch"), 1, "empty2")
	if err = c.WriteJSON(map[string]any{"type": "hello", "version": 1, "transport": "websocket", "audio_params": map[string]any{"format": "opus", "channels": 1, "sample_rate": 16000, "frame_duration": 60}}); err != nil {
		t.Fatal(err)
	}
	var hello message
	if err = c.ReadJSON(&hello); err != nil || hello.Type != "hello" || len(b.active) != 1 {
		t.Fatal(err, hello.Type)
	}
}
