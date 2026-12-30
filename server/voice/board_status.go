package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type boardSnapshot struct {
	LastSeen  *time.Time `json:"last_seen"`
	Firmware  string     `json:"firmware,omitempty"`
	Connected bool       `json:"connected"`
	Event     string     `json:"event,omitempty"`
}

type boardTelemetry struct {
	mu        sync.Mutex
	value     boardSnapshot
	file, key string
}

var boardVersion = regexp.MustCompile(`^quandong-s3-dev/([0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}(?:[-+][A-Za-z0-9.-]{1,18})?)$`)
var boardClient = regexp.MustCompile(`^[A-Za-z0-9-]{16,64}$`)
var statusKey = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (b *boardTelemetry) load(path, key string) {
	if !statusKey.MatchString(key) {
		return
	}
	b.file, b.key = path, key
	if b.file == "" {
		return
	}
	f, err := os.Open(b.file)
	if err != nil {
		return
	}
	defer f.Close()
	var saved boardSnapshot
	if err = json.NewDecoder(io.LimitReader(f, 4096)).Decode(&saved); err == nil {
		saved.Connected = false
		b.value = saved
	}
}

func (b *boardTelemetry) read() boardSnapshot { b.mu.Lock(); defer b.mu.Unlock(); return b.value }

// A valid authenticated standby poll confirms contact, not a new boot or an
// open conversation. Keep frequent poll updates in RAM, not on the phone disk.
func (b *boardTelemetry) standbyContact() {
	if b.key == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.value.Firmware == "" {
		return
	}
	now := time.Now().UTC()
	b.value.LastSeen = &now
}

func (b *boardTelemetry) update(event, version string) {
	if b.key == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now().UTC()
	b.value.LastSeen = &now
	b.value.Event = event
	if version != "" {
		b.value.Firmware = version
	}
	switch event {
	case "voice_open":
		b.value.Connected = true
	case "voice_closed":
		b.value.Connected = false
	}
	if b.file != "" {
		if err := b.write(); err != nil {
			log.Print("voice: could not persist board status")
		}
	}
}

func (b *boardTelemetry) write() error {
	f, err := os.CreateTemp(filepath.Dir(b.file), ".board-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	data := b.value
	data.Connected = false
	err = json.NewEncoder(f).Encode(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), b.file)
}

func (b *boardTelemetry) bootstrap(userAgent string) {
	if m := boardVersion.FindStringSubmatch(strings.TrimSpace(userAgent)); m != nil {
		b.update("bootstrap", m[1])
	}
}

func (b *boardTelemetry) serve(w http.ResponseWriter, r *http.Request) {
	if b.key == "" || !eq(r.Header.Get("Authorization"), "Bearer "+b.key) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(b.read())
}
