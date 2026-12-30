package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestProjectCompletionUpdatesOnTextTurn(t *testing.T) {
	m := dialogMemory(t)
	m.storyTurn("Я собираю модель ракеты", time.Now())
	jobs := make(chan memoryJob, 1)
	h := routes("local", func(_ context.Context, text string, _ bool, emit func(string) error) error {
		if text != "Я закончил модель ракеты" {
			t.Fatalf("chat got %q", text)
		}
		return emit("[happy] Как здорово, что модель готова!")
	}, memoryRuntime{store: m, jobs: jobs})
	if got := dialogTurn(t, h, "Я закончил модель ракеты"); !strings.Contains(got, "модель готова") || !strings.Contains(m.Rules["project:ракеты"], "я закончил модель ракеты") {
		t.Fatal(got, m.Rules)
	}
	select {
	case duplicate := <-jobs:
		t.Fatalf("completion was already recorded locally: %q", duplicate.text)
	default:
	}
}

func TestProjectNamedCompletion(t *testing.T) {
	for _, asked := range []bool{false, true} {
		name := "before prompt"
		if asked {
			name = "after prompt"
		}
		t.Run(name, func(t *testing.T) {
			m := dialogMemory(t)
			now := time.Now()
			at := now.AddDate(0, 0, -3)
			for _, q := range []string{"Я собираю модель ракеты", "У неё сломался стабилизатор", "Я хочу заменить стабилизатор", "Я собираю катер"} {
				m.storyTurn(q, at)
			}
			if asked && !strings.Contains(m.storyTurn("привет", now), "заменить деталь") {
				t.Fatal("missing prior project prompt", m.Rules)
			}
			m, err := openMemory(m.path) // No short-reply association survives restart.
			if err != nil {
				t.Fatal(err)
			}
			prior := m.Rules["project:ракеты"]
			for _, q := range []string{"Я доделал двигатель ракеты", "Я доделал ракету", "Мой брат доделал модель ракеты", "Я не доделал модель ракеты", "Я доделал модель ракеты?", "Я доделал её", "готово"} {
				m.storyTurn(q, now)
				if m.Rules["project:ракеты"] != prior {
					t.Fatalf("unsafe completion %q: %v", q, m.Rules)
				}
			}
			const completion = "я доделал модель ракеты"
			m.storyTurn(completion, now)
			m.storyTurn(completion, now.Add(time.Second))
			m, err = openMemory(m.path)
			if err != nil {
				t.Fatal(err)
			}
			got := m.Rules["project:ракеты"]
			if strings.Count(got, completion) != 1 || strings.Contains(got, askedProject) || len(m.Rules) != 2 || m.Rules["project:катер"] != "я собираю катер" || m.storyTurn("привет", now.AddDate(0, 0, 1)) != "" {
				t.Fatalf("completion was not persisted in place or still prompted: %v", m.Rules)
			}
		})
	}
}
