package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRememberExplicitViaTurn(t *testing.T) {
	m := dialogMemory(t)
	h := routes("local", func(context.Context, string, bool, func(string) error) error {
		t.Error("explicit reminder reached Codex")
		return nil
	}, memoryRuntime{store: m})
	for _, tc := range []struct{ text, key, want string }{
		{"запиши в память что я люблю грибы", "hobby:грибы", "я люблю грибы"},
		{"Вася, запомни, что я люблю шахматы.", "hobby:шахматы", "я люблю шахматы"},
		{"Запомни: мне проще учиться на конкретных примерах", "learning", "мне проще учиться на конкретных примерах"},
		{"Запомни что я не люблю шахматы", "dislike:шахматы", "я не люблю шахматы"},
	} {
		if got := dialogTurn(t, h, tc.text); !strings.Contains(got, "Записал в память") {
			t.Errorf("no persistence acknowledgement: %s", got)
		}
		loaded, err := openMemory(m.path)
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Rules[tc.key] != tc.want {
			t.Errorf("missing durable rule %q", tc.key)
		}
		if tc.key == "dislike:шахматы" && loaded.Rules["hobby:шахматы"] != "" {
			t.Error("contradictory rule not replaced")
		}
	}
}

func TestRememberWriteToMemoryWording(t *testing.T) {
	m := dialogMemory(t)
	h := routes("local", func(context.Context, string, bool, func(string) error) error {
		t.Error("explicit save went to model")
		return nil
	}, memoryRuntime{store: m})
	if got := dialogTurn(t, h, "запиши в память что я люблю шахматы"); !strings.Contains(got, "Записал в память") {
		t.Error(got)
	}
	loaded, err := openMemory(m.path)
	if err != nil || loaded.Rules["hobby:шахматы"] != "я люблю шахматы" {
		t.Fatal("durable favorite was not saved", err)
	}
}

func TestRememberTone(t *testing.T) {
	for _, tc := range []struct{ input, quote string }{
		{"я люблю когда ко мне лаского общаются", "я люблю когда ко мне лаского общаются"},
		{"Запомни, что я люблю, когда со мной ласково общаются.", "я люблю, когда со мной ласково общаются"},
	} {
		m := dialogMemory(t)
		h := routes("local", func(context.Context, string, bool, func(string) error) error {
			t.Error("tone preference reached the model")
			return nil
		}, memoryRuntime{store: m})
		if got := dialogTurn(t, h, tc.input); !strings.Contains(got, `"text":"Записал в память."`) {
			t.Errorf("unexpected reply %q", got)
		}
		loaded, err := openMemory(m.path)
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Rules["tone"] != tc.quote || len(loaded.Rules) != 1 {
			t.Error("tone preference not preserved verbatim")
		}
	}
}

func TestRememberRejectsPrivateAmbiguousAndDisabled(t *testing.T) {
	m := dialogMemory(t)
	h := routes("local", func(context.Context, string, bool, func(string) error) error {
		t.Error("explicit save went to model")
		return nil
	}, memoryRuntime{store: m})
	for _, text := range []string{"запомни мой пароль", "запомни мне нравится шахматы?", "запомни что ему нравится хоккей", "запомни: мне проще учиться на примерах. мой секрет тут"} {
		if got := dialogTurn(t, h, text); strings.Contains(got, "Записал в память") {
			t.Errorf("claimed saving: %s", got)
		}
	}
	if err := m.edit("enabled", "", false); err != nil {
		t.Fatal(err)
	}
	if got := dialogTurn(t, h, "запомни я люблю шахматы"); !strings.Contains(got, "Память выключена") {
		t.Error(got)
	}
	p, err := openMemory(m.path)
	if err != nil || len(p.Rules) != 0 {
		t.Fatal("rejected input changed profile")
	}
}

func TestRememberWriteFailureDoesNotClaimSuccess(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "memory")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	m, err := openMemory(filepath.Join(dir, "profile.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = m.edit("enabled", "", true); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(dir, dir+"-moved"); err != nil {
		t.Fatal(err)
	}
	h := routes("local", func(context.Context, string, bool, func(string) error) error {
		t.Error("failed save went to model")
		return nil
	}, memoryRuntime{store: m})
	got := dialogTurn(t, h, "запомни что я люблю шахматы")
	if !strings.Contains(got, "Не удалось сохранить") || len(m.Rules) != 0 {
		t.Fatal(got)
	}
}
