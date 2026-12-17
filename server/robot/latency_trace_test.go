package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func captureLatencyLog(t *testing.T) func() []string {
	t.Helper()
	var buf bytes.Buffer
	original := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(original) })
	return func() []string {
		var traces []string
		for _, line := range strings.Split(buf.String(), "\n") {
			if _, rest, ok := strings.Cut(line, "robot_latency "); ok {
				traces = append(traces, rest)
			}
		}
		buf.Reset()
		return traces
	}
}

func latencyRequest(t *testing.T, h http.Handler, question string) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"text": question})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/v1/turn", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer fixture-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("got HTTP %d, body: %s", w.Code, w.Body)
	}
	return w.Body.String()
}

func parseLatencyTrace(t *testing.T, traces []string, path, transport, outcome string) map[string]int64 {
	t.Helper()
	if len(traces) != 1 {
		t.Fatalf("expected one latency trace, got %v", traces)
	}
	fields := strings.Fields(traces[0])
	prefix := []string{"service=robot", "path=" + path, "transport=" + transport, "outcome=" + outcome}
	keys := []string{"dispatch_us", "app_ready_us", "thread_ready_us", "turn_accepted_us", "first_validated_us", "first_output_us", "backend_done_us", "total_us"}
	if len(fields) != len(prefix)+len(keys) {
		t.Fatalf("unexpected trace shape: %s", traces[0])
	}
	for i, token := range prefix {
		if fields[i] != token {
			t.Fatalf("unexpected trace enum: %s", traces[0])
		}
	}
	got := make(map[string]int64)
	for i, key := range keys {
		k, value, _ := strings.Cut(fields[i+len(prefix)], "=")
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || k != key || n < -1 {
			t.Fatalf("unexpected trace field: %s", traces[0])
		}
		got[k] = n
	}
	return got
}

func assertLatencyOrder(t *testing.T, fields map[string]int64, stages ...string) {
	t.Helper()
	var last int64
	for _, stage := range stages {
		if fields[stage] < last {
			t.Fatalf("stage not present or out of order: %s in %v", stage, fields)
		}
		last = fields[stage]
	}
}

func TestTurnLatencyOptIn(t *testing.T) {
	logs := captureLatencyLog(t)
	var expectedBody string
	for _, enabled := range []string{"", "true", "0", "1"} {
		t.Setenv("VOICE_LATENCY_TRACE", enabled)
		h := routes("fixture-token", withSearch(&codexClient{}))
		body := latencyRequest(t, h, "Вась, сколько минут в одном часе?")
		if expectedBody == "" {
			expectedBody = body
		}
		if body != expectedBody || !strings.Contains(body, "60 минут") {
			t.Fatalf("trace affected the reply: %s", body)
		}
		traces := logs()
		if enabled != "1" {
			if len(traces) != 0 {
				t.Fatalf("flag value %q unexpectedly logged %s", enabled, traces[0])
			}
			continue
		}
		fields := parseLatencyTrace(t, traces, "fast_fact", "none", "ok")
		assertLatencyOrder(t, fields, "dispatch_us", "backend_done_us", "first_validated_us", "first_output_us", "total_us")
		for _, key := range []string{"app_ready_us", "thread_ready_us", "turn_accepted_us"} {
			if fields[key] != -1 {
				t.Fatalf("fact used unexpected Codex stage %s", key)
			}
		}
	}
}

func TestTurnLatencyCodexFixture(t *testing.T) {
	logs := captureLatencyLog(t)
	t.Setenv("VOICE_LATENCY_TRACE", "1")
	c := &codexClient{work: installLatencyFixture(t)}
	t.Cleanup(c.close)
	h := routes("fixture-token", withSearch(c))
	for _, transport := range []string{"cold", "warm"} {
		body := latencyRequest(t, h, "Тестовый вопрос для стенда.")
		if !strings.Contains(body, "Это эхо.") || !strings.Contains(body, `"type":"done"`) {
			t.Fatalf("invalid fixture response: %s", body)
		}
		fields := parseLatencyTrace(t, logs(), "chat", transport, "ok")
		assertLatencyOrder(t, fields, "dispatch_us", "app_ready_us", "thread_ready_us", "turn_accepted_us", "first_validated_us", "first_output_us", "backend_done_us", "total_us")
	}
}

func TestTurnLatencySilentOnInvalidRequestAndSummarizesBackendError(t *testing.T) {
	logs := captureLatencyLog(t)
	t.Setenv("VOICE_LATENCY_TRACE", "1")
	h := routes("fixture-token", func(_ context.Context, _ string, _ bool, _ func(string) error) error {
		return errors.New("private fixture error")
	})
	req := httptest.NewRequest("POST", "/v1/turn", strings.NewReader("{}"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 401 || len(logs()) != 0 {
		t.Fatalf("invalid request produced a trace: HTTP %d", w.Code)
	}
	if body := latencyRequest(t, h, "Тестовый вопрос для стенда."); !strings.Contains(body, `"type":"error"`) {
		t.Fatalf("missing error response: %s", body)
	}
	fields := parseLatencyTrace(t, logs(), "text", "none", "error")
	assertLatencyOrder(t, fields, "dispatch_us", "total_us")
	if fields["first_validated_us"] != -1 || fields["first_output_us"] != -1 {
		t.Fatalf("failed reply has a first-text point: %v", fields)
	}
}
