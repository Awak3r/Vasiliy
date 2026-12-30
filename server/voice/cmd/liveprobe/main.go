// Synthetic-audio benchmark only. No microphone, production profile or board.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

const endpoint = "wss://api.openai.com/v1/live/sessions"
const model = "gpt-live-1.2"
const syntheticQuestion = "Почему небо голубое? Ответь по-русски одним содержательным предложением."
const frameBytes = 1920 // 40ms at 24kHz, PCM16LE mono

type result struct {
	Mode         string `json:"mode"`
	FirstVoiced  *int64 `json:"first_voiced_from_last_speech_ms"`
	BackendMS    *int64 `json:"codex_ms"`
	AfterBackend *int64 `json:"first_audio_after_codex_from_last_speech_ms"`
	Delegated    bool   `json:"delegated"`
	Transcript   string `json:"synthetic_output_transcript"`
}

func loud(p []byte) bool {
	for i := 0; i+1 < len(p); i += 2 {
		v := int16(binary.LittleEndian.Uint16(p[i:]))
		if v > 400 || v < -400 {
			return true
		}
	}
	return false
}

func probe(ctx context.Context, url, key string, pcm []byte, backend func(context.Context) (string, error), out io.Writer) (result, error) {
	r := result{Mode: "live"}
	if backend != nil {
		r.Mode = "live+codex"
	}
	if len(pcm) == 0 || len(pcm)%2 != 0 || len(pcm) > 12*48000 {
		return r, errors.New("use at most 12s of PCM16LE mono 24kHz")
	}
	end := 0
	for i := 0; i < len(pcm); i += frameBytes {
		if loud(pcm[i:min(i+frameBytes, len(pcm))]) {
			end = i/frameBytes + 1
		}
	}
	if end == 0 {
		return r, errors.New("no voiced input")
	}
	headers := http.Header{}
	if key != "" {
		headers.Set("Authorization", "Bearer "+key)
	}
	c, res, err := websocket.DefaultDialer.DialContext(ctx, url, headers)
	if err != nil {
		if res != nil {
			res.Body.Close()
			return r, fmt.Errorf("live handshake HTTP %d", res.StatusCode)
		}
		return r, errors.New("live handshake failed")
	}
	job, cancel := context.WithCancel(ctx)
	defer cancel()
	defer c.Close()
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(20 * time.Second)
	}
	c.SetReadLimit(262144)
	c.SetReadDeadline(deadline)
	var mu sync.Mutex
	send := func(m map[string]any) error {
		mu.Lock()
		defer mu.Unlock()
		c.SetWriteDeadline(minTime(deadline, time.Now().Add(2*time.Second)))
		return c.WriteJSON(m)
	}
	defer send(map[string]any{"type": "session.close"})
	instruction := "Отвечай по-русски кратко и сразу по сути, без приветствий. В обычном режиме отвечай самостоятельно."
	if backend != nil {
		instruction = "После первого вопроса обязательно передай задачу внешнему помощнику. Не отвечай по существу до получения результата. Когда придёт результат, сразу произнеси его по-русски, без вступления."
	}
	start := map[string]any{"type": "session.start", "session": map[string]any{"model": model, "instructions": instruction, "store": false, "speech_eagerness": "medium", "delegation": map[string]string{"type": "client"}, "audio": map[string]any{"format": map[string]any{"type": "audio/pcm", "rate": 24000}, "output": map[string]string{"voice": "marin"}}}}
	if send(start) != nil {
		return r, errors.New("session.start write failed")
	}
	var first struct {
		Type string `json:"type"`
	}
	if c.ReadJSON(&first) != nil || first.Type != "session.started" {
		return r, errors.New("provider did not start Live session")
	}
	startAudio := time.Now()
	boundary := startAudio.Add(time.Duration(end) * 40 * time.Millisecond).Round(0)
	feedDone := make(chan error, 1)
	go func() {
		for i := 0; i < end+35; i++ { // 1.4s of silence lets the live endpoint close the turn.
			frame := make([]byte, frameBytes)
			off := i * frameBytes
			if off < len(pcm) && i < end {
				copy(frame, pcm[off:])
			}
			timer := time.NewTimer(time.Until(startAudio.Add(time.Duration(i+1) * 40 * time.Millisecond)))
			select {
			case <-job.Done():
				timer.Stop()
				feedDone <- job.Err()
				return
			case <-timer.C:
			}
			if e := send(map[string]any{"type": "session.input_audio.append", "audio": base64.StdEncoding.EncodeToString(frame)}); e != nil {
				feedDone <- e
				c.Close()
				return
			}
		}
		feedDone <- nil
	}()
	type delivered struct {
		duration int64
		sent     time.Time
		err      error
	}
	backendDone := make(chan delivered, 1)
	var accepted *delivered
	var afterTranscript strings.Builder
	for {
		var ev struct {
			Type       string                      `json:"type"`
			Delta      string                      `json:"delta"`
			Delegation struct{ ID, Target string } `json:"delegation"`
		}
		if err := c.ReadJSON(&ev); err != nil {
			return r, errors.New("connection ended before probe finished")
		}
		if accepted == nil {
			mu.Lock() // couple the successful result write with its timing record
			select {
			case b := <-backendDone:
				if b.err != nil {
					mu.Unlock()
					return r, b.err
				}
				accepted = &b
				r.BackendMS = &b.duration
			default:
			}
			mu.Unlock()
		}
		switch ev.Type {
		case "error", "session.closed":
			return r, errors.New("provider ended the probe")
		case "session.delegation.created":
			if backend == nil || r.Delegated || ev.Delegation.Target != "client" || len(ev.Delegation.ID) == 0 || len(ev.Delegation.ID) > 512 {
				continue
			}
			r.Delegated = true
			id := ev.Delegation.ID
			go func() {
				t := time.Now()
				answer, e := backend(job)
				b := delivered{duration: time.Since(t).Milliseconds(), err: e}
				if e == nil {
					mu.Lock()
					b.sent = time.Now().Round(0)
					c.SetWriteDeadline(minTime(deadline, time.Now().Add(2*time.Second)))
					b.err = c.WriteJSON(map[string]any{"type": "session.commentary.append", "event_id": "fixture-result", "delegation_id": id, "content": answer})
					backendDone <- b
					mu.Unlock()
				} else {
					backendDone <- b
				}
				if b.err != nil {
					c.Close()
				}
			}()
		case "session.output_transcript.delta":
			if len(r.Transcript) < 2048 {
				r.Transcript += ev.Delta
				if accepted != nil {
					afterTranscript.WriteString(ev.Delta)
				}
			}
		case "session.output_audio.delta":
			pcm, er := base64.StdEncoding.DecodeString(ev.Delta)
			if er != nil || len(pcm)%2 != 0 {
				return r, errors.New("invalid output PCM")
			}
			if _, er = out.Write(pcm); er != nil {
				return r, er
			}
			if loud(pcm) {
				now := time.Now().Round(0)
				t := now.Sub(boundary).Milliseconds()
				if r.FirstVoiced == nil {
					r.FirstVoiced = &t
				}
				if accepted != nil && now.After(accepted.sent) && r.AfterBackend == nil {
					r.AfterBackend = &t
				}
			}
		}
		if r.FirstVoiced != nil && utf8.RuneCountInString(strings.TrimSpace(r.Transcript)) >= 12 && (backend == nil || (r.AfterBackend != nil && utf8.RuneCountInString(strings.TrimSpace(afterTranscript.String())) >= 12)) {
			return r, nil
		}
		select {
		case e := <-feedDone:
			if e != nil {
				return r, e
			}
		default:
		}
	}
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func askCodex(ctx context.Context, key string) (string, error) {
	p, _ := json.Marshal(map[string]string{"text": syntheticQuestion})
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:18790/v1/turn", bytes.NewReader(p))
	if e != nil {
		return "", e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	client := &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return "", errors.New("isolated Codex unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", errors.New("isolated Codex rejected turn")
	}
	d := json.NewDecoder(io.LimitReader(resp.Body, 8192))
	var text strings.Builder
	for {
		var x struct{ Type, Text string }
		if d.Decode(&x) != nil {
			break
		}
		switch x.Type {
		case "delta":
			text.WriteString(x.Text)
		case "done":
			if text.Len() > 0 && text.Len() < 2048 {
				return strings.TrimSpace(text.String()), nil
			}
		case "error":
			return "", errors.New("isolated Codex failed")
		}
	}
	return "", errors.New("incomplete Codex answer")
}

func main() {
	file := flag.String("pcm", "", "16-bit 24kHz mono little-endian fixture")
	check := flag.Bool("check-access", false, "verify public WebSocket handshake without a key; never open a billable session")
	delegate := flag.Bool("delegate", false, "use the restricted lab Codex on port 18790 with the paired synthetic question")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
	defer cancel()
	if *check {
		c, r, e := websocket.DefaultDialer.DialContext(ctx, endpoint, nil)
		if c != nil {
			c.Close()
		}
		if r != nil {
			r.Body.Close()
			fmt.Printf("unauthenticated handshake: HTTP %d\n", r.StatusCode)
			if r.StatusCode == 401 {
				return
			}
		}
		if e != nil {
			fmt.Fprintln(os.Stderr, "Live access probe:", e)
			os.Exit(1)
		}
		return
	}
	key := os.Getenv("OPENAI_API_KEY")
	if key == "" || *file == "" {
		fmt.Fprintln(os.Stderr, "set OPENAI_API_KEY securely and supply a synthetic PCM fixture")
		os.Exit(2)
	}
	pcm, e := os.ReadFile(*file)
	if e != nil {
		fmt.Fprintln(os.Stderr, "cannot open PCM fixture")
		os.Exit(2)
	}
	var backend func(context.Context) (string, error)
	if *delegate {
		token := os.Getenv("ROBOT_TOKEN")
		if len(token) < 32 {
			fmt.Fprintln(os.Stderr, "isolated Codex token missing")
			os.Exit(2)
		}
		backend = func(ctx context.Context) (string, error) { return askCodex(ctx, token) }
	}
	r, e := probe(ctx, endpoint, key, pcm, backend, io.Discard)
	json.NewEncoder(os.Stdout).Encode(r)
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
