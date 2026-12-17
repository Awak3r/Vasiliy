package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	offlineFrame        = 60 * time.Millisecond
	offlineVoicedFrames = 5
	offlineASRDelay     = 200 * time.Millisecond
	offlineReplyDelay   = 150 * time.Millisecond
	offlineTTSDelay     = 80 * time.Millisecond
	offlineTranscript   = "Тестовая фраза."
	offlineReply        = "Тестовый ответ."
)

type offlineTransport func(*http.Request) (*http.Response, error)

func (fn offlineTransport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

// Latency tests run without a VPS, tokens or models. The test transport will not
// dial anything except its loopback fixture server, even if the code changes.
func offlineVoiceServer(t *testing.T, direct, blockFirstASR bool) (*websocket.Conn, <-chan struct{}, <-chan struct{}) {
	return offlineVoiceServerTracing(t, direct, blockFirstASR, false)
}

func offlineVoiceServerTracing(t *testing.T, direct, blockFirstASR, trace bool) (*websocket.Conn, <-chan struct{}, <-chan struct{}) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Fatal("offline voice loopback requires ffmpeg and libopus")
	}
	if _, err := os.Stat("/run/vasiliy-mic/arm"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("run the offline fixture only where microphone diagnostics are not armed")
	}
	t.Setenv("VOICE_WORKER", "1")
	t.Setenv("VOICE_STYLE", "")
	asrStarted, asrCanceled := make(chan struct{}), make(chan struct{})
	var vadFrames, asrCalls atomic.Int32
	synth := make([]int16, 22050*360/1000)
	copy(synth[22050*120/1000:], offlineTone(22050, len(synth)-22050*120/1000))
	speech, err := binary.Append(nil, binary.LittleEndian, synth)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /start", func(w http.ResponseWriter, r *http.Request) {
		vadFrames.Store(1)
		io.WriteString(w, "1")
	})
	mux.HandleFunc("POST /vad", func(w http.ResponseWriter, r *http.Request) {
		if vadFrames.Add(1) <= offlineVoicedFrames {
			io.WriteString(w, "1")
		} else {
			io.WriteString(w, "0")
		}
	})
	mux.HandleFunc("POST /asr", func(w http.ResponseWriter, r *http.Request) {
		if blockFirstASR && asrCalls.Add(1) == 1 {
			// Read the request to EOF so HTTP/1 can observe a closed connection
			// while the response is blocked.
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				t.Errorf("offline ASR input: %v", err)
				return
			}
			close(asrStarted)
			timer := time.NewTimer(3 * time.Second)
			defer timer.Stop()
			select {
			case <-r.Context().Done():
				close(asrCanceled)
			case <-timer.C:
			}
			return
		}
		if offlineDelay(r.Context(), offlineASRDelay) {
			json.NewEncoder(w).Encode(map[string]string{"text": offlineTranscript})
		}
	})
	mux.HandleFunc("POST /v1/turn", func(w http.ResponseWriter, r *http.Request) {
		if direct {
			pcm, err := io.ReadAll(io.LimitReader(r.Body, 128<<10))
			if err != nil || len(pcm) < offlineVoicedFrames*960*2 || r.Header.Get("Content-Type") != "application/octet-stream" {
				t.Error("expected raw PCM from direct path")
			}
		} else {
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["text"] != offlineTranscript {
				t.Errorf("expected the fixture transcription, got %q (%v)", body["text"], err)
			}
		}
		if offlineDelay(r.Context(), offlineReplyDelay) {
			fmt.Fprintln(w, `{"type":"emotion","emotion":"neutral"}`)
			fmt.Fprintf(w, "{\"type\":\"delta\",\"text\":%q}\n", offlineReply)
			fmt.Fprintln(w, `{"type":"done"}`)
		}
	})
	mux.HandleFunc("POST /speak", func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(io.LimitReader(r.Body, 1024))
		if err != nil || !bytes.Equal(b, []byte(offlineReply)) {
			t.Errorf("expected the useful reply, not fallback audio; got %q (%v)", b, err)
		}
		if offlineDelay(r.Context(), offlineTTSDelay) {
			w.Write(speech)
		}
	})
	fixture := httptest.NewServer(mux)
	t.Cleanup(fixture.Close)
	base, err := url.Parse(fixture.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != base.Host {
				return nil, fmt.Errorf("offline fixture refused dial to %q", addr)
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	previous := client
	client = &http.Client{Timeout: 4 * time.Second, CheckRedirect: previous.CheckRedirect, Transport: offlineTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "http" || req.URL.RawQuery != "" {
			return nil, fmt.Errorf("unexpected offline request to %s", req.URL)
		}
		host, path := req.URL.Host, req.URL.Path
		if !(host == base.Host && path == "/asr" ||
			host == "127.0.0.1:8790" && path == "/v1/turn" ||
			host == "127.0.0.1:8794" && (path == "/start" || path == "/vad" || path == "/speak")) {
			return nil, fmt.Errorf("unexpected offline route %s", req.URL)
		}
		copy := req.Clone(req.Context())
		copy.Host, copy.URL.Host = base.Host, base.Host
		return transport.RoundTrip(copy)
	})}
	t.Cleanup(func() { client = previous })

	b := bridge{deviceToken: "offline-token", deviceID: "offline-device", active: make(chan struct{}, 1), direct: direct, latencyTrace: trace}
	if !direct {
		b.asr = fixture.URL + "/asr"
	}
	bridgeHandler := b.routes()
	handlerDone := make(chan struct{})
	bridgeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(handlerDone)
		bridgeHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(bridgeServer.Close)
	dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	conn, resp, err := dialer.Dial("ws"+strings.TrimPrefix(bridgeServer.URL, "http")+"/voice/ws", http.Header{
		"Authorization": {"Bearer offline-token"}, "Device-Id": {"offline-device"}, "Protocol-Version": {"1"},
	})
	if err != nil {
		if resp != nil {
			resp.Body.Close()
		}
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conn.Close()
		// httptest.Close does not wait for upgraded WebSocket handlers.
		// Receive a close after the handler's last read of the fake client,
		// not just an observation of the semaphore length.
		select {
		case <-handlerDone:
		case <-time.After(5 * time.Second):
			t.Error("offline voice handler did not exit")
		}
	})
	if err := conn.WriteJSON(map[string]any{
		"type": "hello", "version": 1, "transport": "websocket",
		"audio_params": map[string]any{"format": "opus", "sample_rate": 16000, "channels": 1},
	}); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var hello message
	if err := conn.ReadJSON(&hello); err != nil || hello.Type != "hello" {
		t.Fatalf("offline hello: %#v (%v)", hello, err)
	}
	return conn, asrStarted, asrCanceled
}

func offlineDelay(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func offlineTone(sampleRate, n int) []int16 {
	x := make([]int16, n)
	for i := range x {
		x[i] = int16(3000 * math.Sin(2*math.Pi*440*float64(i)/float64(sampleRate)))
	}
	return x
}

func offlinePackets(t *testing.T, quietFrames int) [][]byte {
	t.Helper()
	pcm := append(offlineTone(16000, offlineVoicedFrames*960), make([]int16, quietFrames*960)...)
	var packets [][]byte
	if err := encodeAudio(pcm, func(packet []byte) error {
		packets = append(packets, bytes.Clone(packet))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return packets
}

type offlineInput struct {
	lastVoiced time.Time
	err        error
}

func offlineSend(c *websocket.Conn, packets [][]byte, mode string, control string, pace bool) offlineInput {
	if err := c.WriteJSON(map[string]string{"type": "listen", "state": "start", "mode": mode}); err != nil {
		return offlineInput{err: err}
	}
	var out offlineInput
	next := time.Now()
	for i, p := range packets {
		if pace {
			time.Sleep(time.Until(next))
			next = next.Add(offlineFrame)
		}
		if i == offlineVoicedFrames-1 {
			out.lastVoiced = time.Now()
		}
		if err := c.WriteMessage(websocket.BinaryMessage, p); err != nil {
			out.err = err
			return out
		}
	}
	if control != "" {
		out.err = c.WriteJSON(map[string]string{"type": "listen", "state": control})
	}
	return out
}

type offlineTimes struct {
	stt, sentence, firstPacket, voiced time.Time
}

func offlineRead(c *websocket.Conn, direct bool) (offlineTimes, error) {
	var out offlineTimes
	op, err := newDecoder(nil)
	if err != nil {
		return out, err
	}
	defer op.close()
	c.SetReadDeadline(time.Now().Add(6 * time.Second))
	for {
		kind, body, err := c.ReadMessage()
		at := time.Now()
		if err != nil {
			return out, err
		}
		if kind == websocket.BinaryMessage {
			if out.sentence.IsZero() {
				return out, fmt.Errorf("Opus before useful sentence_start")
			}
			if out.firstPacket.IsZero() {
				out.firstPacket = at
			}
			if out.voiced.IsZero() {
				if _, err := op.feed(body, false); err != nil {
					return out, err
				}
				for _, x := range op.samples {
					if x > 400 || x < -400 {
						out.voiced = at
						break
					}
				}
				op.samples = op.samples[:0]
			}
			continue
		}
		var e struct{ Type, State, Text string }
		if err := json.Unmarshal(body, &e); err != nil {
			return out, err
		}
		switch {
		case e.Type == "stt":
			if direct || e.Text != offlineTranscript {
				return out, fmt.Errorf("unexpected STT: %q", e.Text)
			}
			out.stt = at
		case e.Type == "tts" && e.State == "sentence_start":
			if e.Text != offlineReply || !out.sentence.IsZero() {
				return out, fmt.Errorf("unexpected sentence: %q", e.Text)
			}
			out.sentence = at
		case e.Type == "tts" && e.State == "stop":
			if out.voiced.IsZero() || !out.voiced.After(out.firstPacket) || (!direct && out.stt.IsZero()) {
				return out, fmt.Errorf("missing speech, expected leading silent Opus, or STT")
			}
			return out, nil
		}
	}
}

func offlineMeasure(t *testing.T, c *websocket.Conn, packets [][]byte, mode, stop string, direct bool) [4]time.Duration {
	t.Helper()
	sent := make(chan offlineInput, 1)
	go func() {
		result := offlineSend(c, packets, mode, stop, true)
		sent <- result
		if result.err != nil {
			c.Close()
		}
	}()
	reply, err := offlineRead(c, direct)
	in := <-sent
	if err != nil || in.err != nil || !reply.voiced.After(in.lastVoiced) || !reply.firstPacket.After(in.lastVoiced) || !reply.sentence.After(in.lastVoiced) || (!direct && !reply.stt.After(in.lastVoiced)) {
		t.Fatalf("offline turn: send=%v receive=%v input=%v reply=%+v", in.err, err, in.lastVoiced, reply)
	}
	times := [4]time.Duration{0, reply.sentence.Sub(in.lastVoiced), reply.firstPacket.Sub(in.lastVoiced), reply.voiced.Sub(in.lastVoiced)}
	if !direct {
		times[0] = reply.stt.Sub(in.lastVoiced)
	}
	return times
}

func TestOfflineVoiceLatency(t *testing.T) {
	input := os.Getenv("VASILIY_OFFLINE_TURNS")
	if input == "" {
		t.Skip("set VASILIY_OFFLINE_TURNS to enable paced offline latency run")
	}
	n, err := strconv.Atoi(input)
	if err != nil || n < 1 || n > 100 {
		t.Fatalf("VASILIY_OFFLINE_TURNS must be an integer from 1 to 100, got %q", input)
	}
	t.Logf("fixed fixture delays: ASR=%s, reply=%s, TTS=%s; input packets paced every %s", offlineASRDelay, offlineReplyDelay, offlineTTSDelay, offlineFrame)
	for _, sc := range []struct {
		name, mode, stop string
		quiet            int
		direct           bool
	}{
		{"manual-gigaam", "manual", "stop", 0, false},
		{"auto-gigaam", "auto", "", 12, false},
		{"auto-direct", "auto", "", 12, true},
	} {
		t.Run(sc.name, func(t *testing.T) {
			c, _, _ := offlineVoiceServer(t, sc.direct, false)
			packets := offlinePackets(t, sc.quiet)
			// First turn warms fixture and codec paths; report warm turns only.
			offlineMeasure(t, c, packets, sc.mode, sc.stop, sc.direct)
			var samples [4][]time.Duration
			for i := 0; i < n; i++ {
				for stage, d := range offlineMeasure(t, c, packets, sc.mode, sc.stop, sc.direct) {
					if d > 0 {
						samples[stage] = append(samples[stage], d)
					}
				}
			}
			for i, stage := range []string{"stt", "sentence_start", "first_opus", "first_voiced_opus"} {
				if len(samples[i]) == 0 {
					continue
				}
				slices.Sort(samples[i])
				p50 := samples[i][(len(samples[i])*50+99)/100-1]
				p95 := samples[i][(len(samples[i])*95+99)/100-1]
				t.Logf("last_voiced_input_to_%s_ms n=%d p50=%.2f p95=%.2f", stage, n, float64(p50)/float64(time.Millisecond), float64(p95)/float64(time.Millisecond))
			}
		})
	}
}

func TestOfflineVoiceAbortCapture(t *testing.T) {
	if os.Getenv("VASILIY_OFFLINE_TURNS") == "" {
		t.Skip("set VASILIY_OFFLINE_TURNS to enable offline voice loopback")
	}
	c, started, canceled := offlineVoiceServer(t, false, true)
	in := offlineSend(c, offlinePackets(t, 6), "auto", "", false)
	if in.err != nil {
		t.Fatal(in.err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("early ASR did not start")
	}
	if err := c.WriteJSON(map[string]string{"type": "abort"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("abort did not cancel early ASR")
	}
	// A second turn on the same WebSocket must yield only its own reply.
	offlineMeasure(t, c, offlinePackets(t, 0), "manual", "stop", false)
}
