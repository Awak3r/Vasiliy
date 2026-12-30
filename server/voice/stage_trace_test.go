package main

import (
	"bytes"
	"github.com/gorilla/websocket"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVoiceStageTrace(t *testing.T) {
	var buf bytes.Buffer
	prior := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prior)
	b := bridge{deviceToken: "device", deviceID: "test-board", active: make(chan struct{}, 1)}
	srv := httptest.NewServer(b.routes())
	c, _, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/voice/ws", map[string][]string{"Authorization": {"Bearer device"}, "Device-Id": {"test-board"}, "Protocol-Version": {"1"}, "Client-Id": {"12345678-9abc-4def-8123-123456789abc"}})
	if e != nil {
		t.Fatal(e)
	}
	c.SetReadDeadline(time.Now().Add(time.Second))
	c.WriteJSON(map[string]any{"type": "hello", "version": 1, "transport": "websocket", "audio_params": map[string]any{"format": "opus", "sample_rate": 16000, "channels": 1}})
	if _, _, e = c.ReadMessage(); e != nil {
		t.Fatal(e)
	}
	c.WriteJSON(map[string]string{"type": "listen", "state": "start", "text": "private-token-xyz"})
	c.WriteMessage(websocket.BinaryMessage, []byte{0xf8, 0xff, 0xfe})
	c.Close()
	select {
	case b.active <- struct{}{}:
	case <-time.After(time.Second):
		t.Fatal("not closed")
	}
	srv.Close()
	if !strings.Contains(buf.String(), "listen=true packets=1") || strings.Contains(buf.String(), "private-token-xyz") {
		t.Fatal(buf.String())
	}
}
