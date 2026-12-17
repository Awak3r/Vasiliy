package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type event struct {
	Type    string `json:"type"`
	Text    string `json:"text,omitempty"`
	Emotion string `json:"emotion,omitempty"`
}

type talk func(context.Context, string, bool, func(string) error) error

type memoryRuntime struct {
	store *memory
	jobs  chan memoryJob
}

func authorized(r *http.Request, token string) bool {
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) == 1
}

func routes(token string, turn talk, optional ...memoryRuntime) http.Handler {
	return routesWithAudio(token, turn, nil, optional...)
}

type audioTalk func(context.Context, []byte, func(string) error) error

func routesWithAudio(token string, turn talk, audio audioTalk, optional ...memoryRuntime) http.Handler {
	mux := http.NewServeMux()
	var mem memoryRuntime
	if len(optional) != 0 {
		mem = optional[0]
		mux.HandleFunc("/v1/memory", mem.store.handler(token))
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok\n") })
	slot := make(chan struct{}, 1)
	traceEnabled := os.Getenv("VOICE_LATENCY_TRACE") == "1"
	mux.HandleFunc("POST /v1/turn", func(w http.ResponseWriter, r *http.Request) {
		var entry time.Time
		if traceEnabled {
			entry = time.Now()
		}
		w.Header().Set("Cache-Control", "no-store")
		if !authorized(r, token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		var pcm []byte
		if kind == "application/octet-stream" && audio != nil {
			var err error
			pcm, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 21*16000*2))
			if err != nil || len(pcm) == 0 || len(pcm)%2 != 0 {
				http.Error(w, "invalid PCM", 400)
				return
			}
		} else if kind != "application/json" {
			http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
			return
		}
		var req struct {
			Text  string `json:"text"`
			Reset bool   `json:"reset"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		decoder.DisallowUnknownFields()
		if pcm == nil && (decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF || strings.TrimSpace(req.Text) == "" || len(req.Text) > 4000) {
			http.Error(w, "invalid turn", http.StatusBadRequest)
			return
		}
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		default:
			http.Error(w, "a turn is already running", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		rc := http.NewResponseController(w)
		enc := json.NewEncoder(w)
		write := func(e event) error {
			if err := enc.Encode(e); err != nil {
				return err
			}
			return rc.Flush()
		}
		var trace *turnLatency
		if traceEnabled {
			trace = &turnLatency{entry: entry, path: "text", transport: "none", outcome: "error"}
			if pcm != nil {
				trace.path = "pcm"
			}
			defer trace.finish()
		}
		start := time.Now()
		if err := write(event{Type: "start"}); err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		if trace != nil {
			ctx = context.WithValue(ctx, turnLatencyKey{}, trace)
		}
		var first time.Duration
		var job memoryJob
		if mem.store != nil && pcm == nil {
			reply := mem.store.forget(req.Text)
			if reply == "" {
				reply = mem.store.storyTurn(req.Text, time.Now())
			}
			if reply != "" {
				if trace != nil {
					trace.path = "memory"
				}
				if strings.HasPrefix(reply, "Привет!") && r.Header.Get("X-Robot-Face") == "1" {
					if write(event{Type: "emotion", Emotion: "curious"}) != nil {
						return
					}
				}
				if write(event{Type: "delta", Text: reply}) == nil {
					trace.output()
					if write(event{Type: "done"}) == nil {
						trace.success()
					}
				}
				return
			}
			job = mem.store.job(strings.TrimSpace(req.Text))
		}
		stream := faceStream{face: func(name string) error {
			if r.Header.Get("X-Robot-Face") != "1" {
				return nil
			}
			return write(event{Type: "emotion", Emotion: name})
		}, text: func(text string) error {
			if first == 0 {
				first = time.Since(start)
			}
			err := write(event{Type: "delta", Text: text})
			if err == nil {
				trace.output()
			}
			return err
		}}
		if trace != nil {
			trace.dispatch = time.Now()
		}
		var err error
		if pcm != nil {
			err = audio(ctx, pcm, stream.push)
		} else {
			err = turn(ctx, strings.TrimSpace(req.Text), req.Reset, stream.push)
		}
		log.Printf("turn first_text=%v total=%v ok=%t", first, time.Since(start), err == nil)
		if err != nil {
			if trace != nil {
				switch ctx.Err() {
				case context.Canceled:
					trace.outcome = "canceled"
				case context.DeadlineExceeded:
					trace.outcome = "timeout"
				}
			}
			if ctx.Err() == nil {
				log.Printf("codex: %v", err)
			}
			text := "Ответ не завершён."
			if errors.Is(err, errLogin) {
				text = "Сначала войди в Codex через аккаунт ChatGPT."
			}
			write(event{Type: "error", Text: text})
			return
		}
		if write(event{Type: "done"}) == nil {
			trace.success()
			if job.text != "" {
				select {
				case mem.jobs <- job:
				default:
				}
			}
		}
	})
	return mux
}

// Enabled only for local testing. The robot's API still requires its own token.
func localUI(dir, addr, token string, api http.Handler) http.Handler {
	mux := http.NewServeMux()
	for path, name := range map[string]string{"/{$}": "robot-chat.html", "/robot-eyes.html": "robot-eyes.html"} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			http.ServeFile(w, r, filepath.Join(dir, name))
		})
	}
	bridge := func(w http.ResponseWriter, r *http.Request, target string) {
		if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); target == "/v1/turn" && kind != "application/json" {
			http.Error(w, "text only", 415)
			return
		}
		if r.Host != addr || (r.Method != http.MethodGet && r.Header.Get("Origin") != "http://"+addr) {
			http.Error(w, "local browser only", http.StatusForbidden)
			return
		}
		r = r.Clone(r.Context())
		r.URL.Path = target
		r.Header.Set("Authorization", "Bearer "+token)
		api.ServeHTTP(w, r)
	}
	mux.HandleFunc("POST /api/chat", func(w http.ResponseWriter, r *http.Request) { bridge(w, r, "/v1/turn") })
	mux.HandleFunc("/api/memory", func(w http.ResponseWriter, r *http.Request) { bridge(w, r, "/v1/memory") })
	mux.Handle("/", api)
	return mux
}

func main() {
	port := flag.Uint("port", 8790, "loopback port")
	model := flag.String("model", "", "explicit Codex model, if needed")
	ui := flag.String("ui", "", "serve the local browser prototype from this directory")
	profilePath := flag.String("memory", "", "private profile JSON path; empty disables the memory feature")
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	personality := flag.String("personality", filepath.Join(filepath.Dir(exe), "personality.md"), "optional robot personality file")
	flag.Parse()
	token := os.Getenv("ROBOT_TOKEN")
	home := os.Getenv("CODEX_HOME")
	if len(token) < 32 || !filepath.IsAbs(home) || *port == 0 || *port > 65535 {
		log.Fatal("set ROBOT_TOKEN (at least 32 characters) and an absolute dedicated CODEX_HOME; use a valid TCP port")
	}
	work, err := os.MkdirTemp("", "xiaozhi-codex-")
	if err != nil {
		log.Fatal(err)
	}
	c := &codexClient{work: work, model: *model, personalityPath: *personality, instruction: faceInstructions}
	defer os.RemoveAll(work)
	defer c.close()
	addr := "127.0.0.1:" + strconv.FormatUint(uint64(*port), 10)
	voice := &codexClient{work: work, model: "gpt-6.3-astra", personalityPath: *personality, instruction: " Отвечай на услышанную реплику, не пересказывай запись. Если речь неразборчива, попроси повторить." + faceInstructions}
	defer voice.close()
	dialog := withSearch(c)
	handler := routesWithAudio(token, dialog, voice.audioTurn)
	if *profilePath != "" {
		mem, err := openMemory(*profilePath)
		if err != nil {
			log.Fatalf("open memory: %v", err)
		}
		c.preferences = mem.preferences
		c.memoryEpoch = func() uint64 { mem.mu.Lock(); defer mem.mu.Unlock(); return mem.epoch }
		jobs := make(chan memoryJob, 4)
		workerDone := make(chan struct{})
		workerCtx, cancel := context.WithCancel(context.Background())
		defer func() { cancel(); <-workerDone }()
		go func() {
			defer close(workerDone)
			mem.run(workerCtx, jobs, &codexClient{work: work, model: *model, instruction: memoryInstruction})
		}()
		voice.preferences = mem.preferences
		handler = routesWithAudio(token, dialog, voice.audioTurn, memoryRuntime{mem, jobs})
	}
	if *ui != "" {
		for _, name := range []string{"robot-chat.html", "robot-eyes.html"} {
			if info, err := os.Stat(filepath.Join(*ui, name)); err != nil || !info.Mode().IsRegular() {
				log.Fatalf("prototype file unavailable: %s", name)
			}
		}
		handler = localUI(*ui, addr, token, handler)
	}
	server := &http.Server{Addr: addr, Handler: handler, ReadTimeout: 8 * time.Second, WriteTimeout: 50 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	log.Printf("robot listening on %s", addr)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server.BaseContext = func(_ net.Listener) context.Context { return ctx }
	stopped := make(chan struct{})
	go func() {
		<-ctx.Done()
		server.Shutdown(context.Background())
		close(stopped)
	}()
	if err := server.ListenAndServe(); err == http.ErrServerClosed {
		<-stopped
	} else {
		log.Print(err)
	}
}
