package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type wakeSnapshot struct {
	LastSeen        time.Time `json:"last_seen"`
	Candidates      uint32    `json:"candidates"`
	Requests        uint32    `json:"requests"`
	Hits            uint32    `json:"hits"`
	Misses          uint32    `json:"misses"`
	Errors          uint32    `json:"errors"`
	HitApplied      uint32    `json:"hit_applied"`
	HitDropped      uint32    `json:"hit_dropped"`
	Reasoned        bool      `json:"reasoned"`
	DroppedEpoch    uint32    `json:"dropped_epoch"`
	DroppedExpired  uint32    `json:"dropped_expired"`
	DroppedState    uint32    `json:"dropped_state"`
	DroppedPlayback uint32    `json:"dropped_playback"`
	LastDropAgeMS   uint32    `json:"last_drop_age_ms"`
	TimedHit        bool      `json:"timed_hit"`
	HitPrepMS       uint32    `json:"hit_prep_ms"`
	HitOpenMS       uint32    `json:"hit_open_ms"`
	HitHeadersMS    uint32    `json:"hit_headers_ms"`
	HitBodyAuthMS   uint32    `json:"hit_body_auth_ms"`
	HitDispatchMS   uint32    `json:"hit_dispatch_ms"`
	HitASRMS        uint32    `json:"hit_asr_ms"`
	HitGateMS       uint32    `json:"hit_gate_ms"`
	HitViaStandby   bool      `json:"hit_via_standby"`
}

type wakeDiagnostics struct {
	mu          sync.Mutex
	latest      wakeSnapshot
	history     [32]wakeSnapshot
	count, next int
}

func (d *wakeDiagnostics) record(frame string, now time.Time) {
	if len(frame) > 239 || !strings.HasPrefix(frame, "watch d1 ") {
		return
	}
	fields := strings.Split(frame[len("watch d1 "):], " ")
	var v [21]uint32
	if len(fields) != 7 && len(fields) != 12 && len(fields) != 20 && len(fields) != len(v) {
		return
	}
	for i, f := range fields {
		n, err := strconv.ParseUint(f, 10, 32)
		if err != nil {
			return
		}
		v[i] = uint32(n)
	}
	s := wakeSnapshot{LastSeen: now.UTC(), Candidates: v[0], Requests: v[1], Hits: v[2], Misses: v[3], Errors: v[4], HitApplied: v[5], HitDropped: v[6], Reasoned: len(fields) >= 12, DroppedEpoch: v[7], DroppedExpired: v[8], DroppedState: v[9], DroppedPlayback: v[10], LastDropAgeMS: v[11],
		TimedHit: len(fields) >= 20 && v[12] == 1, HitPrepMS: v[13], HitOpenMS: v[14], HitHeadersMS: v[15], HitBodyAuthMS: v[16], HitDispatchMS: v[17], HitASRMS: v[18], HitGateMS: v[19], HitViaStandby: v[20] == 1}
	d.mu.Lock()
	defer d.mu.Unlock()
	prev := d.latest
	prev.LastSeen = s.LastSeen
	if d.count == 0 || s != prev {
		d.history[d.next] = s
		d.next = (d.next + 1) % len(d.history)
		if d.count < len(d.history) {
			d.count++
		}
	}
	d.latest = s
}

func (d *wakeDiagnostics) serve(w http.ResponseWriter, _ *http.Request) {
	// The bridge binds to loopback; the FX gate does not expose this route.
	d.mu.Lock()
	latest := d.latest
	history := make([]wakeSnapshot, 0, d.count)
	for i := 0; i < d.count; i++ {
		history = append(history, d.history[(d.next-d.count+i+len(d.history))%len(d.history)])
	}
	d.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if latest.LastSeen.IsZero() {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_ = json.NewEncoder(w).Encode(struct {
		wakeSnapshot
		History []wakeSnapshot `json:"history"`
	}{latest, history})
}
