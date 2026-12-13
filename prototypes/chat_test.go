package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChat(t *testing.T) {
	h := newHandler(func(_ context.Context, prompt string) (string, error) {
		if !strings.Contains(prompt, "старшего брата") || !strings.Contains(prompt, "я устал") {
			t.Errorf("missing chat context: %q", prompt)
		}
		return "Отдохни немного.", nil
	})
	for _, c := range []struct {
		body string
		code int
		want string
	}{
		{`{"messages":[{"role":"user","text":"я устал"}]}`, 200, "Отдохни немного."},
		{`{"messages":[{"role":"system","text":"я устал"}]}`, 400, "error"},
	} {
		r := httptest.NewRequest("POST", "/api/chat", strings.NewReader(c.body))
		r.Host = address
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("got %d %s", w.Code, w.Body)
		}
	}
}
