package main

import (
	"crypto/subtle"
	"net/http"
	"sync"
	"time"
)

// publicPanel is a narrow facade, enabled only behind the authenticated TLS
// edge. Even local access to its socket needs the edge key.
func publicPanel(host, local, key string, inner http.Handler) http.Handler {
	var mu sync.Mutex
	var last time.Time
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		keys := r.Header.Values("X-Vasiliy-Panel-Key")
		origin := r.Header.Get("Origin")
		site := r.Header.Get("Sec-Fetch-Site")
		if r.Host != host || len(keys) != 1 || subtle.ConstantTimeCompare([]byte(keys[0]), []byte(key)) != 1 || (origin != "" && origin != "https://"+host) || (r.Method != http.MethodGet && origin != "https://"+host) || site == "cross-site" || site == "same-site" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/":
			if r.Method == http.MethodGet {
				http.Redirect(w, r, "/panel", http.StatusTemporaryRedirect)
				return
			}
		case "/panel", "/robot-eyes.html", "/api/panel/status":
			if r.Method == http.MethodGet {
				break
			}
			http.NotFound(w, r)
			return
		case "/api/memory":
			if r.Method == http.MethodGet || r.Method == http.MethodPost {
				break
			}
			http.NotFound(w, r)
			return
		case "/api/panel/intercom":
			if r.Method == http.MethodGet || r.Method == http.MethodDelete {
				break
			}
			if r.Method != http.MethodPost {
				http.NotFound(w, r)
				return
			}
			mu.Lock()
			now := time.Now()
			blocked := now.Sub(last) < 3*time.Second
			if !blocked {
				last = now
			}
			mu.Unlock()
			if blocked {
				w.Header().Set("Retry-After", "3")
				http.Error(w, "Подожди несколько секунд перед новым сообщением.", 429)
				return
			}
		default:
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/" {
			http.NotFound(w, r)
			return
		}
		q := r.Clone(r.Context())
		q.Host = local
		q.Header.Del("X-Vasiliy-Panel-Key")
		q.Header.Del("Authorization")
		if origin != "" {
			q.Header.Set("Origin", "http://"+local)
		}
		inner.ServeHTTP(w, q)
	})
}
