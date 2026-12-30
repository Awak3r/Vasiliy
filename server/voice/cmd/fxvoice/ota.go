package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const fxHost = "vasiliy-awak3r.fxtun.ru"

var fxImage = regexp.MustCompile(`^/voice/firmware/[0-9a-f]{48}$`)
var digestTag = regexp.MustCompile(`^"[0-9a-f]{64}"$`)

// Count what the gate actually wrote, not what the device received or flashed.
type otaWriteTrace struct {
	http.ResponseWriter
	status, n int
}

func (t *otaWriteTrace) Unwrap() http.ResponseWriter { return t.ResponseWriter }
func (t *otaWriteTrace) WriteHeader(status int) {
	if t.status == 0 {
		t.status = status
	}
	t.ResponseWriter.WriteHeader(status)
}
func (t *otaWriteTrace) Write(p []byte) (int, error) {
	if t.status == 0 {
		t.status = http.StatusOK
	}
	n, err := t.ResponseWriter.Write(p)
	t.n += n
	return n, err
}

// Keep the master token and internal routes on loopback. Only the voice bridge
// can authorize a one-shot release, including each resumed download.
func otaGate(secret, id, local, dir string, next http.Handler) http.Handler {
	auth := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("vasiliy-fx-ota-v1:"+secret)))
	client := &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{IdleConnTimeout: 30 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	slots := make(chan struct{}, 2)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.EscapedPath()
		boot := path == "/voice/bootstrap"
		if !boot && !fxImage.MatchString(path) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.RawQuery != "" || r.URL.ForceQuery || len(r.Header.Values("Origin")) != 0 || r.Header.Get("Upgrade") != "" {
			http.NotFound(w, r)
			return
		}
		var body io.Reader
		method := "HEAD"
		if boot {
			if r.Method != "POST" || r.ContentLength > 16384 {
				http.NotFound(w, r)
				return
			}
			if len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte(auth)) != 1 || len(r.Header.Values("Device-Id")) != 1 || !strings.EqualFold(r.Header.Get("Device-Id"), id) {
				w.WriteHeader(401)
				return
			}
			body = http.MaxBytesReader(w, r.Body, 16384)
			method = "POST"
			path += "/" + secret
		} else if (r.Method != "GET" && r.Method != "HEAD") || r.ContentLength != 0 || len(r.Header.Values("Range")) > 1 || strings.Contains(r.Header.Get("Range"), ",") {
			http.NotFound(w, r)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.WriteHeader(503)
			return
		}
		started := time.Now()
		req, err := http.NewRequestWithContext(r.Context(), method, local+path, body)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		req.Host = fxHost
		if boot {
			req.Header.Set("Device-Id", id)
			req.Header.Set("User-Agent", r.UserAgent())
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			http.NotFound(w, r)
			return
		}
		if boot {
			var out struct {
				Time struct {
					Timestamp int64 `json:"timestamp"`
				} `json:"server_time"`
				Firmware *struct {
					URL     string `json:"url"`
					Version string `json:"version"`
				} `json:"firmware,omitempty"`
			}
			if json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&out) != nil {
				w.WriteHeader(502)
				return
			}
			if fw := out.Firmware; fw != nil && (!strings.HasPrefix(fw.URL, "https://"+fxHost+"/") || !fxImage.MatchString(strings.TrimPrefix(fw.URL, "https://"+fxHost))) {
				w.WriteHeader(502)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(out)
			if out.Firmware != nil {
				log.Printf("FX OTA: bootstrap offer=true write_ok=%t elapsed_ms=%d", err == nil, time.Since(started).Milliseconds())
			}
			return
		}
		// HEAD validates the random capability, expiry and boot state. Stream only
		// the hash-pinned local image instead of replaying the old proxy delays.
		tag := resp.Header.Get("ETag")
		if !digestTag.MatchString(tag) || resp.ContentLength < 8192 || resp.ContentLength > 0x3f0000 {
			w.WriteHeader(502)
			return
		}
		f, err := os.Open(dir + "/" + tag[1:65])
		if err != nil {
			log.Printf("FX OTA: image unavailable status=503")
			w.WriteHeader(503)
			return
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, resp.ContentLength+1))
		if err != nil || int64(len(data)) != resp.ContentLength || fmt.Sprintf(`"%x"`, sha256.Sum256(data)) != tag {
			log.Printf("FX OTA: image rejected status=502")
			w.WriteHeader(502)
			return
		}
		w.Header().Set("ETag", tag)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store, no-transform")
		http.NewResponseController(w).SetWriteDeadline(time.Now().Add(4 * time.Minute))
		trace := &otaWriteTrace{ResponseWriter: w}
		http.ServeContent(trace, r, "app.bin", time.Time{}, bytes.NewReader(data))
		log.Printf("FX OTA: %s status=%d bytes=%d expected=%s resumed=%t elapsed_ms=%d", r.Method, trace.status, trace.n, w.Header().Get("Content-Length"), r.Header.Get("Range") != "", time.Since(started).Milliseconds())
	})
}
