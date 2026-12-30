package main

import (
	"context"
	"strings"
	"testing"
)

func TestPreviewHistory(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	c := &codexClient{}
	dialog := withSearch(c)
	ctx := t.Context()
	ready := make(chan struct{})
	close(ready)
	p := &isolatedAnswer{ctx: ctx, text: "почему птицы поют", reply: "[happy] Так они общаются.", ready: ready}
	var out strings.Builder
	if err := dialog(context.WithValue(ctx, previewKey{}, p), p.text, false, func(s string) error { out.WriteString(s); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(c.history.recent) != 1 || !strings.Contains(c.history.prompt("а зимой?", false), "общаются") || !strings.Contains(out.String(), "общаются") {
		t.Fatal("missing confirmed exchange")
	}
}
