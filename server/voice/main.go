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
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unsafe"
)

type message struct {
	Type, State, Mode, Transport string
	Version                      int
	TimerRemaining               *int `json:"timer_remaining"`
	Features                     struct {
		Timer    bool `json:"timer"`
		Intercom bool `json:"intercom"`
	} `json:"features"`
	Audio struct {
		Format   string
		Rate     int `json:"sample_rate"`
		Channels int
	} `json:"audio_params"`
}

type bridge struct {
	trial                                       draftGenerator
    wakeRelay                                   func(context.Context, []byte) []byte
	standby                                     atomic.Bool
	cache                                       speechCache
	timer                                       timerState
	intercom                                    intercomQueue
	volumeRequest                               string
	board                                       boardTelemetry
	wakeDiag                                    wakeDiagnostics
	model                                       unsafe.Pointer
	deviceToken, robotToken, endpoint, deviceID string
	active                                      chan struct{}
	asr                                         string
	direct                                      bool
	ota                                         *otaRelease
	otaTrigger                                  otaTrigger
}

func eq(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (b *bridge) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /internal/board", b.board.serve)
	m.HandleFunc("GET /internal/wake-diag", b.wakeDiag.serve)
	m.HandleFunc("GET /internal/ota-status", b.otaStatusServe)
	m.HandleFunc("/internal/intercom", b.intercom.serve)
	m.HandleFunc("GET /voice/healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok\n") })
	m.HandleFunc("POST /voice/bootstrap/{key}", func(w http.ResponseWriter, r *http.Request) {
		if !eq(r.PathValue("key"), b.deviceToken) || !strings.EqualFold(r.Header.Get("Device-Id"), b.deviceID) {
			http.NotFound(w, r)
			return
		}
		b.board.bootstrap(r.UserAgent())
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
	if r.URL.Query().Get("inbox") == "1" {
		w.Header().Set("Cache-Control", "no-store")
		if b.intercom.status(time.Now()).State == "queued" {
			w.WriteHeader(200)
		} else {
			w.WriteHeader(204)
		}
		return
	}
	standby := r.Header.Get("X-Voice-Standby") == "1"
	if standby {
		if !b.standby.CompareAndSwap(false, true) {
			http.Error(w, "busy", 429)
			return
		}
		defer b.standby.Store(false)
	} else {
		select {
		case b.active <- struct{}{}:
			defer func() { <-b.active }()
		default:
			http.Error(w, "busy", 429)
			return
		}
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
	if standby {
		wakeLink := r.Header.Get("X-Voice-Wake-Link") == "1"
        if wakeLink { c.SetReadLimit(maxStandbyWake) }
        cleanup, err := b.waitStandby(c, &hello, r.Header.Get("X-Voice-Wake-Diag") == "1", wakeLink, boardClient.MatchString(r.Header.Get("Client-Id")), len(r.Header.Values("X-Voice-Ota")) == 1 && r.Header.Get("X-Voice-Ota") == "2")
        c.SetReadLimit(8 << 10)
		if err != nil {
			return
		}
		cleanup()

		select {
		case b.active <- struct{}{}:
			defer func() { <-b.active }()
		default:
			return
		}
	} else if c.ReadJSON(&hello) != nil {
		return
	}
	if hello.Type != "hello" || hello.Version != 1 || hello.Transport != "websocket" || hello.Audio.Format != "opus" || hello.Audio.Rate != 16000 || hello.Audio.Channels != 1 {
		return
	}
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return
	}
	if hello.Features.Timer && hello.TimerRemaining != nil && *hello.TimerRemaining >= 0 && *hello.TimerRemaining <= maxTimerSeconds {
		if *hello.TimerRemaining > 0 {
			b.timer.end = time.Now().Add(time.Duration(*hello.TimerRemaining) * time.Second)
		} else {
			b.timer.end = time.Time{}
		}
	}
	s := &session{conn: c, id: hex.EncodeToString(id[:]), bridge: b, timerCapable: hello.Features.Timer, intercomCapable: hello.Features.Intercom}
	if err := s.send(map[string]any{"type": "hello", "version": 1, "transport": "websocket", "audio_params": map[string]any{"format": "opus", "sample_rate": 16000, "channels": 1, "frame_duration": 60}}); err != nil {
		return
	}
	if boardClient.MatchString(r.Header.Get("Client-Id")) {
		b.board.update("voice_open", "")
		s.traceBoard = true
		remaining := -1
		if hello.TimerRemaining != nil && *hello.TimerRemaining >= 0 && *hello.TimerRemaining <= maxTimerSeconds {
			remaining = *hello.TimerRemaining
		}
		log.Printf("voice board hello sent: intercom=%t timer=%t remaining_sec=%d", s.intercomCapable, s.timerCapable, remaining)
		defer func() { log.Printf("voice board ended: listen=%t packets=%d", s.listenSeen, s.packetCount) }()
		defer b.board.update("voice_closed", "")
	}
	if err := s.run(r.Context()); err != nil {
		log.Printf("voice session ended: %T", err)
	}
}

type session struct {
	trial                  *pendingDraft
	conn                   *websocket.Conn
	id                     string
	bridge                 *bridge
	timerCapable           bool
	intercomCapable        bool
	traceBoard, listenSeen bool
	packetCount            int
}

func (s *session) send(body map[string]any) error {
	body["session_id"] = s.id
	s.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	return s.conn.WriteJSON(body)
}

func (s *session) run(ctx context.Context) error {
	var d *decoder
	var draft earlyASR
	var volume volumeOnce
	var volumeTried bool
	defer draft.clear()
	defer s.discardTrial()
	defer func() {
		if d != nil {
			d.close()
		}
	}()
	auto := true
	adaptive := os.Getenv("VOICE_ADAPTIVE_END") == "1" && !s.bridge.direct
	for {
		s.conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		kind, data, err := s.conn.ReadMessage()
		if err != nil {
			return err
		}
		finish := false
		if kind == websocket.BinaryMessage && d != nil {
			s.packetCount++
			if s.traceBoard && s.packetCount == 1 {
				log.Print("voice board: first microphone packet")
			}
			finish, err = d.feed(data, auto)
			if err != nil {
				return err
			}
			draft.observe(ctx, s.bridge.asr, d, auto)
			if !finish && adaptive {
				s.previewTrial(ctx, &draft, d, auto)
			}
			if !finish && adaptive {
				finish = draft.fastEnd(d, auto)
			}
		} else if kind == websocket.TextMessage {
			var m message
			if json.Unmarshal(data, &m) != nil {
				return errors.New("invalid control")
			}
			switch {
			case m.Type == "intercom" && m.State == "receive" && s.intercomCapable && d == nil:
				return s.pendingIntercom(ctx)
			case m.Type == "mcp" && volume.step != 0:
				if volume.accept(data, time.Now()) {
					if err := s.send(volume.call()); err != nil {
						volume.step = 0
					}
				}
			case m.Type == "listen" && m.State == "start":
				s.discardTrial()
				if s.traceBoard && !s.listenSeen {
					log.Print("voice board: listen start")
				}
				s.listenSeen = true
				if !volumeTried && !s.intercomCapable {
					volumeTried = true
					volume = startVolumeOnce(s.bridge.volumeRequest, time.Now())
					if volume.step != 0 {
						if err := s.send(volume.call()); err != nil {
							volume.step = 0
						}
					}
				}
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
			case m.Type == "listen" && m.State == "stop":
				finish = d != nil
			case m.Type == "abort":
				s.discardTrial()
				draft.clear()
				if d != nil {
					d.close()
					d = nil
				}
			}
		}
		if finish {
			diagnosticSample(d.samples)
			log.Printf("capture ms=%d voiced_ms=%d quiet_ms=%d silero=%t", d.frames/16, d.voiced/16, d.quiet/16, d.silero)
			var text string
			var audio []int16
			if s.bridge.direct {
				if d.voiced > 0 {
					audio = d.samples
				}
			} else if s.bridge.asr == "" {
				text = d.text()
			} else {
				started := time.Now()
				preview := draft.done != nil
				text, err = draft.finish(ctx, s.bridge.asr, d)
				log.Printf("voice GigaAM remaining: %v preview=%t ok=%t", time.Since(started), preview, err == nil)
			}
			d.close()
			d = nil
			if err != nil {
				return err
			}
			if err := s.respond(ctx, text, audio); err != nil {
				return err
			}
			if text == "" && len(audio) == 0 {
				return nil
			}
		}
	}
}

var client = &http.Client{Timeout: 46 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

const recognitionBudget = 8 * time.Second

// Keep 300 ms before the first Silero-positive frame. Never compact a live
// preview buffer: a decoder goroutine may still be reading it after cancellation.
func (d *decoder) asrSamples() []int16 {
	const preroll = 300 * 16
	if d.silero && d.voiced >= 2880 && d.leadingQuiet > preroll && d.leadingQuiet < len(d.samples) && os.Getenv("VOICE_TRIM_LEAD") == "1" {
		return d.samples[d.leadingQuiet-preroll:]
	}
	return d.samples
}

// Overlap local recognition with the silence window.
// No transcript leaves the ASR stage until the endpoint detector commits.
type earlyASR struct {
	cancel   context.CancelFunc
	done     chan string
	ready    *string
	deadline time.Time
}

func (a *earlyASR) clear() {
	if a.cancel != nil {
		a.cancel()
	}
	*a = earlyASR{}
}
func (a *earlyASR) observe(ctx context.Context, endpoint string, d *decoder, auto bool) {
	if d.quiet == 0 && a.done != nil {
		d.resumed = true
	}
	if endpoint == "" || !auto || !d.silero || d.quiet == 0 {
		a.clear()
		return
	}
	if a.done != nil || d.voiced < 2880 || d.quiet < 60*16 || d.quiet >= 11000 {
		return
	}
	// Longer utterances need a larger ASR budget. This starts only a local
	// preview; fastEnd still waits for silence and checks the transcript.
	delay := 360
	if !d.resumed && os.Getenv("VOICE_EARLY_PREVIEW") == "1" {
		delay = 180
		if os.Getenv("VOICE_COMPLETE_END") == "1" {
			delay = 120
			if d.voiced >= 1800*16 {
				delay = 60
			}
		}
	}
	// After a substantial continuation, overlap one more local decode with
	// silence. Keep the 720 ms endpoint; never speculate on a cloud turn.
	retry := d.resumed && !d.fastRetryUsed && d.previewVoiced > 0 &&
		d.voiced-d.previewVoiced >= 1200*16 && os.Getenv("VOICE_RESUME_PREVIEW") == "1" && os.Getenv("VOICE_EARLY_PREVIEW") == "1"
	if retry {
		delay = 180
	}
	if d.quiet < delay*16 {
		return
	}
	// The single-threaded worker keeps decoding after a client timeout.
	// Give a valid preview the full budget rather than queuing the same audio twice.
	d.previewVoiced = d.voiced
	if retry {
		d.fastRetryUsed = true
	}
	a.deadline = time.Now().Add(recognitionBudget)
	job, cancel := context.WithDeadline(ctx, a.deadline)
	out := make(chan string, 1)
	a.cancel, a.done = cancel, out
	pcm := d.asrSamples()
	go func() {
		defer cancel()
		text, err := transcribeGigaAM(job, endpoint, pcm)
		if err != nil {
			text = ""
		}
		out <- text
	}()
}
func (a *earlyASR) finish(ctx context.Context, endpoint string, d *decoder) (string, error) {
	defer a.clear()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if a.ready != nil {
		if *a.ready != "" {
			return *a.ready, nil
		}
	} else if a.done != nil {
		select {
		case text := <-a.done:
			if text != "" {
				return text, nil
			}
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if !a.deadline.IsZero() {
		// A fast error or empty transcript can still use the remaining budget.
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, a.deadline)
		defer cancel()
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	return transcribeGigaAM(ctx, endpoint, d.asrSamples())
}

func transcribeGigaAM(ctx context.Context, endpoint string, pcm []int16) (string, error) {
	if len(pcm) == 0 {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, recognitionBudget)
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
	var result struct{ Text string }
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&result); err != nil {
		return "", err
	}
	return strings.TrimSpace(result.Text), nil
}

func (b *bridge) streamInput(ctx context.Context, endpoint, text string, audio []int16, emit func(string, string) error) error {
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
	return renderWithCache(ctx, speechKey{text: text, mood: mood, style: style}, nil)
}

// Start FFmpeg while the worker synthesizes. Always close stdin and reap the child.
func convertSpeech(cmd *exec.Cmd, synth func() ([]byte, bool, error)) ([]byte, bool, error) {
	var output bytes.Buffer
	cmd.Stdout = &output
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, false, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		return nil, false, err
	}
	pcm, warm, err := synth()
	if err == nil {
		_, err = in.Write(pcm)
	}
	in.Close()
	waitErr := cmd.Wait()
	if err != nil {
		return nil, false, err
	}
	if waitErr != nil {
		return nil, false, waitErr
	}
	return output.Bytes(), warm, nil
}

func renderWithCache(ctx context.Context, key speechKey, cache *speechCache) ([]int16, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	start := time.Now()
	if cache != nil {
		if pcm := cache.get(key, start); pcm != nil {
			return pcm, nil
		}
	}
	ff := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-f", "s16le", "-ar", strconv.Itoa(speechRate(key.mood, key.style)), "-ac", "1", "-i", "pipe:0", "-t", "25", "-ar", "16000", "-af", "volume=4dB,alimiter=limit=0.85:level=0:latency=1", "-f", "s16le", "pipe:1")
	raw, warm, err := convertSpeech(ff, func() ([]byte, bool, error) {
		pcm, warm, err := synthPCM(ctx, key.text)
		if err == nil {
			log.Printf("voice synthesis %v", time.Since(start))
		}
		return pcm, warm, err
	})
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cache != nil && warm {
		cache.put(key, pcm, time.Now())
	}
	return pcm, nil
}

func (s *session) respond(ctx context.Context, text string, audio []int16) error {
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
	// Keep enough audio queued for synthesis of the following sentence.
	chunks := make(chan spokenChunk, 3)
	reply, err := s.handleTimer(text, time.Now())
	if err != nil {
		return err
	}
	if s.trial != nil {
		defer s.discardTrial()
		if reply == "" && len(audio) == 0 {
			if ch := s.commitTrial(text); ch != nil {
				return s.play(ctx, started, ch)
			}
		}
		s.discardTrial()
	}
	go s.synthesize(ctx, text, audio, chunks, reply)
	return s.play(ctx, started, chunks)
}

func (s *session) play(ctx context.Context, started time.Time, chunks <-chan spokenChunk) error {
	const frame = 60 * time.Millisecond
	var next time.Time
	var frames int
	var currentMood string
	for chunk := range chunks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if frames == 0 {
			if err := s.send(map[string]any{"type": "tts", "state": "start"}); err != nil {
				return err
			}
		}
		// Send the expression with playback, not when the next sentence is generated.
		if currentMood != chunk.mood {
			if err := s.send(map[string]any{"type": "llm", "emotion": chunk.mood}); err != nil {
				return err
			}
			currentMood = chunk.mood
		}
		if chunk.text != "" {
			if err := s.send(map[string]any{"type": "tts", "state": "sentence_start", "text": chunk.text}); err != nil {
				return err
			}
		}
		for _, pkt := range chunk.packets {
			if delay := time.Until(next); delay > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(delay):
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			s.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if err := s.conn.WriteMessage(websocket.BinaryMessage, pkt); err != nil {
				return err
			}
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
}

// Keep a single Opus encoder per sentence. The first four frames prime the
// playback buffer; subsequent batches carry no new sentence event.
func encodePhrase(ctx context.Context, pcm []int16, text, mood string, send func(spokenChunk) error) error {
	chunk := spokenChunk{text: text, mood: mood}
	limit := 4
	err := encodeAudio(pcm, func(pkt []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk.packets = append(chunk.packets, bytes.Clone(pkt))
		if len(chunk.packets) < limit {
			return nil
		}
		if err := send(chunk); err != nil {
			return err
		}
		chunk = spokenChunk{mood: mood}
		limit = 8
		return nil
	})
	if err != nil {
		return err
	}
	if len(chunk.packets) > 0 {
		return send(chunk)
	}
	return nil
}

func (s *session) synthesize(ctx context.Context, text string, audio []int16, chunks chan<- spokenChunk, localReply string) {
	defer close(chunks)
	produced := false
	emit := func(reply, mood string) error {
		send := func(chunk spokenChunk) error {
			select {
			case chunks <- chunk:
				produced = true
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		full := func() error {
			pcm, err := s.bridge.speech(ctx, reply, mood)
			if err != nil {
				return err
			}
			return encodePhrase(ctx, pcm, reply, mood, send)
		}
		if os.Getenv("VOICE_STREAM") == "1" && os.Getenv("VOICE_WORKER") == "1" && speechRate(mood, os.Getenv("VOICE_STYLE")) == 22050 && len([]rune(reply)) <= 140 {
			return withStreamFallback(func(push func(spokenChunk) error) error { return livePhrase(ctx, reply, mood, push) }, send, full)
		}
		return full()
	}
	if localReply != "" {
		if err := emit(localReply, "neutral"); err != nil {
			log.Print("voice: timer acknowledgement synthesis failed")
		}
		return
	}
	if text == "" && len(audio) == 0 {
		if err := emit("Не расслышал. Повтори, пожалуйста.", "confused"); err != nil {
			log.Print("voice: could not synthesize recognition fallback")
		}
		return
	}
	if err := s.bridge.streamInput(ctx, "http://127.0.0.1:8790/v1/turn", text, audio, emit); err != nil && ctx.Err() == nil {
		log.Print("voice: response stream failed")
		if !produced {
			if err := emit("Не удалось получить ответ. Попробуй ещё раз.", "neutral"); err != nil {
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
	b.board.load(os.Getenv("VOICE_BOARD_STATE"), os.Getenv("VASILIY_BOARD_READ_KEY"))
	b.intercom.key = os.Getenv("VASILIY_INTERCOM_KEY")
	b.volumeRequest = os.Getenv("VASILIY_VOLUME_REQUEST")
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
		b.asr = "http://127.0.0.1:8793/transcribe"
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
