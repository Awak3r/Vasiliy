package main

import (
	"context"
	"testing"
)

func TestCompleteQuestionWindow(t *testing.T) {
	t.Setenv("VOICE_COMPLETE_END", "1")
	t.Setenv("VOICE_EXPLICIT_END", "0")
	for _, tc := range []struct {
		q    string
		want int
	}{
		{"Почему птицы поют?", 480}, {"почему зимой замерзают реки", 480}, {"Вася, почему лёд трещит под коньками", 480}, {"почему коты мурлыкают", 480}, {"почему гремит гром", 480}, {"который час", 480},
		{"почему птицы", 720}, {"почему когда поют", 720}, {"почему они хотят", 720}, {"почему под снегом", 720}, {"почему птицы поют когда", 720}, {"почему лёд трещит под", 720}, {"почему лёд трещит под моими", 720}, {"почему зимой желтеют", 720}, {"почему если идёт дождь", 720}, {"почему небо голубое", 480}, {"Почему снег белый?", 480}, {"почему море солёное", 480}, {"почему небо голубое когда", 720}, {"почему небо сегодня", 720}, {"почему снег белый а лёд", 720}, {"как сделать", 720}, {"я думаю почему птицы поют", 720},
	} {
		for _, pause := range []int{0, 180, 300, 420, 480, 660} {
			d := &decoder{silero: true}
			d.detect(16000, true, true)
			var a earlyASR
			if pause > 0 {
				a.done = make(chan string, 1)
				a.done <- "почему птицы"
				for ms := 60; ms <= pause; ms += 60 {
					if d.detect(960, true, false) || a.fastEnd(d, true) {
						t.Fatalf("interrupted at %d", ms)
					}
				}
				d.detect(960, true, true)
				a.observe(context.Background(), "local", d, true)
			}
			a.done = make(chan string, 1)
			a.done <- tc.q
			want := tc.want
			if pause > 0 {
				want = 720
			}
			for ms := 60; ms <= 720; ms += 60 {
				if d.detect(960, true, false) || a.fastEnd(d, true) {
					if ms != want {
						t.Errorf("%s pause=%d got %d want %d", tc.q, pause, ms, want)
					}
					break
				}
			}
			got, err := a.finish(context.Background(), "", d)
			if got != tc.q || err != nil {
				t.Fatal(got, err)
			}
		}
	}
}

func TestFragmentIsNotSubject(t *testing.T) {
	t.Setenv("VOICE_COMPLETE_END", "1")
	for _, q := range []string{"почему поют мои", "почему поют только", "почему поют эти", "почему громко поют", "почему поют маленькие", "почему трещит возле", "почему поют некоторые", "почему растут после", "почему поют даже", "почему поют каждую"} {
		d := &decoder{silero: true}
		d.detect(16000, true, true)
		a := earlyASR{done: make(chan string, 1)}
		a.done <- q
		for ms := 60; ms <= 660; ms += 60 {
			if d.detect(960, true, false) || a.fastEnd(d, true) {
				t.Errorf("cut %q at %d", q, ms)
				break
			}
		}
	}
}
