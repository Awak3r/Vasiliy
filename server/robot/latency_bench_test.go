package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	fixtureQuestion    = "Объясни эхо."
	fixtureResetReject = "Проверь отказ сброса."
	fixtureSentence    = "[neutral] Это эхо."
)

// The fixture is the test binary itself, found as codex via an isolated PATH.
// It speaks the subset of app-server JSON-RPC used below and never uses a
// network, provider or account. The production subprocess path is unchanged.
func TestMain(m *testing.M) {
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if name == "codex" && len(os.Args) > 1 && os.Args[1] == "app-server" {
		if err := serveLatencyFixture(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func serveLatencyFixture(in io.Reader, out io.Writer) error {
	dec, enc := json.NewDecoder(bufio.NewReader(in)), json.NewEncoder(out)
	var oldThread, thread string
	var threads, turns int
	var rejectReset bool
	for {
		var req packet
		if err := dec.Decode(&req); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		reply := func(result string) error {
			return enc.Encode(packet{ID: req.ID, Result: json.RawMessage(result)})
		}
		event := func(method, params string) error {
			return enc.Encode(packet{Method: method, Params: json.RawMessage(params)})
		}
		var err error
		switch req.Method {
		case "initialize":
			err = reply("{}")
		case "initialized":
			continue
		case "account/read":
			err = reply(`{"account":{"type":"chatgpt"}}`)
		case "thread/start", "thread/unsubscribe", "turn/start":
			var p struct {
				ThreadID  string                  `json:"threadId"`
				Ephemeral bool                    `json:"ephemeral"`
				Input     []struct{ Text string } `json:"input"`
			}
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return err
			}
			if req.Method == "thread/start" {
				if thread != "" || !p.Ephemeral {
					return fmt.Errorf("non-isolated thread/start")
				}
				threads++
				thread = "fixture-thread-" + strconv.Itoa(threads)
				err = reply(fmt.Sprintf(`{"thread":{"id":%q}}`, thread))
			} else if thread == "" || p.ThreadID != thread {
				return fmt.Errorf("wrong active thread on %s", req.Method)
			} else if req.Method == "thread/unsubscribe" {
				if rejectReset {
					err = reply(`{"status":"notLoaded"}`)
				} else {
					oldThread, thread = thread, ""
					err = reply(`{"status":"unsubscribed"}`)
				}
			} else if len(p.Input) != 1 {
				return fmt.Errorf("wrong turn input")
			} else {
				rejectReset = strings.Contains(p.Input[0].Text, fixtureResetReject)
				turns++
				turn := "fixture-turn-" + strconv.Itoa(turns)
				// Inject a stale event with the current turn ID so only a
				// correct thread ID check can suppress its text.
				if oldThread != "" {
					if err := event("item/agentMessage/delta", fmt.Sprintf(`{"threadId":%q,"turnId":%q,"delta":"Устаревшая реплика. "}`, oldThread, turn)); err != nil {
						return err
					}
					oldThread = ""
				}
				if err := reply(fmt.Sprintf(`{"turn":{"id":%q}}`, turn)); err != nil {
					return err
				}
				if err := event("item/agentMessage/delta", fmt.Sprintf(`{"threadId":%q,"turnId":%q,"delta":%q}`, thread, turn, fixtureSentence)); err != nil {
					return err
				}
				if err := event("item/completed", fmt.Sprintf(`{"threadId":%q,"turnId":%q,"item":{"type":"agentMessage","phase":"final_answer","text":%q}}`, thread, turn, fixtureSentence)); err != nil {
					return err
				}
				err = event("turn/completed", fmt.Sprintf(`{"threadId":%q,"turn":{"id":%q,"status":"completed"}}`, thread, turn))
			}
		default:
			return fmt.Errorf("unexpected method %s", req.Method)
		}
		if err != nil {
			return err
		}
	}
}

func installLatencyFixture(tb testing.TB) string {
	tb.Helper()
	dir := tb.TempDir()
	exe, err := os.Executable()
	if err != nil {
		tb.Fatal(err)
	}
	name := "codex"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.Symlink(exe, path); err != nil {
		data, err := os.ReadFile(exe)
		if err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0700); err != nil {
			tb.Fatal(err)
		}
	}
	tb.Setenv("PATH", dir)
	tb.Setenv("CODEX_HOME", dir)
	if found, err := exec.LookPath("codex"); err != nil || found != path {
		tb.Fatalf("refusing to launch anything except latency fixture: %q, %v", found, err)
	}
	return dir
}

func timeFixtureReply(tb testing.TB, dialog talk, question string, reset bool) time.Duration {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var text strings.Builder
	start := time.Now()
	var first time.Duration
	err := dialog(ctx, question, reset, func(s string) error {
		if text.Len() == 0 {
			first = time.Since(start)
		}
		_, err := text.WriteString(s)
		return err
	})
	if err != nil || first <= 0 || text.String() != fixtureSentence+" " {
		tb.Fatalf("fixture first reply: %v, %q, %v", first, text.String(), err)
	}
	return first
}

func TestCodexFixtureReset(t *testing.T) {
	c := &codexClient{work: installLatencyFixture(t)}
	t.Cleanup(c.close)
	dialog := withSearch(c)
	timeFixtureReply(t, dialog, fixtureQuestion, false)
	transport, thread := c.cmd, c.thread
	timeFixtureReply(t, dialog, fixtureQuestion, true)
	if c.cmd != transport || c.thread == thread || c.turns != 1 {
		t.Fatal("reset must replace the thread, filter stale text and keep the transport")
	}
	timeFixtureReply(t, dialog, fixtureResetReject, false)
	timeFixtureReply(t, dialog, fixtureQuestion, true)
	if c.cmd == transport || c.turns != 1 {
		t.Fatal("a refused unsubscribe must start a fresh process")
	}
}

// Default ns/op measures the entire local dialog, including clock and assertion
// overhead. first-sentence-ns/op ends on the first validated sentence, not a
// token or sound. Neither includes provider inference, ASR or TTS.
func BenchmarkCodexFixtureLatency(b *testing.B) {
	for _, mode := range []string{"cold", "warm", "reset"} {
		b.Run(mode, func(b *testing.B) {
			c := &codexClient{work: installLatencyFixture(b)}
			b.Cleanup(c.close)
			dialog := withSearch(c)
			if mode != "cold" {
				timeFixtureReply(b, dialog, fixtureQuestion, false)
			}
			var first time.Duration
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				switch {
				case mode == "cold" && i > 0:
					b.StopTimer()
					c.close()
					dialog = withSearch(c)
					b.StartTimer()
				case mode == "warm" && c.turns >= 24:
					b.StopTimer()
					timeFixtureReply(b, dialog, fixtureQuestion, true)
					b.StartTimer()
				}
				first += timeFixtureReply(b, dialog, fixtureQuestion, mode == "reset")
			}
			b.ReportMetric(float64(first.Nanoseconds())/float64(b.N), "first-sentence-ns/op")
		})
	}
}
