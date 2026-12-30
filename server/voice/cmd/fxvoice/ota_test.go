package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestFXOTA(t *testing.T) {
	var telemetry bytes.Buffer
	oldWriter := log.Writer()
	log.SetOutput(&telemetry)
	t.Cleanup(func() { log.SetOutput(oldWriter) })

	secret := "secret-internal"
	auth := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("vasiliy-fx-ota-v1:"+secret)))
	image := strings.Repeat("binarydata", 1024)
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(image)))
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/"+sum, []byte(image), 0600); err != nil {
		t.Fatal(err)
	}
	path := "/voice/firmware/" + strings.Repeat("a", 48)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "vasiliy-awak3r.fxtun.ru" || r.Header.Get("Cookie") != "" {
			t.Error("bad upstream")
		}
		if r.Method == "POST" && r.URL.Path == "/voice/bootstrap/"+secret {
			fmt.Fprintf(w, `{"websocket":{"token":"%s"},"server_time":{"timestamp":123},"firmware":{"version":"2.6.17","url":"https://vasiliy-awak3r.fxtun.ru%s"}}`, secret, path)
			return
		}
		if r.Method == "HEAD" && r.URL.Path == path {
			w.Header().Set("ETag", `"`+sum+`"`)
			w.Header().Set("Content-Length", fmt.Sprint(len(image)))
			return
		}
		http.NotFound(w, r)
	}))
	defer mock.Close()
	g := otaGate(secret, "device", mock.URL, dir, http.NotFoundHandler())
	for _, c := range []struct {
		path, auth string
		code       int
	}{{"/voice/bootstrap", auth, 200}, {"/voice/bootstrap", secret, 401}, {"/voice/bootstrap?x", auth, 404}, {path, "", 206}, {path + "x", "", 404}, {strings.ReplaceAll(path, "aaa", "bbb"), "", 404}, {"/internal/board", auth, 404}} {
		m := "GET"
		if strings.HasPrefix(c.path, "/voice/bootstrap") {
			m = "POST"
		}
		r := httptest.NewRequest(m, c.path, nil)
		r.Header.Set("Device-Id", "device")
		r.Header.Set("Authorization", c.auth)
		r.Header.Set("Cookie", "x=y")
		r.Header.Set("Range", "bytes=20-")
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != c.code || strings.Contains(w.Body.String(), secret) || w.Code == 200 && !strings.Contains(w.Body.String(), path) || w.Code == 206 && w.Body.String() != image[20:] {
			t.Errorf("%s status %d", c.path, w.Code)
		}
	}
	trace := telemetry.String()
	if !strings.Contains(trace, "offer=true") || !strings.Contains(trace, "status=206 bytes=10220") || strings.Contains(trace, path) || strings.Contains(trace, secret) {
		t.Fatalf("missing or sensitive OTA metadata in trace: %q", trace)
	}

}
