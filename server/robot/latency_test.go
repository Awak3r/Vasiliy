package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestFinalMessageStartsSpeechBeforeTurnEnd(t *testing.T) {
	in := make(chan packet, 2)
	in <- packet{Method: "item/agentMessage/delta", Params: json.RawMessage(`{"threadId":"t","turnId":"u","delta":"[neutral] Это эхо."}`)}
	in <- packet{Method: "item/completed", Params: json.RawMessage(`{"threadId":"t","turnId":"u","item":{"type":"agentMessage","phase":"final_answer","text":"[neutral] Это эхо."}}`)}
	close(in)
	c := codexClient{thread: "t", w: &wire{in: in}, history: &conversation{}}
	var out strings.Builder
	v := replyFilter{emit: func(s string) error { out.WriteString(s); return nil }}
	if err := c.stream(context.Background(), "u", v.push); err == nil {
		t.Fatal("missing completion must fail")
	}
	if out.String() != "[neutral] Это эхо. " {
		t.Fatal("speech waited for turn end", out.String())
	}
}
func TestFreshThreadKeepsTransport(t *testing.T) {
	var out bytes.Buffer
	in := make(chan packet, 1)
	id := 1
	in <- packet{ID: &id, Result: json.RawMessage(`{"status":"unsubscribed"}`)}
	close(in)
	c := &codexClient{w: &wire{out: json.NewEncoder(&out), in: in, pending: []packet{{Method: "turn/completed"}}}, thread: "old", turns: 24}
	c.resetThread(context.Background())
	if c.thread != "" || c.turns != 0 || c.w == nil || len(c.w.pending) != 0 || !strings.Contains(out.String(), "thread/unsubscribe") {
		t.Fatal("thread not isolated", out.String())
	}
}
