package main

import (
	"bytes"
	"io"
	"log"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestVoiceLatencyTraceStageDurations(t *testing.T) {
	start := time.Now()
	now := start
	trace := &voiceTurnTrace{start: start, now: func() time.Time { return now }, asr: voiceASRNone, backend: voiceBackendNone}
	tick := func(ms int) { now = start.Add(time.Duration(ms) * time.Millisecond) }
	mark := func(ms int, stage voiceStage) { tick(ms); trace.mark(stage) }
	mark(50, voiceLastSpeech)
	mark(100, voiceLastSpeech) // later classifier observation replaces the previous one
	mark(820, voiceCaptureEnd)
	trace.setASR(voiceASRPreview)
	mark(845, voiceASRReady)
	trace.setBackend(voiceBackendPending)
	mark(856, voiceBackendRequest)
	tick(900)
	trace.write(false) // holding packet; do not count as useful
	mark(960, voiceFirstSentence)
	mark(1010, voiceFirstTTSReady)
	tick(1050)
	trace.write(true)
	tick(1110)
	trace.write(true)
	tick(1350)
	trace.setBackend(voiceBackendOK)
	got := trace.summary(voiceComplete)
	want := "voice_latency outcome=complete asr=preview backend=ok last_speech_to_capture_ms=720 asr_after_capture_ms=25 asr_request_ms=-1 backend_to_first_sentence_ms=104 first_sentence_to_tts_ready_ms=50 tts_ready_to_first_useful_write_ms=40 last_speech_to_first_write_ms=800 last_speech_to_first_useful_write_ms=950 opus_write_span_ms=210 turn_ms=1350"
	if got != want {
		t.Fatalf("trace:\n%s\nwant:\n%s", got, want)
	}
	if got := trace.summary(voiceAborted); got != "" {
		t.Fatalf("duplicate: %s", got)
	}
	if usefulBackendSpeech(" Сейчас посмотрю. ", "thinking") || !usefulBackendSpeech("Нашёл ответ.", "neutral") {
		t.Fatal("holding reply classification")
	}
}

type traceLogCapture struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *traceLogCapture) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *traceLogCapture) traces() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range strings.Split(l.b.String(), "\n") {
		if i := strings.Index(line, "voice_latency "); i >= 0 {
			out = append(out, line[i:])
		}
	}
	return out
}

func TestVoiceLatencyTraceLoopback(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires local ffmpeg")
	}
	for _, tc := range []struct{ enabled, abort bool }{{false, false}, {true, false}, {true, true}} {
		name := "default_off"
		if tc.enabled {
			name = "completed"
		}
		if tc.abort {
			name = "aborted"
		}
		t.Run(name, func(t *testing.T) {
			capture := new(traceLogCapture)
			old := log.Writer()
			log.SetOutput(io.MultiWriter(old, capture))
			t.Cleanup(func() { log.SetOutput(old) })
			conn, _, _ := offlineVoiceServerTracing(t, false, false, tc.enabled)
			cmd := "stop"
			if tc.abort {
				cmd = ""
			}
			if result := offlineSend(conn, offlinePackets(t, 0), "manual", cmd, false); result.err != nil {
				t.Fatal(result.err)
			}
			if tc.abort {
				if err := conn.WriteJSON(map[string]string{"type": "abort"}); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := offlineRead(conn, false); err != nil {
					t.Fatal(err)
				}
			}
			deadline := time.Now().Add(2 * time.Second)
			var lines []string
			for {
				lines = capture.traces()
				if !tc.enabled || len(lines) > 0 || time.Now().After(deadline) {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if !tc.enabled {
				if len(lines) != 0 {
					t.Fatalf("opt-out emitted %v", lines)
				}
				return
			}
			if len(lines) != 1 {
				t.Fatalf("expected one line, got %v", lines)
			}
			got := map[string]string{}
			for _, field := range strings.Fields(lines[0])[1:] {
				k, v, ok := strings.Cut(field, "=")
				if !ok || k == "" || v == "" {
					t.Fatalf("invalid field %q", field)
				}
				got[k] = v
			}
			if len(got) != 13 {
				t.Fatalf("unexpected trace fields: %v", got)
			}
			if strings.Contains(lines[0], offlineReply) || strings.Contains(lines[0], offlineTranscript) || strings.Contains(lines[0], "offline-token") || strings.Contains(lines[0], "127.0.0.1") {
				t.Fatalf("trace leaked fixture content: %s", lines[0])
			}
			if tc.abort {
				if got["outcome"] != "aborted" || got["asr"] != "none" || got["backend"] != "none" || got["last_speech_to_capture_ms"] != "-1" || got["last_speech_to_first_write_ms"] != "-1" {
					t.Fatalf("unexpected aborted trace %s", lines[0])
				}
			} else {
				if got["outcome"] != "complete" || got["asr"] != "final" || got["backend"] != "ok" {
					t.Fatalf("unexpected complete trace: %s", lines[0])
				}
				for k, v := range got {
					if strings.HasSuffix(k, "_ms") {
						n, err := strconv.ParseInt(v, 10, 64)
						if err != nil || n < 0 {
							t.Fatalf("stage %s is missing: %s", k, lines[0])
						}
					}
				}
			}
		})
	}
}
