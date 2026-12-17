package main

import (
	"context"
	"log"
	"time"
)

// A trace is confined to one synchronous, admitted HTTP turn. It contains no
// request data. All points come from this process's monotonic clock.
type turnLatency struct {
	entry, dispatch, appReady, threadReady, turnAccepted time.Time
	firstValidated, firstOutput, backendDone             time.Time
	path, transport, outcome                             string
	fallback                                             bool
}

type turnLatencyKey struct{}

func latencyFrom(ctx context.Context) *turnLatency {
	trace, _ := ctx.Value(turnLatencyKey{}).(*turnLatency)
	return trace
}

func (l *turnLatency) output() {
	if l != nil && l.firstOutput.IsZero() {
		l.firstOutput = time.Now()
	}
}

func (l *turnLatency) success() {
	if l != nil {
		l.outcome = "ok"
		if l.fallback {
			l.outcome = "fallback"
		}
	}
}

func (l *turnLatency) finish() {
	us := func(at time.Time) int64 {
		if at.IsZero() {
			return -1
		}
		return at.Sub(l.entry).Microseconds()
	}
	log.Printf("robot_latency service=robot path=%s transport=%s outcome=%s dispatch_us=%d app_ready_us=%d thread_ready_us=%d turn_accepted_us=%d first_validated_us=%d first_output_us=%d backend_done_us=%d total_us=%d",
		l.path, l.transport, l.outcome, us(l.dispatch), us(l.appReady), us(l.threadReady), us(l.turnAccepted),
		us(l.firstValidated), us(l.firstOutput), us(l.backendDone), us(time.Now()))
}
