package main

import (
	"strings"
	"testing"
)

func TestSpeechRecovery(t *testing.T) {
	for _, raw := range []string{"[happy] Привет, [curious] как дела?", "**[happy]** Привет, как дела?", "[Happy] Привет, как дела?", "[happy] *Привет*, как дела?"} {
		var out strings.Builder
		v := replyFilter{emit: func(s string) error { out.WriteString(s); return nil }}
		for _, r := range raw {
			if err := v.push(string(r)); err != nil {
				t.Fatal(err)
			}
		}
		if err := v.finish(); err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(out.String()) != "[happy] Привет, как дела?" {
			t.Errorf("%q: %q", raw, out.String())
		}
	}
}
func TestSpeechRetryBoundaries(t *testing.T) {
	_, h := scriptedDialog(t, "[neutral] Всё в порядке. https://example.org", "[happy] Следующий ответ.")
	if got := dialogTurn(t, h, "Как ты?"); !strings.Contains(got, "Всё в порядке.") || strings.Contains(got, "Следующий") || strings.Contains(got, "example") {
		t.Fatal(got)
	}
	if got := dialogTurn(t, h, "Что дальше?"); !strings.Contains(got, "Следующий ответ.") {
		t.Fatal(got)
	}
	_, h = scriptedDialog(t, "[neutral] https://example.org", "[neutral] Встреча в 25:88.", "[neutral] Лишний ответ.")
	if got := dialogTurn(t, h, "Как ты?"); strings.Count(got, "сформулировать") != 1 || strings.Contains(got, "example") || strings.Contains(got, "25:88") || strings.Contains(got, "Лишний") {
		t.Fatal(got)
	}
}
func TestSpeechRetry(t *testing.T) {
	_, h := scriptedDialog(t, "[neutral] [12]", "[happy] Я робот.")
	got := dialogTurn(t, h, "Кто ты такой?")
	if !strings.Contains(got, "Я робот.") || strings.Contains(got, "сформулировать") {
		t.Fatal(got)
	}
}
