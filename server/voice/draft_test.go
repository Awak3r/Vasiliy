package main

import (
	"context"
	"testing"
	"time"
)

func TestDraftIsolation(t *testing.T) {
	for _, mode := range []string{"commit", "resume", "mismatch", "abort", "manual", "unknown", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			b := &bridge{}
			started := make(chan struct{}, 1)
			done := make(chan struct{})
			s := session{bridge: b}
			var d decoder
			d.silero = true
			d.voiced = 16000
			d.quiet = 300 * 16
			text := "почему птицы поют"
			if mode == "unknown" {
				text = "почему они"
			}
			if mode != "disabled" {
				b.trial = func(ctx context.Context, q string, c chan<- spokenChunk) {
					defer close(done)
					defer close(c)
					started <- struct{}{}
					c <- spokenChunk{text: "test"}
					<-ctx.Done()
				}
			}
			a := earlyASR{done: make(chan string, 1)}
			a.done <- text
			defer s.discardTrial()
			s.previewTrial(t.Context(), &a, &d, mode != "manual")
			if mode == "disabled" || mode == "manual" || mode == "unknown" {
				if s.trial != nil {
					t.Fatal("started unsafe trial")
				}
				return
			}
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("no trial")
			}
			if s.conn != nil {
				t.Fatal("requires a live speaker")
			}
			if mode == "resume" {
				d.quiet = 0
				s.previewTrial(t.Context(), &a, &d, true)
			}
			if mode == "abort" {
				s.discardTrial()
			}
			if mode == "mismatch" {
				text += " осенью"
			}
			out := s.commitTrial(text)
			if mode == "commit" {
				if out == nil || (<-out).text != "test" {
					t.Fatal("lost draft")
				}
				s.discardTrial()
			} else if out != nil {
				t.Fatal("draft escaped")
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("leaked work")
			}
		})
	}
}
