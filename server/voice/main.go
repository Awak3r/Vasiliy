package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"github.com/gorilla/websocket"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode"
	"unsafe"
)

type message struct {
	Type, State, Mode, Transport string
	Version                      int
	Audio                        struct {
		Format   string
		Rate     int `json:"sample_rate"`
		Channels int
	} `json:"audio_params"`
}

type bridge struct {
	model                                       unsafe.Pointer
	deviceToken, robotToken, endpoint, deviceID string
	active                                      chan struct{}
	asr                                         string
	direct                                      bool
	shortEndpoint                               bool
	latencyTrace                                bool
	ota                                         *otaRelease
}

func eq(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (b *bridge) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /voice/healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok\n") })
	m.HandleFunc("POST /voice/bootstrap/{key}", func(w http.ResponseWriter, r *http.Request) {
		if !eq(r.PathValue("key"), b.deviceToken) || !strings.EqualFold(r.Header.Get("Device-Id"), b.deviceID) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		reply := map[string]any{"websocket": map[string]any{"url": b.endpoint, "token": b.deviceToken, "version": 1}, "server_time": map[string]any{"timestamp": time.Now().UnixMilli()}}
		if b.ota != nil {
			b.ota.offer(w, r, reply)
		}
		json.NewEncoder(w).Encode(reply)
	})
	if b.ota != nil {
		m.HandleFunc("GET /voice/firmware/{key}", b.ota.download)
	}
	m.HandleFunc("GET /voice/ws", b.socket)
	return m
}

func (b *bridge) socket(w http.ResponseWriter, r *http.Request) {
	if !eq(r.Header.Get("Authorization"), "Bearer "+b.deviceToken) || !strings.EqualFold(r.Header.Get("Device-Id"), b.deviceID) || r.Header.Get("Protocol-Version") != "1" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	select {
	case b.active <- struct{}{}:
		defer func() { <-b.active }()
	default:
		http.Error(w, "busy", 429)
		return
	}
	u := websocket.Upgrader{HandshakeTimeout: 5 * time.Second, CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" }}
	c, err := u.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer c.Close()
	c.SetReadLimit(8 << 10)
	c.SetReadDeadline(time.Now().Add(8 * time.Second))
	var hello message
	if c.ReadJSON(&hello) != nil || hello.Type != "hello" || hello.Version != 1 || hello.Transport != "websocket" || hello.Audio.Format != "opus" || hello.Audio.Rate != 16000 || hello.Audio.Channels != 1 {
		return
	}
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return
	}
	s := &session{conn: c, id: hex.EncodeToString(id[:]), bridge: b}
	if err := s.send(map[string]any{"type": "hello", "version": 1, "transport": "websocket", "audio_params": map[string]any{"format": "opus", "sample_rate": 16000, "channels": 1, "frame_duration": 60}}); err != nil {
		return
	}
	if err := s.run(r.Context()); err != nil {
		log.Printf("voice session ended: %T", err)
	}
}

type session struct {
	conn   *websocket.Conn
	id     string
	bridge *bridge
}

func (s *session) send(body map[string]any) error {
	body["session_id"] = s.id
	s.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	return s.conn.WriteJSON(body)
}

func (s *session) run(ctx context.Context) (runErr error) {
	var d *decoder
	var trace *voiceTurnTrace
	defer func() { trace.emit(voiceFailure(ctx, runErr)) }()
	var draft earlyASR
	defer draft.clear()
	defer func() {
		if d != nil {
			d.close()
		}
	}()
	auto := true
	for {
		s.conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		kind, data, err := s.conn.ReadMessage()
		if err != nil {
			if ctx.Err() == nil {
				trace.emit(voiceDisconnected)
			}
			return err
		}
		finish := false
		var shortText string
		if kind == websocket.BinaryMessage && d != nil {
			voiced := d.voiced
			finish, err = d.feed(data, auto)
			if err != nil {
				return err
			}
			if d.voiced > voiced {
				trace.mark(voiceLastSpeech)
			}
			draft.observe(ctx, s.bridge.asr, d, auto)
			if !finish {
				shortText = d.short.observe(ctx, d)
				finish = shortText != ""
			}
		} else if kind == websocket.TextMessage {
			if d != nil {
				d.short.retire()
			}
			var m message
			if json.Unmarshal(data, &m) != nil {
				return errors.New("invalid control")
			}
			switch {
			case m.Type == "listen" && m.State == "start":
				trace.emit(voiceReplaced)
				trace = newVoiceTurnTrace(s.bridge.latencyTrace)
				draft.clear()
				if d != nil {
					d.close()
				}
				d, err = newDecoder(s.bridge.model)
				if err != nil {
					return err
				}
				auto = m.Mode != "manual"
				d.silero = os.Getenv("VOICE_WORKER") == "1" && d.rec == nil
				d.short.enabled = s.bridge.shortEndpoint && auto && !s.bridge.direct && d.silero && s.bridge.asr == gigaAMEndpoint
			case m.Type == "listen" && m.State == "stop":
				finish = d != nil
			case m.Type == "abort":
				trace.emit(voiceAborted)
				trace = nil
				draft.clear()
				if d != nil {
					d.close()
					d = nil
				}
			}
		}
		if finish {
			trace.mark(voiceCaptureEnd)
			d.short.retire()
			diagnosticSample(d.samples)
			log.Printf("capture ms=%d voiced_ms=%d quiet_ms=%d silero=%t", d.frames/16, d.voiced/16, d.quiet/16, d.silero)
			var text string
			var audio []int16
			if shortText != "" {
				trace.setASR(voiceASRShort)
				text = shortText
			} else if s.bridge.direct {
				trace.setASR(voiceASRDirect)
				if d.voiced > 0 {
					audio = d.samples
				}
			} else if s.bridge.asr == "" {
				trace.setASR(voiceASRVosk)
				text = d.text()
			} else {
				started := time.Now()
				preview := draft.done != nil
				text, err = draft.finishTraced(ctx, s.bridge.asr, d, trace)
				log.Printf("voice GigaAM remaining: %v preview=%t ok=%t", time.Since(started), preview, err == nil)
			}
			if !s.bridge.direct {
				trace.mark(voiceASRReady)
			}
			d.close()
			d = nil
			if err != nil {
				return err
			}
			if err := s.respondTraced(ctx, text, audio, trace); err != nil {
				return err
			}
			trace.emit(voiceComplete)
			trace = nil
			if text == "" && len(audio) == 0 {
				return nil
			}
		}
	}
}

var client = &http.Client{Timeout: 46 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Overlap local recognition with the second half of the silence window.
// No transcript leaves the ASR stage until the original endpoint detector commits.
type earlyASR struct {
	cancel context.CancelFunc
	done   chan string
}

func (a *earlyASR) clear() {
	if a.cancel != nil {
		a.cancel()
	}
	*a = earlyASR{}
}
func (a *earlyASR) observe(ctx context.Context, endpoint string, d *decoder, auto bool) {
	if endpoint == "" || !auto || !d.silero || d.quiet == 0 {
		a.clear()
		return
	}
	if a.done != nil || d.voiced < 2880 || d.quiet < 5760 || d.quiet >= 11000 {
		return
	}
	a.start(ctx, endpoint, d.samples, 2*time.Second, false)
}

func (a *earlyASR) start(ctx context.Context, endpoint string, pcm []int16, budget time.Duration, strictShort bool) {
	job, cancel := context.WithTimeout(ctx, budget)
	out := make(chan string, 1)
	a.cancel, a.done = cancel, out
	go func() {
		defer cancel()
		text, err := transcribeGigaAMMode(job, endpoint, pcm, strictShort)
		if err != nil || strictShort && job.Err() != nil {
			text = ""
		}
		out <- text
	}()
}
func (a *earlyASR) finish(ctx context.Context, endpoint string, d *decoder) (string, error) {
	return a.finishTraced(ctx, endpoint, d, nil)
}

func (a *earlyASR) finishTraced(ctx context.Context, endpoint string, d *decoder, trace *voiceTurnTrace) (string, error) {
	defer a.clear()
	if a.done != nil {
		select {
		case text := <-a.done:
			if text != "" {
				trace.setASR(voiceASRPreview)
				return text, nil
			}
			trace.setASR(voiceASRPreviewFallback)
		case <-ctx.Done():
			trace.setASR(voiceASRPreviewWait)
			return "", ctx.Err()
		}
	} else {
		trace.setASR(voiceASRFinal)
	}
	if len(d.samples) != 0 {
		trace.mark(voiceASRRequest)
		defer trace.mark(voiceASRResponse)
	}
	return transcribeGigaAM(ctx, endpoint, d.samples)
}

func transcribeGigaAM(ctx context.Context, endpoint string, pcm []int16) (string, error) {
	return transcribeGigaAMMode(ctx, endpoint, pcm, false)
}

func transcribeGigaAMMode(ctx context.Context, endpoint string, pcm []int16, strictShort bool) (string, error) {
	if len(pcm) == 0 {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	body, err := binary.Append(nil, binary.LittleEndian, pcm)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", errors.New("GigaAM rejected audio")
	}
	if strictShort {
		// Require one unambiguous allowlisted response from the local worker.
		// Reject extra JSON documents, duplicate fields and other text.
		b, err := io.ReadAll(io.LimitReader(res.Body, 257))
		var compact bytes.Buffer
		if err != nil || len(b) > 256 || json.Compact(&compact, b) != nil || compact.String() != `{"text":"стоп"}` {
			return "", errors.New("invalid short preview")
		}
		return "стоп", nil
	}
	var result struct{ Text string }
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&result); err != nil {
		return "", err
	}
	return strings.TrimSpace(result.Text), nil
}

func (b *bridge) streamInput(ctx context.Context, endpoint, text string, audio []int16, emit func(string, string) error) error {
	return b.streamInputTraced(ctx, endpoint, text, audio, emit, nil)
}

func (b *bridge) streamInputTraced(ctx context.Context, endpoint, text string, audio []int16, emit func(string, string) error, trace *voiceTurnTrace) (streamErr error) {
	var data []byte
	kind := "application/json"
	if len(audio) > 0 {
		kind = "application/octet-stream"
		var err error
		data, err = binary.Append(nil, binary.LittleEndian, audio)
		if err != nil {
			return err
		}
	} else {
		data, _ = json.Marshal(map[string]string{"text": text})
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+b.robotToken)
	req.Header.Set("Content-Type", kind)
	req.Header.Set("X-Robot-Face", "1")
	trace.setBackend(voiceBackendPending)
	trace.mark(voiceBackendRequest)
	defer func() {
		if streamErr != nil {
			trace.setBackend(voiceBackendError)
		} else {
			trace.setBackend(voiceBackendOK)
		}
	}()
	r, err := client.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return errors.New("text backend rejected turn")
	}
	var pending []rune
	mood := "neutral"
	flush := func() error {
		part := strings.TrimSpace(string(pending))
		pending = nil
		if part == "" {
			return nil
		}
		return emit(part, mood)
	}
	remaining := 600
	s := bufio.NewScanner(io.LimitReader(r.Body, 128<<10))
	for s.Scan() {
		var e struct{ Type, Text, Emotion string }
		if json.Unmarshal(s.Bytes(), &e) != nil {
			return errors.New("invalid text backend event")
		}
		switch e.Type {
		case "emotion":
			if err := flush(); err != nil {
				return err
			}
			switch e.Emotion {
			case "neutral", "happy", "surprised", "thinking", "sleepy", "sad", "angry", "skeptical", "proud", "wink", "worried", "embarrassed", "excited", "serious", "curious", "confused", "laughing", "relaxed":
				mood = e.Emotion
			default:
				mood = "neutral"
			}
		case "delta":
			delta := []rune(e.Text)
			delta = delta[:min(remaining, len(delta))]
			remaining -= len(delta)
			pending = append(pending, delta...)
			for i := 1; i < len(pending); i++ {
				if !unicode.IsSpace(pending[i]) || !strings.ContainsRune(".!?…", pending[i-1]) {
					continue
				}
				if part := strings.TrimSpace(string(pending[:i])); part != "" {
					if err := emit(part, mood); err != nil {
						return err
					}
				}
				pending = pending[i:]
				i = 0
			}
		case "done":
			if remaining == 600 {
				return errors.New("empty text backend reply")
			}
			return flush()
		case "error":
			return errors.New("text backend failed")
		}
	}
	return errors.New("text backend stream incomplete")
}

func coldPiper(ctx context.Context, text string) ([]byte, error) {
	const dir = "/opt/vasiliy/tts/"
	tts := exec.CommandContext(ctx, dir+"venv/bin/piper", "-m", dir+"ru_RU-dmitri-medium.onnx", "--output-raw")
	tts.Stdin = strings.NewReader(strings.Join(strings.Fields(text), " ") + "\n")
	return tts.Output()
}

// Reinterpret Piper's sample clock before resampling. Pitch and tempo move together.
func speechRate(mood, style string) int {
	if style == "warm" {
		return 21200
	}
	if style == "expressive" {
		switch mood {
		case "laughing", "excited", "surprised":
			return 23600
		case "curious", "wink", "happy":
			return 23150
		case "worried", "serious", "proud", "thinking", "relaxed":
			return 21200
		case "sleepy", "sad":
			return 20400
		}
	}
	return 22050
}
func renderSpeech(ctx context.Context, text, mood, style string) ([]int16, error) {
	synth := func(ctx context.Context) ([]byte, error) {
		start := time.Now()
		speechPCM, err := synthPCM(ctx, text)
		if err == nil {
			log.Printf("voice synthesis %v", time.Since(start))
		}
		return speechPCM, err
	}
	var raw []byte
	var err error
	if os.Getenv("VOICE_FFMPEG_PRESTART") == "1" {
		raw, err = renderSpeechPrestart(ctx, speechFilterCommand(ctx, mood, style), synth)
	} else {
		speechPCM, synthErr := synth(ctx)
		if synthErr != nil {
			return nil, synthErr
		}
		ff := speechFilterCommand(ctx, mood, style)
		ff.Stdin = bytes.NewReader(speechPCM)
		raw, err = ff.Output()
	}
	if err != nil {
		return nil, err
	}
	if len(raw) < 2 || len(raw)%2 != 0 {
		return nil, errors.New("invalid speech output")
	}
	pcm := make([]int16, len(raw)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(raw[i*2:]))
	}
	return pcm, nil
}

func (s *session) respond(ctx context.Context, text string, audio []int16) error {
	return s.respondTraced(ctx, text, audio, nil)
}

func (s *session) respondTraced(ctx context.Context, text string, audio []int16, trace *voiceTurnTrace) error {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	if text != "" {
		if err := s.send(map[string]any{"type": "stt", "text": text}); err != nil {
			return err
		}
	}
	if text != "" || len(audio) > 0 {
		if err := s.send(map[string]any{"type": "llm", "emotion": "thinking"}); err != nil {
			return err
		}
	}
	chunks := make(chan spokenChunk, 1)
	go s.synthesize(ctx, text, audio, chunks, trace)
	const frame = 60 * time.Millisecond
	var next time.Time
	var frames int
	var currentMood string
	for chunk := range chunks {
		if frames == 0 {
			if err := s.send(map[string]any{"type": "tts", "state": "start"}); err != nil {
				return err
			}
			next = time.Now().Add(frame)
		}
		// Send the expression with playback, not when the next sentence is generated.
		if currentMood != chunk.mood {
			if err := s.send(map[string]any{"type": "llm", "emotion": chunk.mood}); err != nil {
				return err
			}
			currentMood = chunk.mood
		}
		if err := s.send(map[string]any{"type": "tts", "state": "sentence_start", "text": chunk.text}); err != nil {
			return err
		}
		for _, pkt := range chunk.packets {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Until(next)):
			}
			s.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if err := s.conn.WriteMessage(websocket.BinaryMessage, pkt); err != nil {
				return err
			}
			trace.write(chunk.useful)
			if frames == 0 {
				log.Printf("voice first audio sent after capture: %v", time.Since(started))
			}
			frames++
			if frames >= 4 {
				next = time.Now().Add(frame)
			}
		}
	}
	if frames == 0 {
		return errors.New("no voice response synthesized")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(240 * time.Millisecond):
	}
	return s.send(map[string]any{"type": "tts", "state": "stop"})
}

type spokenChunk struct {
	text    string
	mood    string
	packets [][]byte
	useful  bool
}

func (s *session) synthesize(ctx context.Context, text string, audio []int16, chunks chan<- spokenChunk, trace *voiceTurnTrace) {
	defer close(chunks)
	produced := false
	emit := func(reply, mood string, useful bool) error {
		if useful {
			trace.mark(voiceFirstSentence)
		}
		pcm, err := renderSpeech(ctx, reply, mood, os.Getenv("VOICE_STYLE"))
		if err != nil {
			return err
		}
		if useful {
			trace.mark(voiceFirstTTSReady)
		}
		chunk := spokenChunk{text: reply, mood: mood, useful: useful}
		if err := encodeAudio(pcm, func(pkt []byte) error {
			chunk.packets = append(chunk.packets, bytes.Clone(pkt))
			return nil
		}); err != nil {
			return err
		}
		select {
		case chunks <- chunk:
			produced = true
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if text == "" && len(audio) == 0 {
		if err := emit("Не расслышал. Повтори, пожалуйста.", "confused", false); err != nil {
			log.Print("voice: could not synthesize recognition fallback")
		}
		return
	}
	emitBackend := func(reply, mood string) error {
		return emit(reply, mood, trace != nil && usefulBackendSpeech(reply, mood))
	}
	if err := s.bridge.streamInputTraced(ctx, "http://127.0.0.1:8790/v1/turn", text, audio, emitBackend, trace); err != nil && ctx.Err() == nil {
		log.Print("voice: response stream failed")
		if !produced {
			if err := emit("Не удалось получить ответ. Попробуй ещё раз.", "neutral", false); err != nil {
				log.Print("voice: could not synthesize response fallback")
			}
		}
	}
}

func main() {
	endpoint := flag.String("endpoint", "wss://awak3r.ru/voice/ws", "device WSS URL")
	id := flag.String("device", "", "authorized board ID")
	library := flag.String("lib", "/opt/vasiliy/voice/libvosk.so", "Vosk shared library")
	model := flag.String("model", "/opt/vasiliy/voice/vosk-model-small-ru-0.22", "Russian Vosk model")
	flag.Parse()
	b := &bridge{deviceToken: os.Getenv("DEVICE_TOKEN"), robotToken: os.Getenv("ROBOT_TOKEN"), endpoint: *endpoint, deviceID: *id, active: make(chan struct{}, 1)}
	b.latencyTrace = os.Getenv("VOICE_LATENCY_TRACE") == "1"
	if len(b.deviceToken) < 32 || len(b.robotToken) < 32 || *id == "" || !strings.HasPrefix(*endpoint, "wss://") {
		log.Fatal("invalid bridge settings")
	}
	if path := os.Getenv("VOICE_OTA_IMAGE"); path != "" {
		var err error
		b.ota, err = loadOTA(path, os.Getenv("VOICE_OTA_SHA256"), *endpoint)
		if err != nil {
			log.Printf("OTA disabled: %v", err)
		} else {
			log.Printf("OTA: ready %s -> %s until %s", b.ota.from, b.ota.to, b.ota.deadline.UTC().Format(time.RFC3339))
		}
	}
	if os.Getenv("VOICE_ASR") == "astra" {
		b.direct = true
		log.Print("voice: direct Astra audio")
	} else if os.Getenv("VOICE_ASR") == "gigaam" {
		b.asr = gigaAMEndpoint
		b.shortEndpoint = os.Getenv("VOICE_SHORT_ENDPOINT") == "1"
	} else {
		var err error
		b.model, err = loadVosk(*library, *model)
		if err != nil {
			log.Fatal(err)
		}
	}
	s := &http.Server{Addr: "127.0.0.1:8792", Handler: b.routes(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}
	log.Fatal(s.ListenAndServe())
}
