// Forward voice and inbox requests separately from the OTA handler.
package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"github.com/gorilla/websocket"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"
)

func gate(secret, id string, next http.Handler) http.Handler {
	scoped := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("vasiliy-fx-v1:"+secret)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "GET" || r.URL.EscapedPath() != "/voice/ws" || (r.URL.RawQuery != "" && r.URL.RawQuery != "inbox=1") || r.ContentLength != 0 || len(r.Header.Values("Origin")) != 0 {
			http.NotFound(w, r)
			return
		}
		if len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte(scoped)) != 1 || !strings.EqualFold(r.Header.Get("Device-Id"), id) || r.Header.Get("Protocol-Version") != "1" {
			w.WriteHeader(401)
			return
		}
		upgrade := websocket.IsWebSocketUpgrade(r)
		if upgrade != (r.URL.RawQuery == "") {
			w.WriteHeader(400)
			return
		}
		h := make(http.Header)
		h.Set("Authorization", "Bearer "+secret)
		h.Set("Device-Id", id)
		h.Set("Protocol-Version", "1")
		if flags := r.Header.Values("X-Voice-Standby"); len(flags) > 0 {
			if !upgrade || len(flags) != 1 || flags[0] != "1" {
				w.WriteHeader(400)
				return
			}
			h.Set("X-Voice-Standby", "1")
		}
		if flags := r.Header.Values("X-Voice-Wake-Diag"); upgrade && h.Get("X-Voice-Standby") == "1" && len(flags) == 1 && flags[0] == "1" {
			h.Set("X-Voice-Wake-Diag", "1")
		}
		if flags := r.Header.Values("X-Voice-Wake-Link"); upgrade && h.Get("X-Voice-Standby") == "1" && len(flags) == 1 && flags[0] == "1" {
			h.Set("X-Voice-Wake-Link", "1")
		}
		if flags := r.Header.Values("X-Voice-Ota"); upgrade && h.Get("X-Voice-Standby") == "1" && len(flags) == 1 && flags[0] == "2" {
			h.Set("X-Voice-Ota", "2")
		}
		if upgrade {
			h.Set("Connection", "Upgrade")
			h.Set("Upgrade", "websocket")
			for _, k := range []string{"Sec-WebSocket-Key", "Sec-WebSocket-Version", "Client-Id"} {
				h.Set(k, r.Header.Get(k))
			}
		}
		r.Header = h
		next.ServeHTTP(w, r)
	})
}
func read(name string) string {
	b, err := os.ReadFile("settings/" + name)
	if err != nil {
		log.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}
func main() {
	secret, id := read("device"), read("id")
	if len(secret) < 32 || id == "" {
		log.Fatal("invalid settings")
	}
	target, _ := url.Parse("http://127.0.0.1:8792")
	proxy := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) { p.SetURL(target) }, Transport: &http.Transport{ResponseHeaderTimeout: 6 * time.Second, IdleConnTimeout: 45 * time.Second}}
	s := http.Server{Addr: "127.0.0.1:18796", Handler: wakeGate(secret, "http://127.0.0.1:8793/transcribe", otaGate(secret, id, target.String(), "releases/ota", gate(secret, id, proxy))), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	log.Fatal(s.ListenAndServe())
}
