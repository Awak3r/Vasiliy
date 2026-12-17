package main

import (
	"strings"
	"testing"
	"time"
)

func TestForgetWithoutProfile(t *testing.T) {
	var m memory
	m.forget("Вася, забудь про гитару")
	if m.epoch == 0 {
		t.Fatal("dialog not invalidated")
	}
}
func TestConversation(t *testing.T) {
	var h conversation
	now := time.Now()
	h.begin(now, false, 0)
	h.record("chat", "кто ты", "Вася", now)
	h.record("api", "курс евро", "сто рублей", now)
	h.record("web", "поищи", "найдено", now)
	q := h.prompt("а почему", false)
	if strings.Contains(q, "кто ты") || !strings.Contains(q, "сто рублей") || !strings.Contains(q, "найдено") {
		t.Fatal(q)
	}
	h.record("chat", "а почему", "ответ", now)
	if h.prompt("ещё", false) != "ещё" || !strings.Contains(h.prompt("ещё", true), "кто ты") {
		t.Fatal("replay")
	}
	for i := 0; i < 10; i++ {
		h.record("api", "время", "час", now)
	}
	if strings.Contains(h.prompt("ещё", true), "кто ты") {
		t.Fatal("unbounded")
	}
	for _, tc := range []struct {
		reset bool
		epoch uint64
		at    time.Time
	}{{true, 0, now}, {false, 1, now}, {false, 1, now.Add(6 * time.Minute)}} {
		h.record("web", "поиск", "тема", now)
		if !h.begin(tc.at, tc.reset, tc.epoch) || h.prompt("ещё", true) != "ещё" {
			t.Fatal("stale", tc)
		}
	}
	h.record("chat", "мой пароль пример", "нельзя хранить", now)
	if h.prompt("тест", true) != "тест" {
		t.Fatal("private")
	}
}
