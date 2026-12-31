package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPanelLocalAndAudio(t *testing.T) {
	called := 0
	worker := func(ctx context.Context, path string, body []byte, max int) ([]byte, error) {
		switch path {
		case "asr":
			if !bytes.Equal(body, []byte{1, 2}) {
				t.Errorf("PCM: %v", body)
			}
			return []byte(`{"text":"Почему небо голубое?"}`), nil
		case "tts":
			if string(body) != "Из-за рассеяния света." {
				t.Errorf("unexpected TTS %s", body)
			}
			return []byte{4, 5}, nil
		}
		t.Errorf("unexpected request %s", path)
		return nil, nil
	}
	dialog := func(ctx context.Context, q string, reset bool, emit func(string) error) error {
		called++
		if q != "Почему небо голубое?" || !reset {
			t.Errorf("unexpected turn %q reset=%v", q, reset)
		}
		return emit("[neutral] Из-за рассеяния света.")
	}
	h := panelAPI("127.0.0.1:8791", dialog, worker, "")
	req := func(host, origin, typ string, body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://"+host+"/api/panel/turn?voice=1", bytes.NewReader(body))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", typ)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if got := req("foreign.example", "http://127.0.0.1:8791", "application/octet-stream", []byte{1, 2}); got.Code != 403 {
		t.Fatal(got.Code)
	}
	if got := req("127.0.0.1:8791", "http://foreign.example", "application/octet-stream", []byte{1, 2}); got.Code != 403 {
		t.Fatal(got.Code)
	}
	if got := req("127.0.0.1:8791", "http://127.0.0.1:8791", "application/octet-stream", []byte{1}); got.Code != 400 {
		t.Fatal(got.Code)
	}
	got := req("127.0.0.1:8791", "http://127.0.0.1:8791", "application/octet-stream", []byte{1, 2})
	var r panelResult
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &r) != nil || r.ASRMS == nil || r.TextMS == nil || r.WAVMS == nil || !bytes.HasPrefix(r.WAV, []byte("RIFF")) || r.Text != "Из-за рассеяния света." || called != 1 {
		t.Fatal(got.Code, got.Body.String(), called)
	}
}

func TestPanelBoardStatus(t *testing.T) {
	worker := func(ctx context.Context, path string, b []byte, max int) ([]byte, error) {
		if path == "board" {
			return []byte(`{"last_seen":"2026-12-27T11:00:00Z","firmware":"2.6.12","connected":true,"event":"voice_open","token":"not-for-browser"}`), nil
		}
		return []byte("ok"), nil
	}
	h := panelAPI("127.0.0.1:8791", nil, worker, "")
	r := httptest.NewRequest("GET", "http://127.0.0.1:8791/api/panel/status", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"firmware":"2.6.12"`) || !strings.Contains(w.Body.String(), `"connected":true`) || strings.Contains(w.Body.String(), "not-for-browser") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestPanelIntercomNoModel(t *testing.T) {
	worker := func(ctx context.Context, path string, b []byte, max int) ([]byte, error) {
		if path != "intercom-send" || string(b) != `{"text":"Привет"}` {
			t.Errorf("unexpected %q", path)
		}
		return []byte(`{"state":"queued","expires":"2026-12-27T11:00:00Z"}`), nil
	}
	dialog := func(context.Context, string, bool, func(string) error) error {
		t.Fatal("intercom entered Codex")
		return nil
	}
	h := panelAPI("127.0.0.1:8791", dialog, worker, "")
	r := httptest.NewRequest("POST", "http://127.0.0.1:8791/api/panel/intercom", strings.NewReader(`{"text":"Привет"}`))
	r.Header.Set("Origin", "http://127.0.0.1:8791")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 202 || !strings.Contains(w.Body.String(), "queued") {
		t.Fatal(w.Code, w.Body.String())
	}
}
