package main

import (
	"context"
	"testing"
	"time"
)

func TestShortEndpointCandidate(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		n                         int
		events                    []bool
		transcript                string
		pending, stale, cancelled bool
		want                      string
	}{
		{name: "exact allowed", n: 960, events: []bool{true, true}, transcript: "стоп", want: "стоп"},
		{name: "one voiced frame", n: 960, events: []bool{true}, transcript: "стоп"},
		{name: "speech resumed", n: 960, events: []bool{true, true, false, true}, transcript: "стоп"},
		{name: "split positives", n: 960, events: []bool{true, false, true}, transcript: "стоп"},
		{name: "wrong transport duration", n: 1920, events: []bool{true}, transcript: "стоп"},
		{name: "no positive Silero frames", n: 960, events: []bool{false, false}, transcript: "стоп"},
		{name: "unexpected response", n: 960, events: []bool{true, true}, transcript: "другое"},
		{name: "failure or empty", n: 960, events: []bool{true, true}},
		{name: "preview still pending", n: 960, events: []bool{true, true}, pending: true},
		{name: "preview stale on stalled transport", n: 960, events: []bool{true, true}, transcript: "стоп", stale: true},
		{name: "cancelled session", n: 960, events: []bool{true, true}, transcript: "стоп", cancelled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancelled {
				cancel()
			}
			d := decoder{short: shortEndpointState{enabled: true}}
			for _, active := range tc.events {
				d.short.sileroFrame(tc.n, active, d.quiet != 0)
				d.detect(tc.n, true, active)
			}
			d.quiet = shortCommitSamples - shortFrameSamples
			if d.short.enabled && d.short.positives == 2 {
				d.short.preview.done = make(chan string, 1)
				if !tc.pending {
					d.short.preview.done <- tc.transcript
				}
				d.short.expires = time.Now().Add(time.Minute)
				if tc.stale {
					d.short.expires = time.Now().Add(-time.Minute)
				}
			}
			if got := d.short.observe(ctx, &d); got != "" {
				t.Fatalf("premature endpoint %q", got)
			}
			d.quiet = shortCommitSamples
			if got := d.short.observe(ctx, &d); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			d.quiet += shortFrameSamples
			if got := d.short.observe(ctx, &d); got != "" {
				t.Fatalf("duplicate endpoint %q", got)
			}
			if d.short.preview.done != nil {
				t.Fatal("preview leaked")
			}
		})
	}
}
