package main

import (
	"context"
	"log"
	"strings"
	"time"
)

// trial is injected exclusively by a disposable fixture runner. The live bridge
// has no switch for sending partial transcripts to the ordinary memory route.
type draftGenerator func(context.Context, string, chan<- spokenChunk)
type pendingDraft struct {
	text   string
	cancel context.CancelFunc
	chunks <-chan spokenChunk
	start  time.Time
}

func (s *session) discardTrial() {
	if s.trial != nil {
		s.trial.cancel()
		s.trial = nil
	}
}
func (s *session) previewTrial(ctx context.Context, a *earlyASR, d *decoder, auto bool) {
	if s.bridge.trial == nil {
		return
	}
	if d.quiet == 0 || d.resumed || !auto || !d.silero {
		s.discardTrial()
		return
	}
	if s.trial != nil || d.quiet < 300*16 || d.quiet >= 660*16 || d.voiced < 360*16 || d.voiced > 3500*16 || a.done == nil {
		return
	}
	if a.ready == nil {
		select {
		case t := <-a.done:
			a.ready = &t
		default:
			return
		}
	}
	text := *a.ready
	q := strings.ToLower(strings.TrimRight(strings.TrimSpace(text), ".!?"))
	q = strings.Join(strings.Fields(strings.ReplaceAll(q, ",", " ")), " ")
	if !causalClause(q) && !explicitEnd.MatchString(q) {
		return
	}
	job, cancel := context.WithTimeout(ctx, 45*time.Second)
	ch := make(chan spokenChunk, 3)
	s.trial = &pendingDraft{text, cancel, ch, time.Now().Round(0)}
	go s.bridge.trial(job, text, ch)
}
func (s *session) commitTrial(text string) <-chan spokenChunk {
	if s.trial == nil {
		return nil
	}
	if text == "" || s.trial.text != text {
		s.discardTrial()
		return nil
	}
	log.Printf("trial overlap_ms=%d", time.Now().Round(0).Sub(s.trial.start).Milliseconds())
	return s.trial.chunks
}
