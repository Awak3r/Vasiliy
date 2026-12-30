package main

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"
)

// Owns the dialogue client. Maintenance never submits turn/start, touches
// an active dialogue or retries a user request. A failed warm is only logged.
type residentCodex struct {
	mu     sync.Mutex
	client *codexClient
}

func (r *residentCodex) wrap(next talk) talk {
	return func(ctx context.Context, s string, reset bool, emit func(string) error) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		r.client.reapBrokenTransport()
		return next(ctx, s, reset, emit)
	}
}
func (r *residentCodex) idle(ctx context.Context) {
	if !r.mu.TryLock() {
		return
	}
	c := r.client
	c.reapBrokenTransport()
	if c.thread != "" && c.turns < 24 {
		r.mu.Unlock()
		return
	}
	initialWire, initialThread, initialTurns := c.w, c.thread, c.turns
	candidate := &codexClient{work: c.work, model: c.model, personalityPath: c.personalityPath, instruction: c.instruction, preferences: c.preferences, compact: c.compact}
	r.mu.Unlock()
	defer candidate.close()
	started := time.Now()
	err := candidate.warmResident(ctx)
	if err != nil || !r.mu.TryLock() {
		log.Printf("codex resident prepare elapsed=%v ok=false", time.Since(started))
		return
	}
	defer r.mu.Unlock()
	if c.w != initialWire || c.thread != initialThread || c.turns != initialTurns {
		return
	}
	c.close()
	c.cmd, c.stop, c.w, c.readerDone = candidate.cmd, candidate.stop, candidate.w, candidate.readerDone
	c.thread, c.turns, c.loadedPreferences, c.loadedPersonality = candidate.thread, 0, candidate.loadedPreferences, candidate.loadedPersonality
	candidate.cmd = nil // dialogue client now owns the process and its channels
	log.Printf("codex resident prepare elapsed=%v ok=true", time.Since(started))
}
func (r *residentCodex) serve(ctx context.Context) {
	ticks := time.NewTicker(15 * time.Second)
	defer ticks.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks.C:
			bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
			r.idle(bounded)
			cancel()
		}
	}
}
func (c *codexClient) reapBrokenTransport() {
	if c.readerDone != nil {
		select {
		case <-c.readerDone:
			c.close()
		default:
		}
	}
}
func (c *codexClient) warmResident(ctx context.Context) error {
	if c.turns >= 24 {
		c.resetThread(ctx)
	}
	if err := c.warm(ctx); err != nil {
		return err
	}
	prefs, personality := c.dialogueSettings()
	if err := c.ensureThread(ctx, prefs, personality, false); err != nil {
		c.close()
		return err
	}
	return nil
}

// Replace the repeated prose prefix in dated records with [date, text].
// All keys, quote text, dates and cross-references survive the projection.
func compactPreferences(prefs string) string {
	if prefs == "" {
		return ""
	}
	var source map[string]string
	if json.Unmarshal([]byte(prefs), &source) != nil {
		return prefs
	}
	out := make(map[string]any, len(source))
	for k, v := range source {
		out[k] = v
		kind, _, _ := strings.Cut(k, ":")
		switch kind {
		case "event", "story", "plan", "asked", "project":
			if date, text, ok := strings.Cut(strings.TrimPrefix(v, "Записано "), ": "); ok && strings.HasPrefix(v, "Записано ") {
				if _, err := time.Parse(time.DateOnly, date); err == nil {
					out[k] = [2]string{date, text}
				}
			}
		}
	}
	data, _ := json.Marshal(out)
	return string(data)
}
