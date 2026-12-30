package main

import (
	"context"
	"encoding/base64"
	"github.com/gorilla/websocket"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLiveDelegation(t *testing.T) {
	var calls atomic.Int32
	up := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			http.Error(w, "auth", 401)
			return
		}
		ws, e := up.Upgrade(w, r, nil)
		if e != nil {
			t.Error(e)
			return
		}
		defer ws.Close()
		ws.SetReadDeadline(time.Now().Add(2 * time.Second))
		read := func() map[string]any {
			var m map[string]any
			if err := ws.ReadJSON(&m); err != nil {
				t.Error(err)
			}
			return m
		}
		send := func(m map[string]any) {
			if err := ws.WriteJSON(m); err != nil {
				t.Error(err)
			}
		}
		hello := read()
		if hello["type"] != "session.start" {
			t.Error("not start")
			return
		}
		s := hello["session"].(map[string]any)
		if s["store"] != false {
			t.Error("store")
		}
		send(map[string]any{"type": "session.started"})
		in := read()
		if in["type"] != "session.input_audio.append" || len(in["audio"].(string)) < 100 {
			t.Error("wrong input")
			return
		}
		event := map[string]any{"type": "session.delegation.created", "delegation": map[string]any{"id": "fixture-id", "target": "client"}}
		send(event)
		send(event)
		for {
			m := read()
			if m == nil {
				return
			}
			if m["type"] != "session.commentary.append" {
				continue
			}
			if m["delegation_id"] != "fixture-id" || m["content"] != "answer" {
				t.Error("bad result")
				return
			}
			break
		}
		send(map[string]any{"type": "session.output_audio.delta", "delta": base64.StdEncoding.EncodeToString(make([]byte, 1920))})
		sample := make([]byte, 1920)
		for i := 0; i < len(sample); i += 2 {
			sample[i+1] = 12
		}
		send(map[string]any{"type": "session.output_audio.delta", "delta": base64.StdEncoding.EncodeToString(sample)})
		send(map[string]any{"type": "session.output_transcript.delta", "delta": "содержательный ответ"})
		for {
			m := read()
			if m == nil || m["type"] == "session.close" {
				return
			}
		}
	}))
	defer server.Close()
	pcm := make([]byte, 1920)
	pcm[1] = 12
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	got, e := probe(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), "fixture", pcm, func(context.Context) (string, error) { calls.Add(1); return "answer", nil }, io.Discard)
	if e != nil || calls.Load() != 1 || !got.Delegated || got.FirstVoiced == nil || got.BackendMS == nil || !strings.Contains(got.Transcript, "содержательный") {
		t.Fatal(e, calls.Load(), got)
	}
}
