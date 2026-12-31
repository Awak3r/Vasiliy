package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// This projection never carries record keys, choices, or quoted speech.
type memorySummary struct {
	Enabled bool      `json:"enabled"`
	Count   int       `json:"count"`
	Updated time.Time `json:"updated"`
}

func checkMemorySummaryPath(summary, profile string) error {
	if !filepath.IsAbs(summary) || profile != "" && filepath.Clean(profile) == filepath.Clean(summary) {
		return errors.New("memory status requires a separate absolute path")
	}
	if profile != "" {
		a, errA := os.Stat(summary)
		b, errB := os.Stat(profile)
		if errA == nil && errB == nil && os.SameFile(a, b) {
			return errors.New("memory status aliases the private profile")
		}
	}
	return nil
}

func (m *memory) publishSummary() error {
	if m.summaryPath == "" {
		return nil
	}
	return writePrivateJSON(m.summaryPath, memorySummary{Enabled: m.Enabled, Count: len(m.Rules), Updated: time.Now().UTC()})
}

func readMemorySummary(path string) (*memorySummary, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 513))
	d.DisallowUnknownFields()
	var s *memorySummary
	if err = d.Decode(&s); err != nil || s == nil || s.Count < 0 || s.Count > 1024 || s.Updated.IsZero() || d.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid memory status")
	}
	return s, nil
}

// panelMemoryRecords exposes record text to the authenticated panel owner only.
func panelMemoryRecords(addr, profile string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !panelLocal(r, addr) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		prof, err := openMemory(profile)
		if err != nil {
			_ = json.NewEncoder(w).Encode(struct {
				Available bool `json:"available"`
			}{false})
			return
		}
		records := make([]map[string]any, 0, len(prof.Rules))
		for k, v := range prof.Rules {
			records = append(records, map[string]any{"key": k, "text": v, "updated": prof.Updated[k]})
		}
		sort.Slice(records, func(i, j int) bool {
			a, _ := records[i]["updated"].(int64)
			b, _ := records[j]["updated"].(int64)
			return a > b || a == b && records[i]["key"].(string) < records[j]["key"].(string)
		})
		_ = json.NewEncoder(w).Encode(struct {
			Available bool             `json:"available"`
			Enabled   bool             `json:"enabled"`
			Records   []map[string]any `json:"records"`
		}{true, prof.Enabled, records})
	}
}

func panelMemoryStatus(addr, path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !panelLocal(r, addr) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		s, _ := readMemorySummary(path)
		_ = json.NewEncoder(w).Encode(struct {
			Available bool `json:"available"`
			*memorySummary
		}{s != nil, s})
	}
}
