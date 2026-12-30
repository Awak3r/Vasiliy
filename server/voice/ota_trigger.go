package main

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

const (
	otaTriggerMargin   = 8 * time.Minute  // Bootstrap still requires more than six.
	otaTriggerRetry    = 12 * time.Second // Two normal standby polls.
	otaTriggerBootWait = 90 * time.Second
	otaTriggerMaxAcks  = 2 // Bound device restarts if no matching bootstrap follows.
)

// One state machine per loaded release. A local ticket binds ACKs to the
// standby connection that received the corresponding command.
type otaTrigger struct {
	mu      sync.Mutex
	ticket  uint64
	next    time.Time
	acks    int
	pending bool
}

func (o *otaRelease) triggerReady(now time.Time) bool {
	return o != nil && !o.closed.Load() && !o.offered.Load() && o.deadline.Sub(now) > otaTriggerMargin
}

func (b *bridge) reserveOtaTrigger(now time.Time) uint64 {
	s := &b.otaTrigger
	s.mu.Lock()
	defer s.mu.Unlock()
	if !b.ota.triggerReady(now) || now.Before(s.next) || s.acks >= otaTriggerMaxAcks {
		return 0
	}
	s.ticket++
	s.pending = true
	s.next = now.Add(otaTriggerRetry)
	return s.ticket
}

func (b *bridge) acknowledgeOtaTrigger(ticket uint64, now time.Time) bool {
	s := &b.otaTrigger
	s.mu.Lock()
	defer s.mu.Unlock()
	if ticket == 0 || ticket != s.ticket || !s.pending || !b.ota.triggerReady(now) || !now.Before(s.next) {
		return false
	}
	s.pending = false
	s.acks++
	s.next = now.Add(otaTriggerBootWait)
	return true
}

// The FX gateway has no /internal routes. This is observation only, never
// a command to restart the board. A wire ACK is not a successful boot.
func (b *bridge) otaStatusServe(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	type status struct {
		Phase        string     `json:"phase"`
		From         string     `json:"from,omitempty"`
		To           string     `json:"to,omitempty"`
		Deadline     *time.Time `json:"deadline,omitempty"`
		Attempts     uint64     `json:"trigger_attempts"`
		Acknowledged int        `json:"trigger_acks"`
		VoiceActive  bool       `json:"voice_active"`
		Intercom     string     `json:"intercom_state"`
	}
	now := time.Now()
	result := status{Phase: "inactive", VoiceActive: len(b.active) != 0, Intercom: b.intercom.status(now).State}
	if o := b.ota; o != nil {
		result.From, result.To, result.Deadline = o.from, o.to, &o.deadline
		b.otaTrigger.mu.Lock()
		result.Attempts, result.Acknowledged = b.otaTrigger.ticket, b.otaTrigger.acks
		b.otaTrigger.mu.Unlock()
		switch {
		case o.closed.Load():
			result.Phase = "boot_confirmed"
		case !now.Before(o.deadline):
			result.Phase = "expired"
		case o.offered.Load():
			result.Phase = "offered"
		case o.triggerReady(now):
			result.Phase = "armed"
		default:
			result.Phase = "cutoff"
		}
	}
	_ = json.NewEncoder(w).Encode(result)
}
