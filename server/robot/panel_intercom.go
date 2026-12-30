package main

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

func panelIntercom(worker panelWorker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		var name string
		var body []byte
		switch r.Method {
		case http.MethodGet:
			name = "intercom-status"
		case http.MethodDelete:
			name = "intercom-cancel"
		case http.MethodPost:
			name = "intercom-send"
			ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if ct != "application/json" {
				http.Error(w, "Нужно текстовое сообщение.", 415)
				return
			}
			var req struct {
				Text string `json:"text"`
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
			d.DisallowUnknownFields()
			if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF {
				http.Error(w, "Неверный формат сообщения.", 400)
				return
			}
			req.Text = strings.TrimSpace(req.Text)
			if req.Text == "" || !utf8.ValidString(req.Text) || utf8.RuneCountInString(req.Text) > 240 {
				http.Error(w, "Нужно сообщение от 1 до 240 знаков.", 400)
				return
			}
			body, _ = json.Marshal(req)
		default:
			http.Error(w, "method not allowed", 405)
			return
		}
		data, err := worker(ctx, name, body, 1024)
		if err != nil {
			switch err {
			case errIntercomConflict:
				http.Error(w, "Предыдущее сообщение уже передаётся или ещё ждёт.", 409)
			case errIntercomInput:
				http.Error(w, "Нужен обычный текст, без управляющих символов.", 400)
			default:
				http.Error(w, "Связь с голосовым мостом недоступна.", 502)
			}
			return
		}
		var st struct {
			State   string     `json:"state"`
			Expires *time.Time `json:"expires,omitempty"`
		}
		if json.Unmarshal(data, &st) != nil || st.State == "" {
			http.Error(w, "Не удалось проверить очередь.", 502)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			w.WriteHeader(202)
		}
		json.NewEncoder(w).Encode(st)
	}
}
