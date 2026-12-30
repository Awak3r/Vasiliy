package main

import (
	"context"
	"testing"
)

func TestAdaptivePause(t *testing.T) {
	for _, tc := range []struct {
		text         string
		auto, silero bool
		want         int
	}{
		{"Вася, сколько минут в одном часе?", true, true, 540},
		{"который час", true, true, 540},
		{"почему небо голубое", true, true, 720},
		{"сколько будет семь плюс восемь", true, true, 540},
		{"сколько минут в", true, true, 720},
		{"сколько минут в километре", true, true, 720},
		{"сколько часов в одной неделе", true, true, 540},
		{"а если", true, true, 720},
		{"который час в", true, true, 720},
		{"не запоминай который час", true, true, 720},
		{"который час", true, false, 720},
		{"который час", false, true, 0},
	} {
		d := &decoder{silero: tc.silero}
		for range 20 {
			d.detect(960, tc.auto, true)
		}
		a := earlyASR{done: make(chan string, 1)}
		a.done <- tc.text
		got := 0
		for ms := 60; ms <= 900; ms += 60 {
			if d.detect(960, tc.auto, false) || a.fastEnd(d, tc.auto) {
				got = ms
				break
			}
		}
		if got != tc.want {
			t.Errorf("%q: got %d want %d", tc.text, got, tc.want)
		}
		if tc.silero && tc.auto {
			if text, err := a.finish(context.Background(), "", d); err != nil || text != tc.text {
				t.Fatal(text, err)
			}
		}
	}
}

func TestLatePreview(t *testing.T) {
	d := &decoder{silero: true}
	d.detect(16000, true, true)
	d.detect(540*16, true, false)
	a := earlyASR{done: make(chan string, 1)}
	if a.fastEnd(d, true) {
		t.Fatal("no transcript yet")
	}
	a.done <- "который час"
	d.detect(960, true, false)
	if !a.fastEnd(d, true) {
		t.Fatal("late transcript ignored")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if text, err := a.finish(ctx, "", d); text != "" || err != context.Canceled {
		t.Fatal("released cancelled preview", text, err)
	}
}

func TestAdaptiveResumption(t *testing.T) {
	for _, pause := range []int{180, 300, 420, 480, 540, 660, 900} {
		d := &decoder{silero: true}
		for range 20 {
			d.detect(960, true, true)
		}
		a := earlyASR{done: make(chan string, 1)}
		a.done <- "скажи сколько"
		end := 0
		for ms := 60; ms <= pause; ms += 60 {
			if d.detect(960, true, false) || a.fastEnd(d, true) {
				end = ms
				break
			}
		}
		if pause == 900 {
			if end != 720 {
				t.Fatal(end)
			}
			continue
		}
		if end != 0 {
			t.Fatal("cut off", pause)
		}
		d.detect(960, true, true)
		a.observe(context.Background(), "local", d, true)
		if a.ready != nil || a.done != nil {
			t.Fatal("stale transcript", pause)
		}
		a.done = make(chan string, 1)
		a.done <- "который час"
		for range 11 {
			d.detect(960, true, false)
			if a.fastEnd(d, true) {
				t.Fatal("earlier pause ignored", pause)
			}
		}
	}
}
