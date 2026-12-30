package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalPreviewWindow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"text":"samples %d"}`, r.ContentLength/2)
	}))
	defer srv.Close()
	for _, tc := range []struct {
		flag    string
		resumed bool
		start   int
	}{{"0", false, 360}, {"1", true, 360}, {"1", false, 180}} {
		t.Setenv("VOICE_EARLY_PREVIEW", tc.flag)
		d := &decoder{silero: true}
		d.voiced = 16000
		d.resumed = tc.resumed
		d.samples = make([]int16, 16000)
		var a earlyASR
		defer a.clear()
		for ms := 60; ms <= tc.start; ms += 60 {
			d.quiet = ms * 16
			a.observe(t.Context(), srv.URL, d, true)
			if (a.done != nil) != (ms == tc.start) || a.fastEnd(d, true) {
				t.Fatalf("wrong preview or endpoint at %d ms: %+v", ms, tc)
			}
		}
		d.detect(960, true, true)
		a.observe(t.Context(), srv.URL, d, true)
		if a.done != nil || a.ready != nil {
			t.Fatal("stale draft")
		}
		d.samples = make([]int16, 32000)
		d.quiet = 360 * 16
		a.observe(t.Context(), srv.URL, d, true)
		d.quiet = 720 * 16
		if got, err := a.finish(t.Context(), srv.URL, d); err != nil || got != "samples 32000" {
			t.Fatal(got, err)
		}
	}
}

func TestCompletePreviewResume(t *testing.T) {
	t.Setenv("VOICE_EARLY_PREVIEW", "1")
	t.Setenv("VOICE_COMPLETE_END", "1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"text":"почему птицы поют"}`)
	}))
	defer srv.Close()
	d := &decoder{silero: true}
	d.voiced = 24000
	d.samples = make([]int16, d.voiced)
	var a earlyASR
	defer a.clear()
	d.quiet = 960
	a.observe(t.Context(), srv.URL, d, true)
	if a.done != nil {
		t.Fatal("preview too early")
	}
	d.quiet = 1920
	a.observe(t.Context(), srv.URL, d, true)
	if a.done == nil {
		t.Fatal("no preview after 120 ms")
	}
	d.detect(960, true, true)
	a.observe(t.Context(), srv.URL, d, true)
	if a.done != nil || !d.resumed {
		t.Fatal("resumption not guarded")
	}
	d.quiet = 1920
	a.observe(t.Context(), srv.URL, d, true)
	if a.done != nil {
		t.Fatal("duplicate early work")
	}
}

func TestLongUtteranceFirstQuietFrame(t *testing.T) {
	t.Setenv("VOICE_EARLY_PREVIEW", "1")
	t.Setenv("VOICE_COMPLETE_END", "1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"text":"почему птицы поют"}`)
	}))
	defer srv.Close()
	d := &decoder{silero: true}
	d.voiced = 1800 * 16
	d.samples = make([]int16, d.voiced)
	var a earlyASR
	defer a.clear()
	d.quiet = 960
	a.observe(t.Context(), srv.URL, d, true)
	if a.done == nil || a.fastEnd(d, true) {
		t.Fatal("expected local preview only")
	}
	d.detect(960, true, true)
	a.observe(t.Context(), srv.URL, d, true)
	if a.done != nil || !d.resumed {
		t.Fatal("stale preview")
	}
}
