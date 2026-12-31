package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

const panelPCMMax = 15 * 16000 * 2

type panelResult struct {
	Input            string `json:"input"`
	Text             string `json:"text"`
	Emotion          string `json:"emotion,omitempty"`
	ASRMS            *int64 `json:"asr_ms"`
	TextMS           *int64 `json:"text_ms"`
	WAVMS            *int64 `json:"wav_ms"`
	WAV              []byte `json:"wav,omitempty"`
	AudioUnavailable bool   `json:"audio_unavailable,omitempty"`
}

type panelWorker func(context.Context, string, []byte, int) ([]byte, error)

var errIntercomConflict = errors.New("intercom is busy")
var errIntercomInput = errors.New("invalid intercom text")

var panelClient = &http.Client{Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func localPanelWorker(ctx context.Context, name string, body []byte, max int) ([]byte, error) {
	paths := map[string]string{"bridge": "8792/voice/healthz", "board": "8792/internal/board", "intercom-status": "8792/internal/intercom", "intercom-send": "8792/internal/intercom", "intercom-cancel": "8792/internal/intercom", "asr-health": "8793/healthz", "tts-health": "8794/healthz", "asr": "8793/transcribe", "tts": "8794/speak"}
	path := paths[name]
	if path == "" {
		return nil, errors.New("unknown worker")
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	if name == "intercom-cancel" {
		method = http.MethodDelete
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1:"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if name == "board" {
		key := os.Getenv("VASILIY_BOARD_READ_KEY")
		if key == "" {
			return nil, errors.New("board telemetry not configured")
		}
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if strings.HasPrefix(name, "intercom-") {
		key := os.Getenv("VASILIY_INTERCOM_KEY")
		if key == "" {
			return nil, errors.New("intercom not configured")
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := panelClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if strings.HasPrefix(name, "intercom-") {
		if resp.StatusCode == 409 {
			return nil, errIntercomConflict
		}
		if resp.StatusCode == 400 {
			return nil, errIntercomInput
		}
	}
	if resp.StatusCode != 200 && !(name == "intercom-send" && resp.StatusCode == 202) {
		return nil, errors.New("worker unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(max)+1))
	if err != nil || len(data) > max {
		return nil, errors.New("invalid worker response")
	}
	return data, nil
}

func panelLocal(r *http.Request, addr string) bool {
	if r.Host != addr {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+addr {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" {
		return false
	}
	return r.Method == http.MethodGet || r.Header.Get("Origin") == "http://"+addr
}

func panelWAV(pcm []byte) []byte {
	b := make([]byte, 44, 44+len(pcm))
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	copy(b[36:], "data")
	u := binary.LittleEndian
	u.PutUint32(b[4:], uint32(36+len(pcm)))
	u.PutUint32(b[16:], 16)
	u.PutUint16(b[20:], 1)
	u.PutUint16(b[22:], 1)
	u.PutUint32(b[24:], 22050)
	u.PutUint32(b[28:], 44100)
	u.PutUint16(b[32:], 2)
	u.PutUint16(b[34:], 16)
	u.PutUint32(b[40:], uint32(len(pcm)))
	return append(b, pcm...)
}

func panelAPI(addr string, dialog talk, worker panelWorker, memoryStatus string, memoryProfile ...string) http.Handler {
	mux := http.NewServeMux()
	slot := make(chan struct{}, 1)
	mux.HandleFunc("/api/panel/intercom", panelIntercom(worker))
	if memoryStatus != "" {
		mux.HandleFunc("GET /api/panel/memory-status", panelMemoryStatus(addr, memoryStatus))
		if len(memoryProfile) == 1 && memoryProfile[0] != "" {
			mux.HandleFunc("GET /api/panel/memory-records", panelMemoryRecords(addr, memoryProfile[0]))
		}
	}
	mux.HandleFunc("GET /api/panel/status", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2500*time.Millisecond)
		defer cancel()
		status := map[string]any{"panel": true, "board": nil}
		board := make(chan any, 1)
		go func() {
			var s struct {
				LastSeen  *time.Time `json:"last_seen"`
				Firmware  string     `json:"firmware,omitempty"`
				Connected bool       `json:"connected"`
				Event     string     `json:"event,omitempty"`
			}
			payload, err := worker(ctx, "board", nil, 1024)
			if err != nil || json.Unmarshal(payload, &s) != nil {
				board <- nil
				return
			}
			board <- s
		}()
		type item struct {
			name string
			ok   bool
		}
		ch := make(chan item, 3)
		for _, n := range []string{"bridge", "asr-health", "tts-health"} {
			go func(n string) { _, err := worker(ctx, n, nil, 1024); ch <- item{n, err == nil} }(n)
		}
		for range 3 {
			i := <-ch
			status[i.name] = i.ok
		}
		status["board"] = <-board
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(status)
	})
	mux.HandleFunc("POST /api/panel/turn", func(w http.ResponseWriter, r *http.Request) {
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		default:
			http.Error(w, "Тест уже идёт.", 429)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 42*time.Second)
		defer cancel()
		result := panelResult{}
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		switch kind {
		case "application/octet-stream":
			pcm, err := io.ReadAll(http.MaxBytesReader(w, r.Body, panelPCMMax))
			if err != nil || len(pcm) == 0 || len(pcm)%2 != 0 {
				http.Error(w, "Нужна запись до 15 секунд.", 400)
				return
			}
			start := time.Now()
			b, err := worker(ctx, "asr", pcm, 16<<10)
			elapsed := time.Since(start).Milliseconds()
			result.ASRMS = &elapsed
			var asr struct{ Text string }
			if err != nil || json.Unmarshal(b, &asr) != nil {
				http.Error(w, "Распознавание недоступно.", 502)
				return
			}
			result.Input = strings.TrimSpace(asr.Text)
		case "application/json":
			req := struct {
				Text string `json:"text"`
			}{}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
			d.DisallowUnknownFields()
			if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF {
				http.Error(w, "Проверь текст запроса.", 400)
				return
			}
			result.Input = strings.TrimSpace(req.Text)
		default:
			http.Error(w, "Нужен текст или PCM.", 415)
			return
		}
		if !utf8.ValidString(result.Input) || utf8.RuneCountInString(result.Input) > 1200 || result.Input == "" {
			http.Error(w, "Пустая или слишком длинная реплика.", 400)
			return
		}
		start := time.Now()
		f := faceStream{face: func(mood string) error { result.Emotion = mood; return nil }, text: func(s string) error {
			if strings.TrimSpace(s) != "" && result.TextMS == nil {
				elapsed := time.Since(start).Milliseconds()
				result.TextMS = &elapsed
			}
			if len(result.Text)+len(s) > 16<<10 {
				return errors.New("reply too large")
			}
			result.Text += s
			return nil
		}}
		if err := dialog(ctx, result.Input, true, f.push); err != nil || result.TextMS == nil {
			http.Error(w, "Василий не завершил тестовый ответ.", 502)
			return
		}
		result.Text = strings.TrimSpace(result.Text)
		if r.URL.Query().Get("voice") == "1" {
			t := []rune(result.Text)
			t = t[:min(600, len(t))]
			start := time.Now()
			audio, err := worker(ctx, "tts", []byte(strings.TrimSpace(string(t))), 25*44100)
			if err != nil || len(audio) < 2 || len(audio)%2 != 0 {
				result.AudioUnavailable = true
			} else {
				elapsed := time.Since(start).Milliseconds()
				result.WAVMS = &elapsed
				result.WAV = panelWAV(audio)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !panelLocal(r, addr) {
			http.Error(w, "local browser only", 403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
