package main

import (
	"encoding/json"
	"fmt"
	"github.com/gorilla/websocket"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStandbyWakeDiagnostics(t *testing.T) {
	b := &bridge{deviceToken: "test", deviceID: "device", active: make(chan struct{}, 1)}
	srv := httptest.NewServer(b.routes())
	defer srv.Close()
	h := http.Header{"Authorization": {"Bearer test"}, "Device-Id": {"device"}, "Protocol-Version": {"1"}, "X-Voice-Standby": {"1"}, "X-Voice-Wake-Diag": {"1"}}
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/voice/ws", h)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	send := func(in, want string) {
		t.Helper()
		if err := c.WriteMessage(websocket.TextMessage, []byte(in)); err != nil {
			t.Fatal(err)
		}
		_, out, err := c.ReadMessage()
		if err != nil || string(out) != want {
			t.Fatalf("reply %q, err=%v", out, err)
		}
	}
	read := func() map[string]any {
		t.Helper()
		res, err := http.Get(srv.URL + "/internal/wake-diag")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var v map[string]any
		if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&v) != nil {
			t.Fatal("snapshot unavailable", res.StatusCode)
		}
		return v
	}
	send("watch", "empty1")
	send("watch d1 12 9 2 4 3 1 1", "empty1")
	send("watch d1 999 secret not-telemetry", "empty1")
	v := read()
	if v["candidates"] != float64(12) || v["hit_applied"] != float64(1) || v["last_seen"] == nil {
		t.Fatal(v)
	}
	send("watch d1 13 10 3 4 3 1 2 0 2 0 0 5100", "empty1")
	send("watch d1 14 11 4 4 3 1 3 0 3 0 0 4294967296", "empty1")
	v = read()
	if v["reasoned"] != true || v["dropped_expired"] != float64(2) || v["last_drop_age_ms"] != float64(5100) || v["candidates"] != float64(13) {
		t.Fatal(v)
	}

	send("watch d1 14 11 4 4 3 1 3 0 3 0 0 5100 1 10 11 12 13 14 123 456", "empty1")
	v = read()
	if v["timed_hit"] != true || v["hit_headers_ms"] != float64(12) || v["hit_asr_ms"] != float64(123) {
		t.Fatal(v)
	}

	res, err := http.Get(srv.URL + "/voice/wake-diag")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatal(res.StatusCode)
	}
}

func TestWakeDiagnosticsBoundedHistory(t *testing.T) {
	var d wakeDiagnostics
	w := httptest.NewRecorder()
	d.serve(w, nil)
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
	now := time.Now()
	for i := 1; i <= 35; i++ {
		d.record(fmt.Sprintf("watch d1 %d 0 0 0 0 0 0", i), now)
	}
	d.record("watch d1 35 0 0 0 0 0 0", now.Add(time.Second))
	d.record("watch d1 4294967296 0 0 0 0 0 0", now.Add(2*time.Second))
	w = httptest.NewRecorder()
	d.serve(w, nil)
	var v struct {
		wakeSnapshot
		History []wakeSnapshot `json:"history"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if len(v.History) != 32 || v.History[0].Candidates != 4 || v.History[31].Candidates != 35 || !v.LastSeen.Equal(now.Add(time.Second)) {
		t.Fatal(v)
	}
}
