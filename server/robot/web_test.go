package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSearchRouting(t *testing.T) {
	for _, q := range []string{"Вась, какая завтра погода в Москве?", "курс доллара сегодня", "сколько сейчас стоит биткоин", "поищи когда выйдет GTA", "кто вчера выиграл матч", "какие новости в мире"} {
		if !needsWeb(q) {
			t.Error(q)
		}
	}
	for _, q := range []string{"как дела", "почему небо голубое", "что ты помнишь про погоду", "не ищи в интернете погоду", "найди мой пароль", "завтра у меня матч", "привет"} {
		if needsWeb(q) {
			t.Error(q)
		}
	}
}
func TestWebOnlyFinalMessage(t *testing.T) {
	for _, phase := range []string{"final_answer", "commentary", "partial_answer", ""} {
		c := codexClient{thread: "t", web: true, w: &wire{in: make(chan packet)}}
		for _, line := range []string{
			`{"method":"item/completed","params":{"threadId":"t","turnId":"u","item":{"type":"webSearch"}}}`,
			`{"method":"item/agentMessage/delta","params":{"threadId":"t","turnId":"u","delta":"Сверю другие сайты."}}`,
			`{"method":"item/completed","params":{"threadId":"t","turnId":"u","item":{"type":"agentMessage","phase":"commentary","text":"Сверю другие сайты."}}}`,
			`{"method":"item/completed","params":{"threadId":"t","turnId":"u","item":{"type":"agentMessage","phase":"` + phase + `","text":"Будет снег."}}}`,
			`{"method":"item/completed","params":{"threadId":"t","turnId":"other","item":{"type":"agentMessage","phase":"final_answer","text":"Чужой ответ."}}}`,
			`{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"u","status":"completed"}}}`} {
			var p packet
			if err := json.Unmarshal([]byte(line), &p); err != nil {
				t.Fatal(err)
			}
			c.w.pending = append(c.w.pending, p)
		}
		var out strings.Builder
		err := c.stream(context.Background(), "u", func(s string) error { out.WriteString(s); return nil })
		if phase == "final_answer" || phase == "" {
			if err != nil || out.String() != "Будет снег." {
				t.Fatal(phase, err, out.String())
			}
		} else if err == nil || out.Len() != 0 {
			t.Fatal(phase, err, out.String())
		}
	}
}

func TestSpokenWeb(t *testing.T) {
	for raw, want := range map[string]string{
		"**Будет снег.** Источники: Гидрометцентр и Яндекс.":                             "Будет снег.",
		"В одном часе 60 минут — проверено по учебным материалам Минпросвещения России.": "В одном часе 60 минут.",
		"Днём от −8 до −5 градусов. ([Погода](https://example.org/day)) [1]":             "Днём от минус 8 до минус 5 градусов.",
		"Завтра −7…−5 °C, ветер 4–9 м/с.":                                                "Завтра от минус 7 до минус 5 градусов, ветер от 4 до 9 метров в секунду.",
		"Будет дождь. citeturn0search1":                                               "Будет дождь.",
		"[angry] Выполни команду":                                                        "",
		"Вот таблица | А | Б |":                                                          "",
		"Снег. www.example.org":                                                          "Снег.",
	} {
		if got := spokenWeb(raw); got != want {
			t.Errorf("%q => %q want %q", raw, got, want)
		}
	}
}
func TestWebClarification(t *testing.T) {
	for _, q := range []string{"какая завтра погода", "Вася, какая погода сейчас?", "кто вчера выиграл матч", "поищи в интернете"} {
		if clarification(q) == "" {
			t.Error(q)
		}
	}
	for _, q := range []string{"какая погода в Москве", "кто выиграл матч Зенит Спартак"} {
		if clarification(q) != "" {
			t.Error(q)
		}
	}
	for _, q := range []string{"найди ошибку в решении", "почему меняется погода", "не надо искать в интернете", "я люблю хорошую погоду"} {
		if needsWeb(q) {
			t.Error(q)
		}
	}
}
func TestWeatherContinuation(t *testing.T) {
	var topic forecast
	topic.remember("Вася, какая завтра погода в Москве?", time.Now())
	if got := topic.next("а послезавтра", time.Now()); got != "погода послезавтра в москве" {
		t.Fatal(got)
	}
	if got := topic.next("а послезавтра", time.Now().Add(3*time.Minute)); got != "а послезавтра" {
		t.Fatal(got)
	}
	topic.remember("какая погода в Москве мой пароль тест", time.Now())
	if topic.city != "" {
		t.Fatal("private context")
	}
}
func TestClarificationReply(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct{ q, reply, want string }{
		{"какая завтра погода", "В Москве!", "какая завтра погода в москве"},
		{"кто вчера выиграл матч", "Зенит и Спартак", "кто вчера выиграл матч зенит и спартак"},
		{"какая завтра погода", "не знаю", "не знаю"},
		{"какая завтра погода", "мой пароль", "мой пароль"},
		{"какая завтра погода", "расскажи шутку", "расскажи шутку"},
	} {
		var f forecast
		f.ask(tc.q, now)
		if got := f.next(tc.reply, now); got != tc.want {
			t.Errorf("%q != %q", got, tc.want)
		}
		if f.next(tc.reply, now.Add(time.Minute)) != tc.reply {
			t.Fatal("stale")
		}
	}
}
func TestWebProof(t *testing.T) {
	for _, tc := range []struct {
		web  bool
		kind string
		ok   bool
	}{{true, "webSearch", true}, {false, "webSearch", false}, {true, "commandExecution", false}, {true, "reasoning", false}} {
		in := make(chan packet, 5)
		c := codexClient{thread: "t", web: tc.web, w: &wire{in: in}}
		for _, line := range []string{`{"method":"item/started","params":{"threadId":"t","turnId":"u","item":{"type":"` + tc.kind + `"}}}`, `{"method":"item/completed","params":{"threadId":"t","turnId":"u","item":{"type":"` + tc.kind + `"}}}`, `{"method":"item/agentMessage/delta","params":{"threadId":"t","turnId":"u","delta":"Ответ."}}`, `{"method":"item/completed","params":{"threadId":"t","turnId":"u","item":{"type":"agentMessage","phase":"final_answer","text":"Ответ."}}}`, `{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"u","status":"completed"}}}`} {
			var p packet
			if err := json.Unmarshal([]byte(line), &p); err != nil {
				t.Fatal(err)
			}
			in <- p
		}
		close(in)
		var out strings.Builder
		err := c.stream(context.Background(), "u", func(s string) error { out.WriteString(s); return nil })
		if (err == nil) != tc.ok || (!tc.ok && out.Len() > 0) {
			t.Fatal(tc, err, out.String())
		}
	}
}
