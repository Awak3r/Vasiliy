package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCompactContextLossless(t *testing.T) {
	now := time.Now()
	h := conversation{}
	for range 6 {
		h.record("web", "Что за птица?", "Это воробей.", now)
	}
	old := h.prompt("А где?", true)
	h.compact = true
	got := h.prompt("А где?", true)
	i, j := strings.Index(got, "[["), strings.LastIndex(got, "]]")
	if i < 0 || j < i || len(got) >= len(old) {
		t.Fatal("not compact", len(got), len(old))
	}
	t.Logf("history bytes: %d -> %d", len(old), len(got))
	var a [][4]string
	if err := json.Unmarshal([]byte(got[i:j+2]), &a); err != nil || len(a) != 6 {
		t.Fatal(err, a)
	}
	for i, x := range a {
		e := h.recent[i]
		if x != [4]string{e.Source, e.At, e.Question, e.Answer} {
			t.Fatal(x, e)
		}
	}
	prefs := `{"event:птица":"Записано 2026-12-29: Нашёл воробья","hobby":"Рисую птиц","local_date":"2026-12-29","related:птица":"event:птица"}`
	s := compactPreferences(prefs)
	for _, v := range []string{"Нашёл воробья", "Рисую птиц", "2026-12-29", "related:птица", "event:птица"} {
		if !strings.Contains(s, v) {
			t.Fatal(s)
		}
	}
	if strings.Contains(s, "Записано ") {
		t.Fatal(s)
	}
}
func TestResidentBusy(t *testing.T) {
	r := &residentCodex{client: &codexClient{preferences: func() string { t.Fatal("idle task touched active request"); return "" }}}
	r.mu.Lock()
	r.idle(context.Background())
	r.mu.Unlock()
}
