package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAudioTurn(t *testing.T) {
	in := make(chan packet, 3)
	for _, line := range []string{
		`{"id":1,"result":{"turn":{"id":"u"}}}`,
		`{"method":"item/agentMessage/delta","params":{"threadId":"t","turnId":"u","delta":"Да."}}`,
		`{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"u","status":"completed"}}}`,
	} {
		var p packet
		if err := json.Unmarshal([]byte(line), &p); err != nil {
			t.Fatal(err)
		}
		in <- p
	}
	close(in)
	var out strings.Builder
	c := &codexClient{thread: "t", w: &wire{out: json.NewEncoder(&out), in: in}}
	h := routesWithAudio("test", nil, c.audioTurn)
	for _, tc := range []struct {
		body, token string
		code        int
	}{{"abcd", "bad", 401}, {"abc", "test", 400}, {"abcd", "test", 200}} {
		r := httptest.NewRequest("POST", "/v1/turn", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatalf("status %d", w.Code)
		}
	}
	var msg struct {
		Params struct{ Input []struct{ Type, URL string } }
	}
	if json.Unmarshal([]byte(out.String()), &msg) != nil || len(msg.Params.Input) != 1 || msg.Params.Input[0].Type != "audio" {
		t.Fatal("expected audio only")
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(msg.Params.Input[0].URL, "data:audio/wav;base64,"))
	if err != nil || len(data) != 48 || string(data[:4]) != "RIFF" || string(data[44:]) != "abcd" || binary.LittleEndian.Uint32(data[24:]) != 16000 {
		t.Fatal("invalid WAV")
	}
}

func TestTurnStreamsEarlyAndLateDeltas(t *testing.T) {
	in := make(chan packet, 8)
	for _, line := range []string{
		`{"method":"item/agentMessage/delta","params":{"threadId":"t","turnId":"old","delta":"ignore"}}`,
		`{"method":"item/agentMessage/delta","params":{"threadId":"t","turnId":"u","delta":"Да, "}}`,
		`{"id":1,"result":{"turn":{"id":"u"}}}`,
		`{"method":"item/agentMessage/delta","params":{"threadId":"t","turnId":"u","delta":"помогу."}}`,
		`{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"u","status":"completed"}}}`,
	} {
		var p packet
		if err := json.Unmarshal([]byte(line), &p); err != nil {
			t.Fatal(err)
		}
		in <- p
	}
	close(in)
	c := &codexClient{thread: "t", w: &wire{out: json.NewEncoder(io.Discard), in: in}}
	var text strings.Builder
	err := c.turn(context.Background(), "Поможешь?", false, func(s string) error { text.WriteString(s); return nil })
	if err != nil || text.String() != "Да, помогу." || c.turns != 1 {
		t.Fatalf("got %q, turns %d, error %v", text.String(), c.turns, err)
	}
}
