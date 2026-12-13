package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"

	"testing"
	"time"
)

func signedOTA(t *testing.T) *otaRelease {
	t.Helper()
	path := os.Getenv("OTA_TEST_IMAGE")
	if path == "" {
		t.Skip("requires signed release")
	}
	image, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VOICE_OTA_FROM", os.Getenv("OTA_TEST_FROM"))
	t.Setenv("VOICE_OTA_SOURCE_ELF", os.Getenv("OTA_TEST_ELF"))
	t.Setenv("VOICE_OTA_UNTIL", time.Now().UTC().Add(20*time.Minute).Format(time.RFC3339))
	o, err := loadOTA(path, fmt.Sprintf("%x", sha256.Sum256(image)), "wss://example.test/voice/ws")
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestSignedOTA(t *testing.T) {
	o := signedOTA(t)
	path := t.TempDir() + "/candidate.bin"
	for _, i := range []int{1024, len(o.image) - 4096 + 820} {
		bad := bytes.Clone(o.image)
		bad[i] ^= 1
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadOTA(path, fmt.Sprintf("%x", sha256.Sum256(bad)), "wss://example.test"); err == nil {
			t.Fatalf("accepted modified image at %d with recalculated SHA", i)
		}
	}
	for _, v := range []string{o.to, "1000.0.0", "2..0", ""} {
		if newer(v, o.to) {
			t.Fatalf("invalid source %q", v)
		}
	}
}

func TestReleaseTLS(t *testing.T) {
	if os.Getenv("OTA_TEST_TLS") != "1" {
		t.Skip("full transfer")
	}
	o := signedOTA(t)
	b := &bridge{ota: o, deviceID: "test", deviceToken: "fixture"}
	server := httptest.NewUnstartedServer(b.routes())
	o.url = "https://" + server.Listener.Addr().String() + otaPath + "test"
	server.StartTLS()
	defer server.Close()
	var got bytes.Buffer
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(o.image))
	for _, end := range []int{623616, len(o.image) - 16530, len(o.image)} {
		req, err := http.NewRequest("GET", o.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		start := got.Len()
		status := 200
		if start > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", start))
			req.Header.Set("If-Match", tag)
			status = 206
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status || resp.Header.Get("ETag") != tag || resp.ContentLength != int64(len(o.image)-start) {
			t.Fatal("wrong HTTP metadata")
		}
		if start > 0 && resp.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", start, len(o.image)-1, len(o.image)) {
			t.Fatal("wrong offset")
		}
		_, err = io.CopyN(&got, resp.Body, int64(end-start))
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("HTTP %d: %d..%d", status, start, got.Len())
	}
	if !bytes.Equal(got.Bytes(), o.image) {
		t.Fatal("download differs")
	}

}
