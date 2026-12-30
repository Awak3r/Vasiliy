package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOneMemoryProfilePublicSummary(t *testing.T) {
	m := dialogMemory(t)
	m.summaryPath = filepath.Join(t.TempDir(), "memory-summary.json")
	addr := "127.0.0.1:18791"
	host := "vasya.awak3r.ru"
	edge := strings.Repeat("a", 64)
	h := publicPanel(host, addr, edge, panelAPI(addr, nil, nil, m.summaryPath))
	get := func(key string) (int, string) {
		t.Helper()
		r := httptest.NewRequest("GET", "https://"+host+"/api/panel/memory-status", nil)
		r.Header.Set("X-Vasiliy-Panel-Key", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if c, _ := get(""); c != 403 {
		t.Fatal(c)
	}
	if c, b := get(edge); c != 200 || !strings.Contains(b, `"available":false`) {
		t.Fatal(c, b)
	}
	if err := m.edit("hobby:шахматы", "я люблю шахматы", false); err != nil {
		t.Fatal(err)
	}
	c, b := get(edge)
	var value struct {
		Available bool
		memorySummary
	}
	if err := json.Unmarshal([]byte(b), &value); c != 200 || err != nil || !value.Available || !value.Enabled || value.Count != 1 {
		t.Fatal(c, b, err)
	}
	if strings.Contains(b, "шахматы") || strings.Contains(b, `"rules"`) {
		t.Fatal("private profile leaked")
	}
	if err := os.WriteFile(m.summaryPath, []byte(`{"enabled":true,"rules":{"x":"private"},"updated":"2026-12-30T00:00:00Z"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if c, b := get(edge); c != 200 || !strings.Contains(b, `"available":false`) || strings.Contains(b, "private") {
		t.Fatal(c, b)
	}
	if checkMemorySummaryPath(m.path, m.path) == nil {
		t.Fatal("allowed overwrite of private profile")
	}
}
