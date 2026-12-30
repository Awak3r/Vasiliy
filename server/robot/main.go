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
	"regexp"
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
	// A local exchange bypasses the model thread and its short-term mood.
	var resetAfterLocal bool
	mux.HandleFunc("POST /v1/turn", func(w http.ResponseWriter, r *http.Request) {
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
		start := time.Now()
		if err := write(event{Type: "start"}); err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		var first time.Duration
		var job memoryJob
		if mem.store != nil && (req.Reset || pcm != nil) {
			mem.store.endFollowUp()
		}
		if mem.store != nil && pcm == nil {
			reply := mem.store.forget(req.Text)
			if reply == "" {
				reply = mem.store.remember(req.Text)
			}
			if reply == "" {
				reply = mem.store.storyTurn(req.Text, time.Now())
			}
			if reply != "" {
				resetAfterLocal = true
				if strings.HasPrefix(reply, "Привет!") && r.Header.Get("X-Robot-Face") == "1" {
					if write(event{Type: "emotion", Emotion: "curious"}) != nil {
						return
					}
				}
				if write(event{Type: "delta", Text: reply}) == nil {
					write(event{Type: "done"})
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
			return write(event{Type: "delta", Text: text})
		}}
		var err error
		if pcm != nil {
			err = audio(ctx, pcm, stream.push)
		} else {
			err = turn(ctx, strings.TrimSpace(req.Text), req.Reset || resetAfterLocal, stream.push)
			resetAfterLocal = false
		}
		log.Printf("turn first_text=%v total=%v ok=%t", first, time.Since(start), err == nil)
		if err != nil {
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
		if write(event{Type: "done"}) == nil && job.text != "" {
			select {
			case mem.jobs <- job:
			default:
			}
		}
	})
	return mux
}

// Enabled only for local testing. The robot's API still requires its own token.
func localUI(dir, addr, token string, api http.Handler, panel ...http.Handler) http.Handler {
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
	if len(panel) > 0 {
		mux.Handle("/api/panel/", panel[0])
		mux.HandleFunc("GET /panel", func(w http.ResponseWriter, r *http.Request) {
			if !panelLocal(r, addr) {
				http.Error(w, "local browser only", 403)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; media-src blob:; frame-ancestors 'self'; base-uri 'none'; form-action 'self'")
			http.ServeFile(w, r, filepath.Join(dir, "vasiliy-panel.html"))
		})
	}
	mux.Handle("/", api)
	return mux
}

func main() {
	port := flag.Uint("port", 8790, "loopback port")
	previewLab := flag.Bool("preview-lab", false, "isolated fixture runner only; no profile, UI or board")
	residentMode := flag.Bool("resident-codex", false, "prepare and recover the dialogue without synthetic turns; compact context without dropping entries")
	warmCodex := flag.Bool("warm-codex", false, "authenticate the dialogue transport before accepting requests")
	warmThread := flag.Bool("warm-thread", false, "also open an empty dialogue at startup when memory is disabled")
	model := flag.String("model", "", "explicit Codex model, if needed")
	ui := flag.String("ui", "", "serve the local browser prototype from this directory")
	panelHost := flag.String("panel-host", "", "explicit HTTPS host for the authenticated panel edge")
	profilePath := flag.String("memory", "", "private profile JSON path; empty disables the memory feature")
	statusPath := flag.String("memory-status-file", "", "read-only memory status projection for the owner panel")
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	personality := flag.String("personality", filepath.Join(filepath.Dir(exe), "personality.md"), "optional robot personality file")
	flag.Parse()
	if *panelHost != "" && *profilePath != "" {
		log.Fatal("public panel cannot open a memory profile")
	}
	if *statusPath != "" {
		if err := checkMemorySummaryPath(*statusPath, *profilePath); err != nil {
			log.Fatal(err)
		}
	}
	if *previewLab && (*profilePath != "" || *ui != "" || *panelHost != "" || *port != 18790) {
		log.Fatal("preview lab requires isolated port 18790 without memory or UI")
	}
	token := os.Getenv("ROBOT_TOKEN")
	home := os.Getenv("CODEX_HOME")
	if len(token) < 32 || !filepath.IsAbs(home) || *port == 0 || *port > 65535 {
		log.Fatal("set ROBOT_TOKEN (at least 32 characters) and an absolute dedicated CODEX_HOME; use a valid TCP port")
	}
	work, err := os.MkdirTemp("", "xiaozhi-codex-")
	if err != nil {
		log.Fatal(err)
	}
	c := &codexClient{work: work, model: *model, personalityPath: *personality, instruction: faceInstructions, compact: *residentMode}
	defer os.RemoveAll(work)
	defer c.close()
	addr := "127.0.0.1:" + strconv.FormatUint(uint64(*port), 10)
	voice := &codexClient{work: work, model: "gpt-6.3-astra", personalityPath: *personality, instruction: " Отвечай на услышанную реплику, не пересказывай запись. Если речь неразборчива, попроси повторить." + faceInstructions}
	defer voice.close()
	dialog := withSearch(c)
	resident := &residentCodex{client: c}
	if *residentMode {
		c.history.compact = true
		dialog = resident.wrap(dialog)
	}
	handler := routesWithAudio(token, dialog, voice.audioTurn)
	if *profilePath != "" {
		mem, err := openMemory(*profilePath)
		if err != nil {
			log.Fatalf("open memory: %v", err)
		}
		mem.summaryPath = *statusPath
		if err := mem.publishSummary(); err != nil {
			log.Print("memory: unable to publish status")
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
	if *panelHost != "" && (*ui == "" || !regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{2,100}$`).MatchString(*panelHost) || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(os.Getenv("VASILIY_PANEL_EDGE_KEY"))) {
		log.Fatal("remote panel requires UI, a DNS hostname, and a private 64-hex edge key")
	}
	if *ui != "" {
		for _, name := range []string{"robot-chat.html", "robot-eyes.html", "vasiliy-panel.html"} {
			if info, err := os.Stat(filepath.Join(*ui, name)); err != nil || !info.Mode().IsRegular() {
				log.Fatalf("prototype file unavailable: %s", name)
			}
		}
		sandbox := &codexClient{work: work, model: *model, personalityPath: *personality, instruction: faceInstructions}
		defer sandbox.close()
		handler = localUI(*ui, addr, token, handler, panelAPI(addr, withSearch(sandbox), localPanelWorker, *statusPath))
		if *panelHost != "" {
			handler = publicPanel(*panelHost, addr, os.Getenv("VASILIY_PANEL_EDGE_KEY"), handler)
		}
	}
	if *previewLab {
		scratch := &codexClient{work: work, model: *model, personalityPath: *personality, instruction: faceInstructions}
		defer scratch.close()
		prime := func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			scratch.resetThread(ctx)
			if err := scratch.warmThread(ctx); err != nil {
				scratch.close()
			}
		}
		prime()
		handler = previewRoutes(token, handler, func(ctx context.Context, text string, _ bool, emit func(string) error) error {
			if scratch.turns != 0 {
				scratch.close()
			}
			return scratch.turn(ctx, text, false, emit)
		}, prime)
	}
	server := &http.Server{Addr: addr, Handler: handler, ReadTimeout: 8 * time.Second, WriteTimeout: 50 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *warmCodex || *warmThread || *residentMode {
		started := time.Now()
		warmCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		var err error
		if *residentMode {
			err = c.warmResident(warmCtx)
		} else if *warmThread {
			err = c.warmThread(warmCtx)
		} else {
			err = c.warm(warmCtx)
		}
		cancel()
		log.Printf("codex warm transport elapsed=%v ok=%t thread=%t", time.Since(started), err == nil, c.thread != "")
		if ctx.Err() != nil {
			return
		}
	}
	if *residentMode {
		workerCtx, end := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); resident.serve(workerCtx) }()
		defer func() { end(); <-done }()
	}
	log.Printf("robot listening on %s", addr)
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
