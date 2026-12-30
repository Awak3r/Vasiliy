package main

import (
	"encoding/json"
	"github.com/gorilla/websocket"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBoardTelemetry(t *testing.T) {
	secret := strings.Repeat("a", 64)
	p := filepath.Join(t.TempDir(), "board.json")
	b := bridge{deviceToken: "device", deviceID: "test-board", active: make(chan struct{}, 1)}
	b.board.load(p, secret)
	h := b.routes()
	status := func(auth string) (int, boardSnapshot) {
		req := httptest.NewRequest("GET", "/internal/board", nil)
		req.Header.Set("Authorization", auth)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		var s boardSnapshot
		if rw.Code == 200 {
			if err := json.Unmarshal(rw.Body.Bytes(), &s); err != nil {
				t.Fatal(err)
			}
		}
		return rw.Code, s
	}
	if code, _ := status(""); code != 404 {
		t.Fatal(code)
	}
	_, first := status("Bearer " + secret)
	if first.LastSeen != nil || first.Connected {
		t.Fatal(first)
	}
	send := func(token, ua string) {
		r := httptest.NewRequest("POST", "/voice/bootstrap/"+token, strings.NewReader("{}"))
		r.Header.Set("Device-Id", "test-board")
		r.Header.Set("User-Agent", ua)
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	send("wrong", "quandong-s3-dev/7.6.5")
	_, first = status("Bearer " + secret)
	if first.LastSeen != nil {
		t.Fatal(first)
	}
	send("device", "fixture-probe")
	_, first = status("Bearer " + secret)
	if first.LastSeen != nil {
		t.Fatal(first)
	}
	send("device", "quandong-s3-dev/2.6.12")
	_, boot := status("Bearer " + secret)
	if boot.LastSeen == nil || boot.Connected || boot.Firmware != "2.6.12" || boot.Event != "bootstrap" {
		t.Fatal(boot)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/voice/ws", map[string][]string{"Authorization": {"Bearer device"}, "Device-Id": {"test-board"}, "Protocol-Version": {"1"}, "Client-Id": {"12345678-9abc-4def-8123-123456789abc"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.WriteJSON(map[string]any{"type": "hello", "version": 1, "transport": "websocket", "audio_params": map[string]any{"format": "opus", "sample_rate": 16000, "channels": 1}}); err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err = c.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	read := func(connected bool) boardSnapshot {
		for i := 0; i < 80; i++ {
			_, s := status("Bearer " + secret)
			if s.Connected == connected {
				return s
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("wrong connected state", connected)
		return boardSnapshot{}
	}
	live := read(true)
	if live.Event != "voice_open" || live.Firmware != "2.6.12" {
		t.Fatal(live)
	}
	var restarted boardTelemetry
	restarted.load(p, secret)
	if s := restarted.read(); s.Connected || s.LastSeen == nil {
		t.Fatal(s)
	}
	c.Close()
	gone := read(false)
	if gone.Event != "voice_closed" || gone.LastSeen.Before(*live.LastSeen) {
		t.Fatal(gone)
	}
}
