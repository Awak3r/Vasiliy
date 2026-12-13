package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

//go:embed robot-chat.html robot-eyes.html
var pages embed.FS

const address = "127.0.0.1:8787"

const persona = `Ты настольный робот с характером старшего брата. Говори на живом русском на «ты», коротко и по делу. Поддерживай без нравоучений. Можешь чуть подколоть, если это уместно, но не унижай. Не навязывай советов. Не изображай реального родственника. Отвечай только текстом, не вызывай инструменты. Ниже история разговора в JSON; ответь на последнюю реплику пользователя.`

type message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

func newHandler(ask func(context.Context, string) (string, error)) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, pages, "robot-chat.html")
	})
	mux.HandleFunc("GET /robot-eyes.html", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, pages, "robot-eyes.html")
	})
	slot := make(chan struct{}, 1)
	mux.HandleFunc("POST /api/chat", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fail := func(code int, text string) {
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(map[string]string{"error": text})
		}
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if kind != "application/json" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			fail(http.StatusForbidden, "Запрос не с локальной страницы чата.")
			return
		}
		var input struct {
			Messages []message `json:"messages"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || !valid(input.Messages) {
			fail(http.StatusBadRequest, "Проверь текст сообщения и попробуй снова.")
			return
		}
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		default:
			fail(http.StatusTooManyRequests, "Предыдущий запрос ещё выполняется.")
			return
		}
		history, _ := json.Marshal(input.Messages)
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		answer, err := ask(ctx, persona+"\n\n"+string(history))
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				fail(http.StatusGatewayTimeout, "Hermes не успел ответить. Попробуй ещё раз.")
			} else {
				log.Printf("Hermes: %v", err)
				fail(http.StatusBadGateway, "Не удалось получить ответ от Hermes.")
			}
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"reply": answer})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != address && r.Host != "localhost:8787" {
			http.Error(w, "unexpected host", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func valid(history []message) bool {
	if len(history) == 0 || len(history) > 15 || len(history)%2 == 0 {
		return false
	}
	for i, m := range history {
		if m.Role != [2]string{"user", "assistant"}[i%2] || strings.TrimSpace(m.Text) == "" || len(m.Text) > 8000 {
			return false
		}
	}
	return true
}

func askHermes(ctx context.Context, prompt string) (string, error) {
	cmd := exec.CommandContext(ctx, "hermes.exe", "--safe-mode", "chat", "--provider", "openai-codex", "--model", "gpt-6.2-sol", "--oneshot", "--quiet", "--query-file", "-")
	cmd.Stdin = strings.NewReader(prompt)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("CLI failed: %w", err)
	}
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
		if !strings.HasPrefix(line, "session_id: local-") && !strings.HasPrefix(line, "\ufeffsession_id: local-") {
			lines = append(lines, line)
		}
	}
	answer := strings.TrimSpace(strings.Join(lines, "\n"))
	if answer == "" {
		return "", errors.New("empty CLI response")
	}
	return answer, nil
}

func main() {
	server := &http.Server{Addr: address, Handler: newHandler(askHermes), ReadTimeout: 10 * time.Second, WriteTimeout: 75 * time.Second, IdleTimeout: 30 * time.Second}
	log.Printf("Чат робота: http://%s", address)
	log.Fatal(server.ListenAndServe())
}
