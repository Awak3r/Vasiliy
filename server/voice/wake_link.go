package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxStandbyWake = 3 + 64000 + 36

var standbyWakeHTTP = &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{IdleConnTimeout: 30 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (b *bridge) standbyWake(p []byte) []byte {
	if len(p) < 3+6400+36 || len(p) > maxStandbyWake || len(p)%2 != 1 || !bytes.Equal(p[:3], []byte("WQ1")) {
		return []byte("WE1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if b.wakeRelay != nil {
		return b.wakeRelay(ctx, p[3:])
	}
	return relayWake(ctx, p[3:])
}
func relayWake(ctx context.Context, p []byte) []byte {
	req, err := http.NewRequestWithContext(ctx, "POST", "http://127.0.0.1:18796/voice/wake", bytes.NewReader(p))
	if err != nil {
		return []byte("WE1")
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := standbyWakeHTTP.Do(req)
	if err != nil {
		return []byte("WE1")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return []byte("WE1")
	}
	sealed, err := io.ReadAll(io.LimitReader(resp.Body, 30))
	if err != nil || len(sealed) != 29 {
		return []byte("WE1")
	}
	out := append([]byte("WA1"), sealed...)
	header := resp.Header.Get("X-Voice-Wake-Timing")
	a, g, ok := strings.Cut(header, ",")
	if ok && len(header) <= 12 {
		x, e := strconv.ParseUint(a, 10, 32)
		y, f := strconv.ParseUint(g, 10, 32)
		if e == nil && f == nil && x <= y && y <= 30000 {
			out = append(out, header...)
		}
	}
	return out
}
