package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gorilla/websocket"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const intercomTTL = 90 * time.Second
const intercomMax = 240

type intercomStatus struct {
	State   string     `json:"state"`
	Expires *time.Time `json:"expires,omitempty"`
}

// One pending message in RAM. Text is removed on claim, cancellation or expiry.
// A failed playback is never replayed automatically (it may already be audible).
type intercomQueue struct {
	mu               sync.Mutex
	key, text, state string
	expires          time.Time
	timer            *time.Timer
	wake             chan struct{}
}

func (q *intercomQueue) expire(now time.Time) {
	if q.state == "queued" && !now.Before(q.expires) {
		q.text = ""
		q.state = "expired"
		q.expires = time.Time{}
		if q.timer != nil {
			q.timer.Stop()
			q.timer = nil
		}
	}
}
func (q *intercomQueue) status(now time.Time) intercomStatus {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expire(now)
	if q.state == "" {
		return intercomStatus{State: "empty"}
	}
	st := intercomStatus{State: q.state}
	if q.state == "queued" {
		t := q.expires
		st.Expires = &t
	}
	return st
}
func (q *intercomQueue) put(text string, now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expire(now)
	if q.state == "queued" || q.state == "sending" {
		return false
	}
	q.text, q.state, q.expires = text, "queued", now.Add(intercomTTL)
	if q.wake != nil {
		select {
		case q.wake <- struct{}{}:
		default:
		}
	}
	q.timer = time.AfterFunc(intercomTTL, func() { q.mu.Lock(); defer q.mu.Unlock(); q.expire(time.Now()) })
	return true
}
func (q *intercomQueue) take(now time.Time) (string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expire(now)
	if q.state != "queued" {
		return "", false
	}
	t := q.text
	q.text, q.state = "", "sending"
	if q.timer != nil {
		q.timer.Stop()
		q.timer = nil
	}
	return t, true
}
func (q *intercomQueue) cancel(now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expire(now)
	if q.state != "queued" {
		return false
	}
	q.text, q.state = "", "cancelled"
	if q.timer != nil {
		q.timer.Stop()
		q.timer = nil
	}
	return true
}
func (q *intercomQueue) finish(ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state != "sending" {
		return
	}
	q.state = "failed"
	if ok {
		q.state = "sent"
	}
}
func normalizeIntercom(text string) string {
	if !utf8.ValidString(text) {
		return ""
	}
	for _, c := range text {
		if (unicode.IsControl(c) && !strings.ContainsRune("\n\r\t", c)) || unicode.In(c, unicode.Cf) {
			return ""
		}
	}
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) > intercomMax {
		return ""
	}
	return text
}

func (q *intercomQueue) serve(w http.ResponseWriter, r *http.Request) {
	if !statusKey.MatchString(q.key) || !eq(r.Header.Get("Authorization"), "Bearer "+q.key) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	now := time.Now()
	code := 200
	switch r.Method {
	case http.MethodGet:
	case http.MethodDelete:
		if !q.cancel(now) {
			http.Error(w, "Сообщение уже не ждёт отправки.", 409)
			return
		}
	case http.MethodPost:
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if kind != "application/json" {
			http.Error(w, "Ожидается текст сообщения.", 415)
			return
		}
		var req struct{ Text string }
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "Неверный формат сообщения.", 400)
			return
		}
		text := normalizeIntercom(req.Text)
		if text == "" {
			http.Error(w, "Нужно сообщение от 1 до 240 знаков.", 400)
			return
		}
		if !q.put(text, now) {
			http.Error(w, "Сначала дождись или отмени предыдущее сообщение.", 409)
			return
		}
		code = 202
	default:
		http.Error(w, "method not allowed", 405)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(q.status(now))
}

func (s *session) pendingIntercom(ctx context.Context) error {
	text, ok := s.bridge.intercom.take(time.Now())
	if !ok {
		return nil
	}
	success := false
	defer func() { s.bridge.intercom.finish(success) }()
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	chunks := make(chan spokenChunk, 3)
	done := make(chan error, 1)
	go func() {
		defer close(chunks)
		push := func(c spokenChunk) error {
			select {
			case chunks <- c:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		full := func() error {
			pcm, err := renderSpeech(ctx, text, "neutral", os.Getenv("VOICE_STYLE"))
			if err != nil {
				return err
			}
			return encodePhrase(ctx, pcm, text, "neutral", push)
		}
		if os.Getenv("VOICE_STREAM") == "1" && os.Getenv("VOICE_WORKER") == "1" && speechRate("neutral", os.Getenv("VOICE_STYLE")) == 22050 {
			done <- withStreamFallback(func(send func(spokenChunk) error) error { return livePhrase(ctx, text, "neutral", send) }, push, full)
		} else {
			done <- full()
		}
	}()
	if err := s.play(ctx, time.Now(), chunks); err != nil {
		return err
	}
	if err := <-done; err != nil {
		return err
	}
	if err := s.confirmIntercom(ctx); err != nil {
		return err
	}
	success = true
	return nil
}

// A successful write only hands bytes to the proxy. The ordered Pong proves
// the board read through the final TTS control frame, not that anyone heard it.
func (s *session) confirmIntercom(ctx context.Context) error {
	const marker = "intercom-stop"
	deadline := time.Now().Add(8 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := s.conn.SetReadDeadline(deadline); err != nil {
		return err
	}
	s.conn.SetPongHandler(func(payload string) error {
		if payload == marker {
			return errIntercomConfirmed
		}
		return nil
	})
	if err := s.conn.WriteControl(websocket.PingMessage, []byte(marker), deadline); err != nil {
		return err
	}
	for n := 0; n < 8; n++ {
		_, _, err := s.conn.ReadMessage()
		if errors.Is(err, errIntercomConfirmed) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return errors.New("intercom confirmation not received")
}

var errIntercomConfirmed = errors.New("intercom confirmed")
