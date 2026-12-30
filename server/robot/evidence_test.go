package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSearchEvidence(t *testing.T) {
	const a = "https://studio.example/date"
	const b = "https://press.example/news"
	const sample = "Demo release 2030-02-28 2030-03-01 2030-03-02 $59.99 $60 €60"
	for _, tc := range []struct{ kind, status, left, right, url, want string }{
		{"date", "ok", "2030-02-28", "2030-02-28", b, "28 февраля 2030"},
		{"date", "ok", "2030-02-29", "2030-02-29", b, ""},
		{"date", "ok", "2030-03-01", "2030-03-02", b, "расходятся"},
		{"price", "ok", "59.99 USD", "59.99 USD", b, "59,99 доллара"},
		{"price", "ok", "60 EUR", "60 USD", b, "расходятся"},
		{"price", "ok", "60 USD", "60 USD", "https://unseen.example/price", ""},
		{"price", "ok", "60 USD", "60 USD", "https://www.studio.example/date", ""},
		{"price", "ok", "-60 RUB", "-60 RUB", b, ""},
		{"price", "conflict", "60 USD", "60 USD", b, "расходятся"},
	} {
		pages := map[string]string{a: sample}
		if tc.url != "https://unseen.example/price" {
			pages[tc.url] = sample
		}
		raw, _ := json.Marshal(map[string]string{"status": tc.status, "value": tc.left, "second": tc.right})
		q := map[string]string{"date": "когда выйдет Demo", "price": "сколько стоит Demo"}[tc.kind]
		got := verifySearch(q, string(raw), pages)
		if (tc.want == "" && got != "") || !strings.Contains(got, tc.want) || strings.Contains(got, "https") {
			t.Errorf("%v: %q", tc, got)
		}
	}
}

func TestSearchSubject(t *testing.T) {
	const q = "Когда вышла игра Portal 2 в США на ПК?"
	const raw = `{"status":"ok","value":"2011-04-19"}`
	const first = "Portal 2: release date April 19, 2011."
	for _, tc := range []struct {
		host, second string
		ok           bool
	}{
		{"studio.example", "Portal 2 вышла 19 апреля 2011 года.", true},
		{"www.press.example", first, false},
		{"news.press.example", first, false},
		{"studio.example", "Portal 3 вышла 19 апреля 2011 года.", false},
		{"studio.example", "Portal 20 вышла 19 апреля 2011 года.", false},
		{"studio.example", "Portal 2 — статья от 19 апреля 2011 года.", false},
		{"studio.example", "Portal 2 вышла 20 апреля 2011 года.", false},
	} {
		pages := map[string]string{"https://blog.press.example/a": first, "https://" + tc.host + "/b": tc.second}
		got := verifySearch(q, raw, pages)
		if strings.Contains(got, "19 апреля 2011") != tc.ok {
			t.Error(tc, got)
		}
	}
}

func TestSearchSnippets(t *testing.T) {
	for _, tc := range []struct {
		value, snippet string
		ok             bool
	}{
		{"2011-04-19", "Release date: Apr 19, 2011 (PC)", true},
		{"2011-04-19", "19 апреля 2011 года", true},
		{"2011-04-19", "Released 2011-04-18", false},
		{"2011-04-19", "19.04.2011", true},
		{"9.99 USD", "Sale $19.99", false},
		{"9.99 USD", "From €9.99", false},
		{"9.99 USD", "Price: $9.99", true},
		{"1999.00 RUB", "Цена: 1 999 ₽", true},
		{"9 USD", "Price: $9.99", false},
	} {
		if snippetSupports(tc.value, tc.snippet) != tc.ok {
			t.Error(tc)
		}
	}
}

func TestVerifiedDateLive(t *testing.T) {
	if os.Getenv("VASILIY_TEST_SEARCH") != "1" {
		t.Skip("requires a dedicated Codex account")
	}
	if !filepath.IsAbs(os.Getenv("CODEX_HOME")) {
		t.Fatal("need isolated CODEX_HOME")
	}
	c := &codexClient{work: t.TempDir()}
	defer c.close()
	var out strings.Builder
	err := withSearch(c)(context.Background(), "Когда вышла Windows 11?", false, func(s string) error { out.WriteString(s); return nil })
	if err != nil || !strings.Contains(out.String(), "5 октября 2021 года") || strings.ContainsAny(out.String(), "{}") {
		t.Fatal(err, out.String())
	}
}

func TestSearchLive(t *testing.T) {
	if os.Getenv("VASILIY_TEST_SEARCH") != "1" {
		t.Skip("requires a dedicated Codex account")
	}
	if !filepath.IsAbs(os.Getenv("CODEX_HOME")) {
		t.Fatal("need isolated CODEX_HOME")
	}
	c := &codexClient{work: t.TempDir()}
	defer c.close()
	turn := withSearch(c)
	for _, q := range []string{"Когда вышла игра Portal 2 в США на ПК?", "А сколько она стоит?"} {
		var out strings.Builder
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := turn(ctx, q, false, func(s string) error { out.WriteString(s); return nil })
		cancel()
		t.Log(q, out.String())
		if err != nil || strings.Contains(out.String(), "[confused]") || strings.Contains(out.String(), "[curious]") || strings.Contains(out.String(), "https") {
			t.Fatal("search failed or subject lost", err)
		}
		if n := len(c.history.recent); n == 0 || !strings.Contains(strings.ToLower(c.history.recent[n-1].Question), "portal 2") {
			t.Fatal("wrong public subject")
		}
	}
}
