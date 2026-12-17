package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

type voiceStage uint8

const (
	voiceLastSpeech voiceStage = iota
	voiceCaptureEnd
	voiceASRRequest
	voiceASRResponse
	voiceASRReady
	voiceBackendRequest
	voiceFirstSentence
	voiceFirstTTSReady
	voiceFirstWrite
	voiceFirstUsefulWrite
	voiceLastWrite
	voiceStageCount
)

type voiceTraceMode string

const (
	voiceASRNone            voiceTraceMode = "none"
	voiceASRDirect          voiceTraceMode = "direct"
	voiceASRVosk            voiceTraceMode = "vosk"
	voiceASRFinal           voiceTraceMode = "final"
	voiceASRPreview         voiceTraceMode = "preview"
	voiceASRPreviewFallback voiceTraceMode = "preview_fallback"
	voiceASRPreviewWait     voiceTraceMode = "preview_cancelled"
	voiceASRShort           voiceTraceMode = "short"
)

type voiceTraceOutcome string

const (
	voiceComplete     voiceTraceOutcome = "complete"
	voiceAborted      voiceTraceOutcome = "aborted"
	voiceReplaced     voiceTraceOutcome = "replaced"
	voiceCancelled    voiceTraceOutcome = "cancelled"
	voiceDisconnected voiceTraceOutcome = "disconnected"
	voiceFailed       voiceTraceOutcome = "error"
)

func voiceFailure(ctx context.Context, err error) voiceTraceOutcome {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return voiceCancelled
	}
	return voiceFailed
}

type voiceTraceBackend string

const (
	voiceBackendNone    voiceTraceBackend = "none"
	voiceBackendPending voiceTraceBackend = "pending"
	voiceBackendOK      voiceTraceBackend = "ok"
	voiceBackendError   voiceTraceBackend = "error"
)

// Times are server-observed, with the monotonic clock included in time.Now.
// Stages from the synthesis goroutine are synchronized with the session. If
// playback aborts, late workers cannot change the already emitted summary.
type voiceTurnTrace struct {
	mu      sync.Mutex
	start   time.Time
	at      [voiceStageCount]time.Time
	asr     voiceTraceMode
	backend voiceTraceBackend
	emitted bool
	now     func() time.Time
}

func newVoiceTurnTrace(enabled bool) *voiceTurnTrace {
	if !enabled {
		return nil
	}
	return &voiceTurnTrace{start: time.Now(), now: time.Now, asr: voiceASRNone, backend: voiceBackendNone}
}

func (t *voiceTurnTrace) mark(stage voiceStage) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.emitted && (t.at[stage].IsZero() || stage == voiceLastSpeech) {
		t.at[stage] = t.now()
	}
}

func (t *voiceTurnTrace) setASR(mode voiceTraceMode) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.emitted {
		t.asr = mode
	}
}

func (t *voiceTurnTrace) setBackend(state voiceTraceBackend) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.emitted {
		t.backend = state
	}
}

func (t *voiceTurnTrace) write(useful bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.emitted {
		return
	}
	now := t.now()
	if t.at[voiceFirstWrite].IsZero() {
		t.at[voiceFirstWrite] = now
	}
	if useful && t.at[voiceFirstUsefulWrite].IsZero() {
		t.at[voiceFirstUsefulWrite] = now
	}
	t.at[voiceLastWrite] = now
}

func voiceMillis(start, end time.Time) int64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return -1
	}
	return end.Sub(start).Milliseconds()
}

func (t *voiceTurnTrace) summary(outcome voiceTraceOutcome) string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.emitted {
		return ""
	}
	t.emitted = true
	ms := func(from, to voiceStage) int64 { return voiceMillis(t.at[from], t.at[to]) }
	return fmt.Sprintf("voice_latency outcome=%s asr=%s backend=%s last_speech_to_capture_ms=%d asr_after_capture_ms=%d asr_request_ms=%d backend_to_first_sentence_ms=%d first_sentence_to_tts_ready_ms=%d tts_ready_to_first_useful_write_ms=%d last_speech_to_first_write_ms=%d last_speech_to_first_useful_write_ms=%d opus_write_span_ms=%d turn_ms=%d",
		outcome, t.asr, t.backend, ms(voiceLastSpeech, voiceCaptureEnd), ms(voiceCaptureEnd, voiceASRReady), ms(voiceASRRequest, voiceASRResponse), ms(voiceBackendRequest, voiceFirstSentence), ms(voiceFirstSentence, voiceFirstTTSReady), ms(voiceFirstTTSReady, voiceFirstUsefulWrite), ms(voiceLastSpeech, voiceFirstWrite), ms(voiceLastSpeech, voiceFirstUsefulWrite), ms(voiceFirstWrite, voiceLastWrite), voiceMillis(t.start, t.now()))
}

func (t *voiceTurnTrace) emit(outcome voiceTraceOutcome) {
	if line := t.summary(outcome); line != "" {
		log.Print(line)
	}
}

// The web route emits this fixed holding sentence before search. It is spoken
// normally, but it is not a first usable answer for the trace. Local fallback
// prompts also do not count (they never go through the backend callback).
func usefulBackendSpeech(text, mood string) bool {
	return !(mood == "thinking" && strings.EqualFold(strings.TrimSpace(text), "Сейчас посмотрю."))
}
