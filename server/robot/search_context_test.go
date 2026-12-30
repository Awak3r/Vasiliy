package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPublicSearchChain(t *testing.T) {
	c := &codexClient{preferences: func() string { t.Fatal("read profile"); return "" }}
	var calls []string
	turn := searchRouter(c, func(_ context.Context, q string) (string, error) {
		calls = append(calls, q)
		return []string{"Первая дата.", "Старая цена.", "Новая цена.", "Для компьютера."}[len(calls)-1], nil
	})
	h := routes("local", turn)
	c.history.record("chat", "Моя личная история", "Про телескоп", time.Now())
	for i, q := range []string{"Вась, когда выйдет новая GTA?", "А сколько она будет стоить?", "Нет, ты ошибся, перепроверь!", "А на ПК?"} {
		dialogTurn(t, h, q)
		want := []string{q, "сколько стоит новая gta", "сколько стоит новая gta", "сколько стоит новая gta на пк"}[i]
		if len(calls) != i+1 || calls[i] != want {
			t.Fatalf("%s: %v", q, calls)
		}
	}
	if got := c.history.prompt("уточни", true); strings.Contains(got, "Старая цена") || !strings.Contains(got, "Новая цена") || !strings.Contains(got, "телескоп") {
		t.Fatal(got)
	}
}

func TestPublicRecheckFailure(t *testing.T) {
	c := &codexClient{preferences: func() string { t.Fatal("fell back to chat"); return "" }}
	calls := 0
	h := routes("local", searchRouter(c, func(_ context.Context, q string) (string, error) {
		calls++
		if calls == 1 {
			return "Старая цена.", nil
		}
		if q != "сколько стоит игра" {
			t.Fatal(q)
		}
		return "", context.DeadlineExceeded
	}))
	dialogTurn(t, h, "Сколько стоит игра?")
	if got := dialogTurn(t, h, "Вася, проверь ещё раз!"); calls != 2 || !strings.Contains(got, "Не удалось") || strings.Contains(c.history.prompt("и что", true), "Старая цена") {
		t.Fatal(got)
	}
}

func TestPublicSearchReset(t *testing.T) {
	var epoch uint64
	for _, mode := range []string{"reset", "epoch", "local", "failure", "forget"} {
		calls := 0
		c := &codexClient{}
		if mode != "forget" {
			c.memoryEpoch = func() uint64 { return epoch }
		}
		turn := searchRouter(c, func(_ context.Context, q string) (string, error) {
			calls++
			if mode == "failure" {
				return "", context.DeadlineExceeded
			}
			return "Проверил.", nil
		})
		run := func(q string, reset bool) string {
			var answer strings.Builder
			err := turn(context.Background(), q, reset, func(s string) error { answer.WriteString(s); return nil })
			if err != nil {
				t.Fatal(err)
			}
			return answer.String()
		}
		run("Когда выйдет новая GTA?", false)
		switch mode {
		case "epoch":
			epoch++
		case "local":
			run("сколько минут в часе", false)
		case "forget":
			run("забудь про игры", false)
		}
		got := run("А сколько она будет стоить?", mode == "reset")
		if calls != 1 || !strings.Contains(got, "[curious]") {
			t.Fatal(mode, calls, got)
		}
	}
}

func TestPublicSearchPrivacy(t *testing.T) {
	now := time.Now()
	for _, q := range []string{"не запоминай, поищи сколько стоит ноутбук", "найди номер моего паспорта", "поищи мой домашний адрес", "поищи, я собираю катер, сколько стоит винт", "без интернета, сколько стоит игра"} {
		if needsWeb(q) {
			t.Error(q)
		}
	}
	var p publicSearch
	p.remember("Когда выйдет новая GTA?", now)
	for _, q := range []string{"А сколько она будет стоить, мой пароль тест?", "не ищи в интернете", "найди мою переписку", "а ещё?"} {
		if got, _ := p.next(q, now); got != q {
			t.Fatal(q, got)
		}
	}
	if got, _ := p.next("А на ПК?", now.Add(2*time.Minute)); strings.Contains(got, "gta") {
		t.Fatal(got)
	}
}
