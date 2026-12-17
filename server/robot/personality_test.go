package main

import (
	"os"
	"strings"
	"testing"
)

func TestPersonalityReload(t *testing.T) {
	path := t.TempDir() + "/personality.md"
	if !strings.Contains(loadPersonality(path), "Вася") {
		t.Fatal("no default")
	}
	for _, text := range []string{"Говори коротко.", "Дай пример.", "   ", strings.Repeat("x", 8193), "\xff"} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		want := text
		if text != "Говори коротко." && text != "Дай пример." {
			want = persona
		}
		if got := loadPersonality(path); got != want {
			t.Fatalf("reload failed for %d bytes", len(text))
		}
	}
}
