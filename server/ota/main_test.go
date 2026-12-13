package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRoutes(t *testing.T) {
	h := routes("quandong-s3-dev", nil)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/healthz", "", 200},
		{"GET", "/firmware.bin", "", 404},
		{"POST", "/xiaozhi/ota/extra", "", 404},
		{"POST", "/xiaozhi/ota/", "{} {}", 400},
		{"POST", "/xiaozhi/ota/", strings.Repeat(" ", 16385), 400},
		{"POST", "/xiaozhi/ota/", `{"board":{"name":"other"},"application":{"version":"2.6.0"}}`, 403},
		{"POST", "/xiaozhi/ota/", `{"board":{"name":"quandong-s3-dev"},"application":{"version":"2.6.0"}}`, 200},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if w.Code != tc.status {
			t.Fatalf("%s %s: got %d, want %d", tc.method, tc.path, w.Code, tc.status)
		}
		if tc.method == "POST" && tc.status == 200 {
			var reply map[string]map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || reply["firmware"]["version"] != "2.6.0" || reply["firmware"]["url"] != "" {
				t.Fatalf("unexpected OTA reply: %s", w.Body.String())
			}
		}
	}
}

func TestTargetedRelease(t *testing.T) {
	h := routes("quandong-s3-dev", &release{
		origin: "https://ota.example.org", deviceID: "02:00:00:00:00:01",
		from: "2.6.1", version: "2.6.2", image: []byte("candidate"),
	})
	for _, tc := range []struct{ device, running, want string }{
		{"02:00:00:00:00:01", "2.6.1", "https://ota.example.org/firmware.bin"},
		{"02:00:00:00:00:02", "2.6.1", ""},
		{"02:00:00:00:00:01", "2.6.2", ""},
	} {
		r := httptest.NewRequest("POST", "/xiaozhi/ota/", strings.NewReader(`{"board":{"name":"quandong-s3-dev"},"application":{"version":"`+tc.running+`"}}`))
		r.Header.Set("Device-Id", tc.device)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var reply map[string]map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || w.Code != 200 || reply["firmware"]["url"] != tc.want {
			t.Fatalf("unexpected OTA reply: %d %s", w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/firmware.bin", nil))
	if w.Code != 200 || w.Body.String() != "candidate" || w.Header().Get("Content-Length") != "9" {
		t.Fatalf("unexpected image reply: %d %s", w.Code, w.Body.String())
	}
}
