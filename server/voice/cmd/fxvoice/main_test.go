package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGate(t *testing.T) {
	secret := "test-only-not-real"
	scoped := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("vasiliy-fx-v1:"+secret)))
	g := gate(secret, "device", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret || r.Header.Get("Cookie") != "" {
			t.Fatal("wrong upstream credentials")
		}
		w.WriteHeader(204)
	}))
	for _, c := range []struct {
		path, auth string
		code       int
	}{{"/voice/ws?inbox=1", scoped, 204}, {"/internal/board", scoped, 404}, {"/internal/wake-diag", scoped, 404}, {"/voice/ws?inbox=1", "Bearer " + secret, 401}, {"/voice/ws?inbox=1", "", 401}, {"/voice/ws?x", scoped, 404}, {"/voice/ws", scoped, 400}, {"/voice/%77s", scoped, 404}} {
		r := httptest.NewRequest("GET", c.path, nil)
		r.Header.Set("Device-Id", "device")
		r.Header.Set("Protocol-Version", "1")
		r.Header.Set("Cookie", "x=y")
		r.Header.Set("Authorization", c.auth)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != c.code {
			t.Errorf("%s: %d", c.path, w.Code)
		}
	}
}

func TestGateWakeDiagnosticsCapability(t *testing.T) {
	const secret = "test-only-not-real"
	scoped := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("vasiliy-fx-v1:"+secret)))
	for _, c := range []struct {
		standby, diag []string
		want          string
	}{
		{[]string{"1"}, []string{"1"}, "1"}, {nil, []string{"1"}, ""}, {[]string{"1"}, []string{"1", "1"}, ""}, {[]string{"1"}, []string{"2"}, ""},
	} {
		g := gate(secret, "device", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if v := r.Header.Get("X-Voice-Wake-Diag"); v != c.want {
				t.Errorf("forwarded %q, want %q", v, c.want)
			}
			w.WriteHeader(204)
		}))
		r := httptest.NewRequest("GET", "/voice/ws", nil)
		r.Header = http.Header{"Authorization": {scoped}, "Device-Id": {"device"}, "Protocol-Version": {"1"}, "Connection": {"Upgrade"}, "Upgrade": {"websocket"}, "X-Voice-Standby": c.standby, "X-Voice-Wake-Diag": c.diag}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
}
