package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestForgetViaTurn(t *testing.T) {
	m, err := openMemory(t.TempDir() + "/profile.json")
	if err != nil {
		t.Fatal(err)
	}
	if m.edit("enabled", "", true) != nil || m.edit("goal:гитара", "хочу научиться играть на гитаре", false) != nil {
		t.Fatal("setup")
	}
	h := routes("token", func(context.Context, string, bool, func(string) error) error {
		t.Error("forwarded local delete")
		return nil
	}, memoryRuntime{store: m})
	r := httptest.NewRequest("POST", "/v1/turn", strings.NewReader(`{"text":"вася забудь про гитару"}`))
	r.Header.Set("Authorization", "Bearer token")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), "Удалил") || len(m.Rules) != 0 {
		t.Fatal(w.Body.String())
	}
}

func TestApprovedFaces(t *testing.T) {
	for _, name := range strings.Fields("neutral happy surprised thinking sleepy sad angry skeptical proud wink worried embarrassed excited serious curious confused laughing relaxed") {
		var got, spoken string
		f := faceStream{face: func(m string) error { got = m; return nil }, text: func(s string) error { spoken += s; return nil }}
		for _, r := range "[" + name + "] Привет" {
			if err := f.push(string(r)); err != nil {
				t.Fatal(err)
			}
		}
		if got != name || spoken != "Привет" || !strings.Contains(faceInstructions, "["+name+"]") {
			t.Errorf("%s: got %s, %q", name, got, spoken)
		}
	}
}

func TestFaceStream(t *testing.T) {
	h := routes("secret", func(_ context.Context, _ string, _ bool, emit func(string) error) error {
		for _, part := range []string{"[sur", "prised] Ого! ", "[", "happy] Вот это да!", " [broken] Номер [42].", "[hap"} {
			if err := emit(part); err != nil {
				return err
			}
		}
		return nil
	})
	for _, voice := range []bool{true, false} {
		r := httptest.NewRequest("POST", "/v1/turn", strings.NewReader(`{"text":"Привет"}`))
		r.Header.Set("Authorization", "Bearer secret")
		r.Header.Set("Content-Type", "application/json")
		if voice {
			r.Header.Set("X-Robot-Face", "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		body := w.Body.String()
		var spoken strings.Builder
		dec := json.NewDecoder(strings.NewReader(body))
		for dec.More() {
			var e event
			if err := dec.Decode(&e); err != nil {
				t.Fatal(err)
			}
			if e.Type == "delta" {
				spoken.WriteString(e.Text)
			}
		}
		if spoken.String() != "Ого! Вот это да! Номер [42]." {
			t.Fatal(body)
		}
		if voice {
			if strings.Count(body, `"type":"emotion"`) != 3 || !strings.Contains(body, `"emotion":"neutral"`) || strings.Index(body, `"emotion":"surprised"`) < 0 || strings.Index(body, `"emotion":"happy"`) < strings.Index(body, "Ого!") {
				t.Fatal(body)
			}
		} else if strings.Contains(body, "emotion") {
			t.Fatal(body)
		}
	}
}

func TestLocalBrowserStream(t *testing.T) {
	h := localUI(t.TempDir(), "127.0.0.1:8790", "test-token", routes("test-token", func(_ context.Context, text string, reset bool, emit func(string) error) error {
		if text != "привет" || !reset {
			t.Fatalf("got %q, reset=%v", text, reset)
		}
		return emit("На связи.")
	}))
	for _, origin := range []string{"http://foreign.test", "http://127.0.0.1:8790"} {
		r := httptest.NewRequest("POST", "http://127.0.0.1:8790/api/chat", strings.NewReader(`{"text":"привет","reset":true}`))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if origin == "http://foreign.test" {
			if w.Code != 403 {
				t.Fatalf("foreign origin: %d", w.Code)
			}
		} else if w.Code != 200 || !strings.Contains(w.Body.String(), `{"type":"delta","text":"На связи."}`) || !strings.Contains(w.Body.String(), `{"type":"done"}`) {
			t.Fatalf("stream: %d %s", w.Code, w.Body)
		}
	}
}

func TestStream(t *testing.T) {
	h := routes("secret", func(_ context.Context, text string, reset bool, emit func(string) error) error {
		if text != "привет" || !reset {
			t.Fatalf("got %q, reset=%v", text, reset)
		}
		return emit("На связи.")
	})
	for _, token := range []string{"wrong", "secret"} {
		r := httptest.NewRequest(http.MethodPost, "/v1/turn", strings.NewReader(`{"text":"привет","reset":true}`))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		body, _ := io.ReadAll(w.Result().Body)
		if token == "wrong" && w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated: %d", w.Code)
		}
		if token == "secret" && (w.Code != 200 || !strings.Contains(string(body), `{"type":"delta","text":"На связи."}`) || !strings.Contains(string(body), `{"type":"done"}`)) {
			t.Fatalf("%d %s", w.Code, body)
		}
	}
}
