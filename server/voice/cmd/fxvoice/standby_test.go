package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStandbyForward(t *testing.T) {
	const key = "test-lab"
	h := gate(key, "unit", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Voice-Standby") != "1" {
			t.Error("standby header dropped")
		}
		w.WriteHeader(204)
	}))
	r := httptest.NewRequest("GET", "/voice/ws", nil)
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Connection", "upgrade")
	r.Header.Set("Device-Id", "unit")
	r.Header.Set("Protocol-Version", "1")
	r.Header.Set("Authorization", fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("vasiliy-fx-v1:"+key))))
	r.Header.Set("X-Voice-Standby", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
	r.Header.Add("X-Voice-Standby", "1")
	r.Header.Set("Authorization", fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("vasiliy-fx-v1:"+key))))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
}
