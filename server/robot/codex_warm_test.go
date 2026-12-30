package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCodexWarmOnlyAuthenticates(t *testing.T) {
	for _, mode := range []string{"chatgpt", "apikey"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			script := `#!/bin/sh
while IFS= read -r line; do
    case "$line" in
        *'"method":"initialize"'*) printf '%s\n' initialize >> calls; printf '%s\n' '{"id":1,"result":{}}';;
        *'"method":"initialized"'*) printf '%s\n' initialized >> calls;;
        *'"method":"account/read"'*) printf '%s\n' account/read >> calls; printf '%s\n' '{"id":2,"result":{"account":{"type":"MODE"}}}';;
        *) printf '%s\n' unexpected >> calls; exit 1;;
    esac
done
`
			if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(strings.ReplaceAll(script, "MODE", mode)), 0700); err != nil {
				t.Fatal(err)
			}
			c := &codexClient{work: dir}
			defer c.close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			err := c.warm(ctx)
			if mode == "chatgpt" {
				if err != nil || c.cmd == nil || c.w == nil {
					t.Fatalf("transport not ready: %v", err)
				}
				pid := c.cmd.Process.Pid
				if err := c.warm(ctx); err != nil || c.cmd.Process.Pid != pid {
					t.Fatalf("warm changed live process: %v", err)
				}
			} else if !errors.Is(err, errLogin) || c.cmd != nil || c.w != nil {
				t.Fatalf("failed warm retained an unusable process: %v", err)
			}
			if c.thread != "" || c.turns != 0 {
				t.Fatal("warm modified conversation")
			}
			got, err := os.ReadFile(filepath.Join(dir, "calls"))
			if err != nil || string(got) != "initialize\ninitialized\naccount/read\n" {
				t.Fatalf("unexpected warm RPCs: %q (%v)", got, err)
			}
		})
	}
}

func TestCodexWarmThreadLeavesDialogueEmpty(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	script := `#!/bin/sh
while IFS= read -r line; do
    case "$line" in
        *'"method":"initialize"'*) printf '%s\n' '{"id":1,"result":{}}';;
        *'"method":"initialized"'*) :;;
        *'"method":"account/read"'*) printf '%s\n' '{"id":2,"result":{"account":{"type":"chatgpt"}}}';;
        *'"method":"thread/start"'*)
            case "$line" in
                *'"ephemeral":true'*'"model":"fixture-model"'*'"sandbox":"read-only"'*) printf '%s\n' '{"id":3,"result":{"thread":{"id":"empty-thread"},"model":"fixture-model"}}';;
                *) exit 1;;
            esac;;
        *'"method":"turn/start"'*)
            case "$line" in
                *fixture-local*fixture-question*'"threadId":"empty-thread"'*)
                    printf '%s\n' '{"id":4,"result":{"turn":{"id":"first-turn"}}}' '{"method":"item/agentMessage/delta","params":{"threadId":"empty-thread","turnId":"first-turn","delta":"Понял."}}' '{"method":"turn/completed","params":{"threadId":"empty-thread","turn":{"id":"first-turn","status":"completed"}}}';;
                *) exit 1;;
            esac;;
        *) exit 1;;
    esac
done
`
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	c := &codexClient{work: dir, model: "fixture-model", history: &conversation{}}
	defer c.close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.warmThread(ctx); err != nil {
		t.Fatal(err)
	}
	if c.thread != "empty-thread" || c.turns != 0 || c.w.id != 3 || !c.freshDialogue() {
		t.Fatalf("invalid empty thread: thread=%q turns=%d rpcs=%d", c.thread, c.turns, c.w.id)
	}
	if err := c.warmThread(ctx); err != nil || c.w.id != 3 {
		t.Fatalf("redundant RPC: %v", err)
	}
	c.history.record("api", "fixture-local", "fixture-answer", time.Now())
	var answer strings.Builder
	if err := c.turn(ctx, "fixture-question", false, func(text string) error { _, _ = answer.WriteString(text); return nil }); err != nil || answer.String() != "Понял." || c.w.id != 4 {
		t.Fatalf("first real turn did not reuse warmed dialogue: %q (%v)", answer.String(), err)
	}
	if c.freshDialogue() {
		t.Fatal("a used thread must not replay startup context")
	}
}

func TestCodexWarmThreadSkipsPrivateProfile(t *testing.T) {
	c := &codexClient{w: &wire{}, preferences: func() string { t.Fatal("startup read a private profile"); return "" }}
	if err := c.warmThread(context.Background()); err != nil || c.thread != "" || c.w.id != 0 {
		t.Fatalf("must leave private thread unopened: %v", err)
	}
}
