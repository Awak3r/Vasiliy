package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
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
func TestWebProof(t *testing.T) {
	for _, tc := range []struct {
		web  bool
		kind string
		ok   bool
	}{{true, "webSearch", true}, {false, "webSearch", false}, {true, "commandExecution", false}, {true, "reasoning", false}} {
		in := make(chan packet, 5)
		c := codexClient{thread: "t", web: tc.web, w: &wire{in: in}}
		for _, line := range []string{`{"method":"item/started","params":{"threadId":"t","turnId":"u","item":{"type":"` + tc.kind + `"}}}`, `{"method":"item/completed","params":{"threadId":"t","turnId":"u","item":{"type":"` + tc.kind + `"}}}`, `{"method":"item/agentMessage/delta","params":{"threadId":"t","turnId":"u","delta":"Ответ."}}`, `{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"u","status":"completed"}}}`} {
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
