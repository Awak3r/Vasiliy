package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const (
	shortTestFrame   = 960
	shortTestAllowed = "стоп"
	shortTestFull    = "полное продолжение"
	shortTestReply   = "Тестовый ответ."
)

type shortTestFixture struct {
	conn      *websocket.Conn
	requests  chan int
	cancelled chan error
	replies   atomic.Int32
}

func newShortTestFixture(t *testing.T, enabled bool, speech []bool, recognition []string, blockFirst bool) *shortTestFixture {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires FFmpeg for the loopback speech path")
	}
	if _, err := os.Stat("/run/vasiliy-mic/arm"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("use an isolated machine with no microphone diagnostic armed")
	}
	t.Setenv("VOICE_WORKER", "1")
	t.Setenv("VOICE_STYLE", "")
	f := &shortTestFixture{requests: make(chan int, 8), cancelled: make(chan error, 1)}
	var classified, recognised atomic.Int32
	speechPCM, err := binary.Append(nil, binary.LittleEndian, offlineTone(22050, 4410))
	if err != nil {
		t.Fatal(err)
	}
	old := client
	client = &http.Client{Timeout: 4 * time.Second, Transport: offlineTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var body []byte
		switch {
		case r.URL.Host == "127.0.0.1:8794" && (r.URL.Path == "/start" || r.URL.Path == "/vad"):
			if r.URL.Path == "/start" {
				classified.Store(0)
			}
			idx := int(classified.Add(1)) - 1
			body = []byte("0")
			if idx < len(speech) && speech[idx] {
				body[0] = '1'
			}
		case r.URL.Host == "127.0.0.1:8793" && r.URL.Path == "/transcribe":
			i := int(recognised.Add(1)) - 1
			pcm, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				return nil, err
			}
			select {
			case f.requests <- len(pcm) / 2:
			default:
				return nil, errors.New("too many ASR requests")
			}
			if blockFirst && i == 0 {
				<-r.Context().Done()
				f.cancelled <- r.Context().Err()
				return nil, r.Context().Err()
			}
			if i >= len(recognition) {
				return nil, errors.New("unexpected ASR request")
			}
			body, _ = json.Marshal(map[string]string{"text": recognition[i]})
		case r.URL.Host == "127.0.0.1:8790" && r.URL.Path == "/v1/turn":
			f.replies.Add(1)
			var p struct{ Text string }
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil || (p.Text != shortTestAllowed && p.Text != shortTestFull) {
				return nil, fmt.Errorf("unexpected text request %q: %v", p.Text, err)
			}
			data, _ := json.Marshal(map[string]string{"type": "delta", "text": shortTestReply})
			body = append(data, []byte("\n{\"type\":\"done\"}\n")...)
		case r.URL.Host == "127.0.0.1:8794" && r.URL.Path == "/speak":
			text, err := io.ReadAll(io.LimitReader(r.Body, 1000))
			if err != nil || string(text) != shortTestReply {
				return nil, fmt.Errorf("unexpected TTS text %q: %v", text, err)
			}
			body = speechPCM
		default:
			return nil, fmt.Errorf("non-fixture request %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}
	t.Cleanup(func() { client = old })
	b := bridge{deviceToken: "short-fixture", deviceID: "short-fixture", active: make(chan struct{}, 1), asr: "http://127.0.0.1:8793/transcribe", shortEndpoint: enabled}
	exited := make(chan struct{})
	routes := b.routes()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(exited)
		routes.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	dial := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	conn, resp, err := dial.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/voice/ws", http.Header{
		"Authorization": {"Bearer short-fixture"}, "Device-Id": {"short-fixture"}, "Protocol-Version": {"1"},
	})
	if err != nil {
		if resp != nil {
			resp.Body.Close()
		}
		t.Fatal(err)
	}
	f.conn = conn
	t.Cleanup(func() {
		conn.Close()
		select {
		case <-exited:
		case <-time.After(time.Second):
			t.Error("loopback voice session did not exit")
		}
	})
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := conn.WriteJSON(map[string]any{"type": "hello", "version": 1, "transport": "websocket", "audio_params": map[string]any{"format": "opus", "sample_rate": 16000, "channels": 1}}); err != nil {
		t.Fatal(err)
	}
	var hello message
	if err := conn.ReadJSON(&hello); err != nil || hello.Type != "hello" {
		t.Fatalf("loopback hello: %#v, %v", hello, err)
	}
	return f
}

func shortTestAudio(t *testing.T, speech []bool, n int) [][]byte {
	t.Helper()
	pcm := make([]int16, n*shortTestFrame)
	for i, voiced := range speech {
		if voiced && i < n {
			copy(pcm[i*shortTestFrame:], offlineTone(16000, shortTestFrame))
		}
	}
	var packets [][]byte
	if err := encodeAudio(pcm, func(p []byte) error { packets = append(packets, bytes.Clone(p)); return nil }); err != nil {
		t.Fatal(err)
	}
	return packets
}

func (f *shortTestFixture) send(t *testing.T, packets [][]byte, mode, control string) {
	t.Helper()
	if mode != "" {
		if err := f.conn.WriteJSON(map[string]string{"type": "listen", "state": "start", "mode": mode}); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range packets {
		if err := f.conn.WriteMessage(websocket.BinaryMessage, p); err != nil {
			t.Fatal(err)
		}
	}
	if control == "abort" {
		if err := f.conn.WriteJSON(map[string]string{"type": "abort"}); err != nil {
			t.Fatal(err)
		}
	} else if control == "stop" {
		if err := f.conn.WriteJSON(map[string]string{"type": "listen", "state": "stop"}); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *shortTestFixture) asr(t *testing.T, n int) int {
	t.Helper()
	select {
	case got := <-f.requests:
		if n > 0 && got != n*shortTestFrame {
			t.Fatalf("ASR consumed %d samples, want %d", got, n*shortTestFrame)
		}
		return got
	case <-time.After(2 * time.Second):
		t.Fatal("missing ASR request")
	}
	return 0
}

func (f *shortTestFixture) read(t *testing.T, transcript string) time.Time {
	t.Helper()
	dec, err := newDecoder(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.close()
	f.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var voice time.Time
	sawSTT, sawReply := false, false
	for {
		kind, data, err := f.conn.ReadMessage()
		at := time.Now()
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.BinaryMessage {
			if !sawReply {
				t.Fatal("unexpected audio before answer")
			}
			if voice.IsZero() {
				if _, err := dec.feed(data, false); err != nil {
					t.Fatal(err)
				}
				for _, v := range dec.samples {
					if v > 400 || v < -400 {
						voice = at
						break
					}
				}
				dec.samples = dec.samples[:0]
			}
			continue
		}
		var e struct{ Type, State, Text string }
		if err := json.Unmarshal(data, &e); err != nil {
			t.Fatal(err)
		}
		switch {
		case e.Type == "stt":
			if sawSTT || e.Text != transcript {
				t.Fatalf("stale or invalid transcript %q, want %q", e.Text, transcript)
			}
			sawSTT = true
		case e.Type == "tts" && e.State == "sentence_start":
			if !sawSTT || sawReply || e.Text != shortTestReply {
				t.Fatalf("unexpected reply %q", e.Text)
			}
			sawReply = true
		case e.Type == "tts" && e.State == "stop":
			if !sawReply || voice.IsZero() || f.replies.Load() != 1 {
				t.Fatal("missing or duplicate response audio")
			}
			return voice
		}
	}
}

func TestShortUtteranceLoopback(t *testing.T) {
	shortSpeech := []bool{true, true}
	t.Run("flag-off", func(t *testing.T) {
		f := newShortTestFixture(t, false, shortSpeech, []string{shortTestAllowed}, false)
		f.send(t, shortTestAudio(t, shortSpeech, 102), "auto", "")
		f.asr(t, 102) // 100 quiet frames, the existing six-second threshold.
		f.read(t, shortTestAllowed)
	})
	t.Run("exact-phrase", func(t *testing.T) {
		f := newShortTestFixture(t, true, shortSpeech, []string{shortTestAllowed}, false)
		packets := shortTestAudio(t, shortSpeech, 22)
		f.send(t, packets[:14], "auto", "")
		f.asr(t, 14)
		// Leave ample scheduling time before the remaining simulated quiet frames.
		time.Sleep(100 * time.Millisecond)
		f.send(t, packets[14:], "", "")
		f.read(t, shortTestAllowed)
	})
	t.Run("non-allowlisted", func(t *testing.T) {
		f := newShortTestFixture(t, true, shortSpeech, []string{"стоп кран", shortTestFull}, false)
		packets := shortTestAudio(t, shortSpeech, 102)
		f.send(t, packets[:14], "auto", "")
		f.asr(t, 14)
		time.Sleep(100 * time.Millisecond)
		f.send(t, packets[14:], "", "")
		f.asr(t, 102)
		f.read(t, shortTestFull)
	})
	t.Run("resumed-speech", func(t *testing.T) {
		speech := make([]bool, 18)
		// 15 quiet frames (900ms) before the user resumes.
		speech[0], speech[1], speech[17] = true, true, true
		f := newShortTestFixture(t, true, speech, []string{shortTestAllowed, shortTestFull}, false)
		packets := shortTestAudio(t, speech, 30)
		f.send(t, packets[:14], "auto", "")
		f.asr(t, 14)
		time.Sleep(100 * time.Millisecond)
		f.send(t, packets[14:], "", "")
		if got := f.asr(t, 0); got <= 14*shortTestFrame {
			t.Fatalf("full ASR did not include resumed speech: %d samples", got)
		}
		f.read(t, shortTestFull)
	})
	t.Run("pending-at-cutoff", func(t *testing.T) {
		f := newShortTestFixture(t, true, shortSpeech, []string{"", shortTestFull}, true)
		packets := shortTestAudio(t, shortSpeech, 102)
		f.send(t, packets[:14], "auto", "")
		f.asr(t, 14)
		f.send(t, packets[14:], "", "")
		select {
		case err := <-f.cancelled:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("pending early ASR expired instead of being discarded: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("pending early ASR was not discarded at cutoff")
		}
		f.asr(t, 102)
		f.read(t, shortTestFull)
	})
	t.Run("abort-and-next-turn", func(t *testing.T) {
		f := newShortTestFixture(t, true, shortSpeech, []string{"", shortTestFull}, true)
		f.send(t, shortTestAudio(t, shortSpeech, 14), "auto", "")
		f.asr(t, 14)
		f.send(t, nil, "", "abort")
		select {
		case err := <-f.cancelled:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("short ASR expired instead of cancelling on abort: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("short ASR did not cancel on abort")
		}
		f.send(t, shortTestAudio(t, shortSpeech, 2), "manual", "stop")
		f.asr(t, 2)
		f.read(t, shortTestFull)
	})
}

// The timing run is separate so the default integration tests need not wait
// six real seconds on each baseline turn.
func TestShortUtteranceLoopbackTiming(t *testing.T) {
	input := os.Getenv("VASILIY_SHORT_TIMING_TURNS")
	if input == "" {
		t.Skip("set VASILIY_SHORT_TIMING_TURNS to run paced A/B")
	}
	n, err := strconv.Atoi(input)
	if err != nil || n < 1 || n > 10 {
		t.Fatalf("VASILIY_SHORT_TIMING_TURNS must be 1..10, got %q", input)
	}
	speech := []bool{true, true}
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled=%t", enabled), func(t *testing.T) {
			turns := make([]time.Duration, 0, n)
			for range n {
				t.Run("turn", func(t *testing.T) {
					f := newShortTestFixture(t, enabled, speech, []string{shortTestAllowed}, false)
					quiet := 100
					consumed := 102
					if enabled {
						quiet = 20
						consumed = 14
					}
					packets := shortTestAudio(t, speech, 2+quiet)
					send := make(chan time.Time, 1)
					sendErr := make(chan error, 1)
					go func() {
						err := f.conn.WriteJSON(map[string]string{"type": "listen", "state": "start", "mode": "auto"})
						next := time.Now()
						last := time.Time{}
						for i, p := range packets {
							if err != nil {
								break
							}
							time.Sleep(time.Until(next))
							next = next.Add(60 * time.Millisecond)
							if i == 1 {
								last = time.Now()
							}
							err = f.conn.WriteMessage(websocket.BinaryMessage, p)
						}
						send <- last
						sendErr <- err
					}()
					heard := f.read(t, shortTestAllowed)
					last, writeErr := <-send, <-sendErr
					if writeErr != nil || last.IsZero() || !heard.After(last) {
						t.Fatalf("invalid timing: %v", writeErr)
					}
					f.asr(t, consumed)
					turns = append(turns, heard.Sub(last))
				})
			}
			if len(turns) != n {
				t.Fatalf("incomplete timing: %d/%d", len(turns), n)
			}
			slices.Sort(turns)
			t.Logf("synthetic last_voiced_input_to_first_voiced_opus n=%d p50=%.3fs p95=%.3fs", n, turns[(n*50+99)/100-1].Seconds(), turns[(n*95+99)/100-1].Seconds())
		})
	}
}
