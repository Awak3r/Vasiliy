package main

import (
	"context"
	"strings"
	"testing"
)

func TestReplyFilter(t *testing.T) {
	for raw, want := range map[string]string{
		"[neutral] Ответ. example.org/news":                         "[neutral] Ответ.",
		"[neutral] Встреча в 24:50.":                                "[confused] Не получилось сформулировать ответ.",
		"[neutral] Счёт 25:11.":                                     "[neutral] Счёт 25:11.",
		"[happy] **Ура!** [proud] Получилось.":                      "[happy] Ура! [proud] Получилось.",
		"[neutral] Ответ. Ответ! Источники: example.org":            "[neutral] Ответ.",
		"[serious] Версия 2.6.12. Подробнее: https://example.org/a": "[serious] Версия 2.6.12.",
		"[neutral] Сейчас −5°C. citeturn0search0":                "[neutral] Сейчас минус 5 градусов.",
		"[neutral] Открой [сайт](https://example.org).":             "[neutral] Открой сайт.",
		"[happy] https://example.org":                               "[confused] Не получилось сформулировать ответ.",
		"[neutral] Встреча в 25:88.":                                "[confused] Не получилось сформулировать ответ.",
		"[neutral] Я здесь. [sad] Я здесь.":                         "[neutral] Я здесь.",
	} {
		var out strings.Builder
		v := replyFilter{emit: func(s string) error { out.WriteString(s); return nil }}
		for _, r := range raw {
			if err := v.push(string(r)); err != nil {
				t.Fatal(err)
			}
		}
		if err := v.finish(); err != nil || strings.TrimSpace(out.String()) != want {
			t.Errorf("%q => %q, want %q", raw, out.String(), want)
		}
	}
}
func TestFirstPhraseStreams(t *testing.T) {
	var out strings.Builder
	v := replyFilter{emit: func(s string) error { out.WriteString(s); return nil }}
	if err := v.push("[neutral] Привет. Вторая"); err != nil || !strings.Contains(out.String(), "Привет. ") {
		t.Fatal(out.String(), err)
	}
}
func TestDirectHistory(t *testing.T) {
	chat := &codexClient{}
	talk := withSearch(chat)
	emit := func(string) error { return nil }
	if err := talk(context.Background(), "который час", false, emit); err != nil || chat.history == nil || !strings.Contains(chat.history.prompt("а там", false), "Москве") {
		t.Fatal("not recorded", err)
	}
	if err := talk(context.Background(), "который час во Владивостоке", true, emit); err != nil || strings.Contains(chat.history.prompt("а там", true), "Москве") {
		t.Fatal("reset", err)
	}
}
