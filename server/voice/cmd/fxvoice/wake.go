package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
	"xiaozhi/voice/internal/wake"
)

// v1: random nonce (12), Unix seconds (8 LE), AES-GCM PCM16LE + tag.
// Both directions authenticate the request header. Keys never cross the relay.
func wakeCipher(scope, secret string) cipher.AEAD {
	key := sha256.Sum256([]byte(scope + secret))
	b, err := aes.NewCipher(key[:])
	if err != nil {
		panic(err)
	}
	a, err := cipher.NewGCM(b)
	if err != nil {
		panic(err)
	}
	return a
}

const wakeStandbyPCMMax = 2 * 16000 * 2 // Existing standby limit.
const wakePCMMax = 100 * 512 * 2        // Extended HTTPS clip, same 16 kHz PCM16LE.
const wakeTailBytes = 160 * 32          // 160 ms of silence, no extra captured audio.

var wakeTail [wakeTailBytes]byte

func wakeGate(secret, endpoint string, next http.Handler) http.Handler {
	in, out := wakeCipher("vasiliy-wake-in-v1:", secret), wakeCipher("vasiliy-wake-out-v1:", secret)
	slot := make(chan struct{}, 1)
	seen := map[[12]byte]time.Time{}
	client := &http.Client{Timeout: 1800 * time.Millisecond, Transport: &http.Transport{IdleConnTimeout: 30 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/voice/wake" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" || r.URL.RawQuery != "" || r.URL.ForceQuery || len(r.Header.Values("Origin")) != 0 || r.Header.Get("Upgrade") != "" || r.Header.Get("Content-Type") != "application/octet-stream" {
			http.NotFound(w, r)
			return
		}
		entered := time.Now()
		const maxPacket = wakePCMMax + 36
		if r.ContentLength > maxPacket {
			w.WriteHeader(413)
			return
		}
		http.NewResponseController(w).SetReadDeadline(time.Now().Add(4 * time.Second))
		packet, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPacket))
		if err != nil || len(packet) < 6400+36 || len(packet)%2 != 0 {
			w.WriteHeader(400)
			return
		}
		hdr := packet[:20]
		nonce := [12]byte(hdr[:12])
		ts := int64(binary.LittleEndian.Uint64(hdr[12:]))
		now := time.Now()
		if ts < now.Unix()-20 || ts > now.Unix()+20 {
			w.WriteHeader(401)
			return
		}
		pcm, err := in.Open(nil, hdr[:12], packet[20:], hdr)
		if err != nil {
			w.WriteHeader(401)
			return
		}
		defer clear(pcm)
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		default:
			w.WriteHeader(429)
			return
		}
		for n, until := range seen {
			if now.After(until) {
				delete(seen, n)
			}
		}
		if _, replayed := seen[nonce]; replayed {
			w.WriteHeader(401)
			return
		}
		if len(seen) >= 64 {
			w.WriteHeader(429)
			return
		}
		seen[nonce] = now.Add(45 * time.Second)
		ctx, cancel := context.WithTimeout(r.Context(), 1800*time.Millisecond)
		defer cancel()
		// End padding helped some short cut words on the public-fixture
		// replay without making a second ASR request or relaxing Name.
		cap := wakeStandbyPCMMax
		if len(pcm) > cap {
			cap = wakePCMMax
		}
		pad := min(wakeTailBytes, cap-len(pcm))
		body := io.MultiReader(bytes.NewReader(pcm), bytes.NewReader(wakeTail[:pad]))
		req, err := http.NewRequestWithContext(ctx, "POST", endpoint, body)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		req.ContentLength = int64(len(pcm) + pad)
		asrStarted := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		defer resp.Body.Close()
		var v struct{ Text string }
		if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 2048)).Decode(&v) != nil {
			w.WriteHeader(503)
			return
		}
		asrMS := time.Since(asrStarted).Milliseconds()
		flag := byte(0)
		if wake.Name(v.Text) {
			flag = 1
		} else if wake.OneMinuteTimer(v.Text) {
			flag = 2
		}
		iv := make([]byte, 12)
		if _, err = rand.Read(iv); err != nil {
			w.WriteHeader(500)
			return
		}
		sealed := out.Seal(iv, iv, []byte{flag}, hdr)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Voice-Wake-Timing", fmt.Sprintf("%d,%d", asrMS, time.Since(entered).Milliseconds()))
		w.Write(sealed)
		log.Printf("wake check hit=%t elapsed_ms=%d", flag == 1, time.Since(now).Milliseconds())
	})
}
