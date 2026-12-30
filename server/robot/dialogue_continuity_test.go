package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDialogTopicShift(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var wireOutput bytes.Buffer
	replies := make(chan packet, 1)
	id := 1
	replies <- packet{ID: &id, Result: json.RawMessage(`{"status":"unsubscribed"}`)}
	close(replies)
	c := &codexClient{thread: "old-topic", w: &wire{in: replies, out: json.NewEncoder(&wireOutput)}}
	h := routes("local", searchRouter(c, func(_ context.Context, q string) (string, error) {
		if q != "поищи новости про телескоп" {
			t.Fatalf("unexpected search after shifting topics: %q", q)
		}
		return "Начались наблюдения.", nil
	}))
	dialogTurn(t, h, "поищи новости про телескоп")
	if got := dialogTurn(t, h, "Нет, я про другое"); !strings.Contains(got, "О чём тогда?") || len(c.history.recent) != 0 {
		t.Fatalf("topic shift retained the old answer: %s (%+v)", got, c.history.recent)
	}
	if c.thread != "" || !strings.Contains(wireOutput.String(), `"method":"thread/unsubscribe"`) || !strings.Contains(wireOutput.String(), `"threadId":"old-topic"`) {
		t.Fatalf("live context survived the shift: %s", wireOutput.String())
	}
	dialogTurn(t, h, "поищи новости про телескоп")
	if got := dialogTurn(t, h, "Нет, я про другое: сколько минут в часе?"); !strings.Contains(got, "60 минут") || len(c.history.recent) != 1 || strings.Contains(c.history.recent[0].Question, "телескоп") {
		t.Fatalf("topic reset did not handle the replacement question: %s (%+v)", got, c.history.recent)
	}
}

func TestDialogJustListen(t *testing.T) {
	c, h := scriptedDialog(t, "[neutral] Похоже, день выдался тяжёлый.", "[neutral] Это обидно.")
	var wire bytes.Buffer
	c.w.out = json.NewEncoder(&wire)
	const listen = "Без советов, просто послушай"
	if got := dialogTurn(t, h, listen); !strings.Contains(got, "Слушаю.") || wire.Len() != 0 {
		t.Fatalf("expected a short acknowledgement without a model call: %s (%s)", got, wire.String())
	}
	for _, text := range []string{"Новости с утра только расстроили", "А потом ещё поезд отменили"} {
		wire.Reset()
		dialogTurn(t, h, text)
		if got := wire.String(); !strings.Contains(got, "не давай советов") || !strings.Contains(got, text) {
			t.Fatalf("listening mode did not reach the model: %s", got)
		}
	}
	if got := dialogMemory(t).job(listen).text; got != "" {
		t.Fatalf("a listening request is not a permanent preference: %q", got)
	}
}

func TestDialogFollowUpWithoutCurrentSubject(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	c := &codexClient{}
	h := routes("local", searchRouter(c, func(context.Context, string) (string, error) {
		return "", errors.New("fixture lookup failed")
	}))
	for _, setup := range []func(){
		func() {},
		func() {
			dialogTurn(t, h, "Сколько минут в часе?")
			dialogTurn(t, h, "поищи новости про телескоп")
		},
		func() {
			dialogTurn(t, h, "Сколько минут в часе?")
			c.history.last = time.Now().Add(-2 * time.Minute)
		},
	} {
		setup()
		if got := dialogTurn(t, h, "А почему?"); !strings.Contains(got, "О чём именно ты спрашиваешь?") {
			t.Fatalf("used an absent or stale subject: %s", got)
		}
	}
}

func TestDialogShortFollowUps(t *testing.T) {
	c, h := scriptedDialog(t, "[neutral] Так устроено деление времени.", "[neutral] Для собак час длится столько же.")
	var wire bytes.Buffer
	c.w.out = json.NewEncoder(&wire)
	dialogTurn(t, h, "Сколько минут в часе?")
	dialogTurn(t, h, "А почему?")
	if got := wire.String(); !strings.Contains(got, "В часе 60 минут") || !strings.Contains(got, "объясни причину") || !strings.Contains(got, "А почему?") {
		t.Fatalf("why did not use the immediate local answer: %s", got)
	}
	wire.Reset()
	dialogTurn(t, h, "А собаки?")
	if got := wire.String(); !strings.Contains(got, "тот же вопрос") || !strings.Contains(got, "А собаки?") {
		t.Fatalf("comparison did not retain the question: %s", got)
	}
}
