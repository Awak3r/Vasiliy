package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPanelPublicBoundary(t *testing.T) {
	scope := strings.Repeat("a", 64)
	called := 0
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		if r.Host != "127.0.0.1:18791" || r.Header.Get("X-Vasiliy-Panel-Key") != "" || r.Header.Get("Authorization") != "" || r.Method == "POST" && r.Header.Get("Origin") != "http://127.0.0.1:18791" {
			t.Error("unsanitized internal request")
		}
		w.WriteHeader(204)
	})
	h := publicPanel("vasya.awak3r.ru", "127.0.0.1:18791", scope, inner)
	for _, tt := range []struct {
		path, host, method, key, origin string
		result                          int
	}{
		{"/panel", "vasya.awak3r.ru", "GET", "", "", 403},
		{"/panel", "wrong.example", "GET", scope, "", 403},
		{"/api/panel/intercom", "vasya.awak3r.ru", "POST", scope, "https://wrong.example", 403},
		{"/api/panel/intercom", "vasya.awak3r.ru", "POST", scope, "", 403},
		{"/api/panel/intercom", "vasya.awak3r.ru", "POST", scope, "https://vasya.awak3r.ru", 204},
		{"/api/memory", "vasya.awak3r.ru", "POST", scope, "https://vasya.awak3r.ru", 404},
		{"/api/memory", "vasya.awak3r.ru", "GET", scope, "", 404},
		{"/api/panel/memory-status", "vasya.awak3r.ru", "GET", scope, "", 204},
		{"/api/panel/memory-status", "vasya.awak3r.ru", "POST", scope, "https://vasya.awak3r.ru", 404},
		{"/api/panel/memory-records", "vasya.awak3r.ru", "GET", scope, "", 204},
		{"/api/panel/memory-records", "vasya.awak3r.ru", "GET", "", "", 403},
		{"/api/panel/memory-records", "vasya.awak3r.ru", "POST", scope, "https://vasya.awak3r.ru", 404},
		{"/api/memory", "vasya.awak3r.ru", "GET", scope, "https://wrong.example", 403},
		{"/v1/memory", "vasya.awak3r.ru", "GET", scope, "", 404},
		{"/api/chat", "vasya.awak3r.ru", "POST", scope, "https://vasya.awak3r.ru", 404},
		{"/voice/ws", "vasya.awak3r.ru", "GET", scope, "", 404},
		{"/panel", "vasya.awak3r.ru", "GET", scope, "", 204},
	} {
		r := httptest.NewRequest(tt.method, "http://"+tt.host+tt.path, nil)
		r.Header.Set("Origin", tt.origin)
		r.Header.Set("X-Vasiliy-Panel-Key", tt.key)
		r.Header.Set("Authorization", "untrusted")
		z := httptest.NewRecorder()
		h.ServeHTTP(z, r)
		if z.Code != tt.result {
			t.Errorf("%s %s: %d != %d", tt.method, tt.path, z.Code, tt.result)
		}
	}
	if called != 4 {
		t.Fatal(called)
	}
}
