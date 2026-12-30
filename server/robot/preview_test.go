package main

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsolatedPreview(t *testing.T) {
	for _, mode := range []string{"accept", "wrong", "mismatch", "cancel", "reset", "command", "auth", "error"} {
		t.Run(mode, func(t *testing.T) {
			const id = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			const text = "почему птицы поют"
			var live atomic.Int32
			started := make(chan struct{})
			done := make(chan struct{})
			gen := func(ctx context.Context, s string, reset bool, emit func(string) error) error {
				defer close(done)
				if !reset || s != text {
					t.Error("not isolated")
				}
				close(started)
				if mode == "error" {
					return io.ErrUnexpectedEOF
				}
				if mode == "accept" {
					return emit("early")
				}
				<-ctx.Done()
				return ctx.Err()
			}
			h := previewRoutes("key", routes("key", func(ctx context.Context, s string, reset bool, emit func(string) error) error {
				live.Add(1)
				return confirmedAnswer(ctx, s, !reset, emit, func() error { return emit("normal") })
			}), gen)
			post := func(ctx context.Context, path, ticket, body string) *httptest.ResponseRecorder {
				r := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(body))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("X-Preview-ID", ticket)
				if mode != "auth" {
					r.Header.Set("Authorization", "Bearer key")
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				return w
			}
			if mode == "auth" || mode == "command" {
				if post(t.Context(), "/v1/draft", id, `{"text":"почему поставь таймер ответь коротко"}`).Code < 400 {
					t.Fatal("unsafe draft")
				}
				return
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			res := make(chan *httptest.ResponseRecorder, 1)
			go func() { res <- post(ctx, "/v1/draft", id, `{"text":"`+text+`"}`) }()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("no preview")
			}
			if live.Load() != 0 {
				t.Fatal("live turn before confirmation")
			}
			if mode == "cancel" {
				cancel()
				<-res
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("leak")
				}
				return
			}
			ticket := id
			body := `{"text":"` + text + `"}`
			if mode == "wrong" {
				ticket = strings.Repeat("b", 32)
			}
			if mode == "mismatch" {
				body = `{"text":"почему птицы летят"}`
			}
			if mode == "reset" {
				body = `{"reset":true,"text":"` + text + `"}`
			}
			w := post(t.Context(), "/v1/turn", ticket, body)
			if strings.Contains(w.Body.String(), "early") != (mode == "accept") || !strings.Contains(w.Body.String(), "done") {
				t.Fatal(w.Body.String())
			}
			cancel()
			if (<-res).Body.Len() != 0 {
				t.Fatal("preview leaked")
			}
			if !strings.Contains(post(t.Context(), "/v1/turn", id, body).Body.String(), "normal") {
				t.Fatal("replay")
			}
		})
	}
}
