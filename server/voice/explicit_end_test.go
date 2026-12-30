package main

import (
	"context"
	"testing"
)

func TestExplicitQuestionEnd(t *testing.T) {
	for _, tc := range []struct {
		q    string
		want bool
	}{
		{"Почему небо голубое, ответь коротко", true},
		{"Зачем самолёту крылья? Ответь кратко!", true},
		{"Почему небо голубое", false},
		{"Как это сделать ответь коротко но", false},
		{"Ответь коротко", false},
		{"Почему ответь коротко", false},
		{"Не говори ответь коротко", false},
		{"Как перевести слова ответь коротко", false},
	} {
		t.Run(tc.q, func(t *testing.T) {
			t.Setenv("VOICE_EXPLICIT_END", "1")
			d := &decoder{silero: true}
			d.detect(16000, true, true)
			a := earlyASR{done: make(chan string, 1)}
			a.done <- tc.q
			for i := 0; i < 8; i++ {
				d.detect(960, true, false)
				if a.fastEnd(d, true) {
					t.Fatal("early cut")
				}
			}
			d.detect(960, true, false)
			if a.fastEnd(d, true) != tc.want {
				t.Errorf("unexpected endpoint for %q", tc.q)
			}
			if tc.want {
				got, err := a.finish(context.Background(), "", d)
				if err != nil || got != tc.q {
					t.Fatalf("lost preview %q %v", got, err)
				}
			}
		})
	}
}

func TestExplicitEndPause(t *testing.T) {
	for _, flag := range []string{"0", "1"} {
		t.Setenv("VOICE_EXPLICIT_END", flag)
		for _, pause := range []int{0, 180, 300, 420, 480} {
			d := &decoder{silero: true}
			d.detect(16000, true, true)
			a := earlyASR{done: make(chan string, 1)}
			a.done <- "почему небо голубое ответь коротко"
			if pause > 0 {
				for ms := 0; ms < pause; ms += 60 {
					if d.detect(960, true, false) || a.fastEnd(d, true) {
						t.Fatal("cut off", pause)
					}
				}
				d.detect(960, true, true)
				a.observe(context.Background(), "local", d, true)
				if a.done != nil || a.ready != nil {
					t.Fatal("stale preview")
				}
				a.done = make(chan string, 1)
				a.done <- "почему небо голубое ответь коротко"
			}
			end := 0
			for ms := 60; ms <= 720; ms += 60 {
				if d.detect(960, true, false) || a.fastEnd(d, true) {
					end = ms
					break
				}
			}
			want := 720
			if flag == "1" && pause == 0 {
				want = 540
			}
			if end != want {
				t.Fatalf("flag=%s pause=%d got %d want %d", flag, pause, end, want)
			}
		}
	}
}
