package main

import (
	"encoding/json"
	"github.com/gorilla/websocket"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVolumeOnceWire(t *testing.T) {
	path := filepath.Join(t.TempDir(), "command")
	if err := os.WriteFile(path, []byte(time.Now().Add(time.Minute).UTC().Format(time.RFC3339)), 0600); err != nil {
		t.Fatal(err)
	}
	b := bridge{deviceToken: "device", deviceID: "test-board", active: make(chan struct{}, 1), volumeRequest: path}
	srv := httptest.NewServer(b.routes())
	defer srv.Close()
	c, _, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/voice/ws", map[string][]string{"Authorization": {"Bearer device"}, "Device-Id": {"test-board"}, "Protocol-Version": {"1"}})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	send := func(m any) {
		t.Helper()
		if e := c.WriteJSON(m); e != nil {
			t.Fatal(e)
		}
	}
	send(map[string]any{"type": "hello", "version": 1, "transport": "websocket", "audio_params": map[string]any{"format": "opus", "sample_rate": 16000, "channels": 1}})
	if _, _, e = c.ReadMessage(); e != nil {
		t.Fatal(e)
	}
	send(map[string]string{"type": "listen", "state": "start"})
	call := func(want string, answer any) {
		t.Helper()
		var m struct {
			Type    string
			Payload struct {
				ID     int
				Method string
				Params struct {
					Name      string
					Arguments map[string]int
				}
			}
		}
		if e := c.ReadJSON(&m); e != nil || m.Type != "mcp" || m.Payload.Method != "tools/call" || m.Payload.Params.Name != want || m.Payload.ID == 0 {
			t.Fatal(m, e)
		}
		if want == setSpeakerTool && m.Payload.Params.Arguments["volume"] != 100 {
			t.Fatal(m)
		}
		send(map[string]any{"type": "mcp", "payload": map[string]any{"jsonrpc": "2.0", "id": m.Payload.ID, "result": map[string]any{"content": []map[string]any{{"type": "text", "text": answer}}}}})
	}
	call(statusSpeakerTool, `{"audio_speaker":{"volume":50}}`)
	call(setSpeakerTool, "true")
	call(statusSpeakerTool, `{"audio_speaker":{"volume":100}}`)
	for i := 0; i < 60; i++ {
		raw, e := os.ReadFile(path + ".result")
		if e == nil {
			var status struct{ Volume int }
			if json.Unmarshal(raw, &status) != nil || status.Volume != 100 {
				t.Fatal(string(raw))
			}
			if _, e = os.Stat(path); !os.IsNotExist(e) {
				t.Fatal("command rearmed", e)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no verified result")
}
