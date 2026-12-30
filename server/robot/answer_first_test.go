package main

import (
	"strings"
	"testing"
)

func TestAnswerFirstSentence(t *testing.T) {
	var out []string
	f := replyFilter{answerFirst: true, emit: func(s string) error { out = append(out, s); return nil }}
	for _, part := range []string{"[curious] Хороший во", "прос! ", "Свет рассеивается в воздухе."} {
		if err := f.push(part); err != nil {
			t.Fatal(err)
		}
	}
	if len(out) != 0 {
		t.Fatalf("premature speech: %q", out)
	}
	if err := f.push(" Голубой свет"); err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0] != "[curious] Свет рассеивается в воздухе. " {
		t.Fatalf("first sentence: %q", out)
	}
	if err := f.push(" рассеивается сильнее."); err != nil {
		t.Fatal(err)
	}
	if err := f.finish(); err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || strings.TrimSpace(f.spoken) != "Свет рассеивается в воздухе. Голубой свет рассеивается сильнее." {
		t.Fatalf("speech and history: %q %q", out, f.spoken)
	}
}

func TestAnswerFirstScope(t *testing.T) {
	for _, tc := range []struct {
		enabled   bool
		raw, want string
	}{
		{true, "[happy] Отличный вопрос! [serious] Вода замёрзла.", "[serious] Вода замёрзла."},
		{false, "[happy] Отличный вопрос!", "[happy] Отличный вопрос!"},
		{true, "Хороший вопрос?", "Хороший вопрос?"},
		{true, "Дай подумать. Это из-за ветра.", "Это из-за ветра."},
		{true, "Я не знаю. Хороший вопрос!", "Я не знаю. Хороший вопрос!"},
		{true, "Хороший вопрос помогает разобраться.", "Хороший вопрос помогает разобраться."},
		{true, "Потому что давление упало.", "Потому что давление упало."},
	} {
		var out strings.Builder
		f := replyFilter{answerFirst: tc.enabled, emit: func(s string) error { out.WriteString(s); return nil }}
		if err := f.push(tc.raw); err != nil {
			t.Fatal(err)
		}
		if err := f.finish(); err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(out.String()) != tc.want {
			t.Errorf("%q => %q want %q", tc.raw, out.String(), tc.want)
		}
	}
}

func TestAnswerFirstInstructions(t *testing.T) {
	if !strings.Contains(speechRules, "сразу назови причину") || !strings.Contains(speechRules, "не выдумывай") {
		t.Fatal("missing causal lead and uncertainty instruction")
	}
}
