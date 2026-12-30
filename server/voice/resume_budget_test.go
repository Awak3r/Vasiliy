package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestResumedPreviewBudget(t *testing.T) {
	t.Setenv("VOICE_RESUME_PREVIEW", "1")
	t.Setenv("VOICE_EARLY_PREVIEW", "1")
	t.Setenv("VOICE_COMPLETE_END", "1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"text":"почему птицы поют"}`)
	}))
	defer srv.Close()
	d := &decoder{silero: true}
	d.samples = make([]int16, 48000)
	d.detect(16000, true, true)
	var a earlyASR
	defer a.clear()
	step := func(n int, on bool) { d.detect(n*16, true, on); a.observe(t.Context(), srv.URL, d, true) }
	step(120, false)
	if a.done == nil {
		t.Fatal("missing initial preview")
	}
	step(60, true)
	step(180, false)
	if a.done != nil {
		t.Fatal("queued another decode too soon")
	}
	step(1200, true)
	step(120, false)
	if a.done != nil {
		t.Fatal("expected 180ms guard")
	}
	step(60, false)
	if a.done == nil {
		t.Fatal("long continuation still pays 360ms")
	}
	select {
	case s := <-a.done:
		a.done <- s
	case <-time.After(2 * time.Second):
		t.Fatal("not ready")
	}
	step(360, false)
	if a.fastEnd(d, true) {
		t.Fatal("interrupted a resumed turn")
	}
	step(1500, true)
	step(180, false)
	if a.done != nil {
		t.Fatal("more than one accelerated retry")
	}
	step(180, false)
	if a.done == nil {
		t.Fatal("missing normal retry")
	}
}
