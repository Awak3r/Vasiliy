package main

import (
	"context"
	"time"
)

const (
	gigaAMEndpoint      = "http://127.0.0.1:8793/transcribe"
	shortFrameSamples   = 960   // 60 ms at 16 kHz
	shortPreviewSamples = 11520 // 720 ms of consecutive silence
	shortCommitSamples  = 19200 // 1200 ms of consecutive silence
)

// Owned by the current decoder. No preview survives a capture or gets reused
// by ordinary recognition. enabled is latched off on invalid evidence.
type shortEndpointState struct {
	enabled   bool
	positives int
	preview   earlyASR
	expires   time.Time
}

func (s *shortEndpointState) retire() {
	s.enabled = false
	s.preview.clear()
}

func (s *shortEndpointState) sileroFrame(n int, active, afterQuiet bool) {
	if !s.enabled {
		return
	}
	if n != shortFrameSamples || (active && (s.positives >= 2 || s.positives == 1 && afterQuiet)) {
		s.retire()
		return
	}
	if active {
		s.positives++
	}
}

func (s *shortEndpointState) observe(ctx context.Context, d *decoder) string {
	if !s.enabled || s.positives != 2 || d.voiced != 2*shortFrameSamples {
		return ""
	}
	switch d.quiet {
	case shortPreviewSamples:
		if s.preview.done == nil {
			s.expires = time.Now().Add(1200 * time.Millisecond)
			s.preview.start(ctx, gigaAMEndpoint, d.samples, 480*time.Millisecond, true)
		}
	case shortCommitSamples:
		// Never wait for speculation at the commit boundary. The one-shot
		// channel is tied to these exact two Silero frames and this capture.
		defer s.retire()
		select {
		case text := <-s.preview.done:
			if text == "стоп" && ctx.Err() == nil && time.Now().Before(s.expires) {
				return text
			}
		default:
		}
	}
	return ""
}
