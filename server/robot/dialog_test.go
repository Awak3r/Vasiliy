package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Drive the actual streaming, filtering and HTTP paths with scripted model deltas.
// No credentials or internet are required, and partial phrases are deliberate.
func scriptedDialog(t *testing.T, replies ...string) (*codexClient, http.Handler) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	in := make(chan packet, 4*len(replies))
	for i, reply := range replies {
		id := i + 1
		in <- packet{ID: &id, Result: json.RawMessage(`{"turn":{"id":"u"}}`)}
		for _, part := range []string{reply[:1], reply[1:]} {
			data, _ := json.Marshal(map[string]string{"threadId": "t", "turnId": "u", "delta": part})
			in <- packet{Method: "item/agentMessage/delta", Params: data}
		}
		in <- packet{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"t","turn":{"id":"u","status":"completed"}}`)}
	}
	close(in)
	c := &codexClient{thread: "t", w: &wire{in: in, out: json.NewEncoder(new(bytes.Buffer))}}
	return c, routes("local", withSearch(c))
}

func TestDialogMood(t *testing.T) {
	_, h := scriptedDialog(t, "[excited] Получилось!", "[neutral] Продолжаем.", "[neutral] Следующий шаг.", "[neutral] Ещё один.")
	for _, tc := range []struct{ q, face string }{{"Я прошёл уровень!", "excited"}, {"А дальше?", "happy"}, {"Продолжай", "relaxed"}, {"И что потом?", "neutral"}} {
		if got := dialogTurn(t, h, tc.q); !strings.Contains(got, `"emotion":"`+tc.face+`"`) || strings.Contains(got, "[") {
			t.Errorf("%s: %s", tc.q, got)
		}
	}
}

func TestDialogMoodBoundaries(t *testing.T) {
	for _, tc := range []struct{ q, reply, want string }{
		{"Я расстроен", "[neutral] Я слушаю.", "neutral"},
		{"А дальше?", "[serious] Будь осторожен.", "serious"},
		{"не запоминай", "[neutral] Хорошо.", "neutral"},
		{"сколько минут в часе", "[neutral] Дальше.", "neutral"},
	} {
		_, h := scriptedDialog(t, "[proud] Ура!", tc.reply, "[neutral] Дальше.")
		dialogTurn(t, h, "Я победил!")
		if got := dialogTurn(t, h, tc.q); !strings.Contains(got, `"emotion":"`+tc.want+`"`) {
			t.Fatal(got)
		}
		if got := dialogTurn(t, h, "Дальше"); strings.Contains(got, "happy") || strings.Contains(got, "proud") {
			t.Fatal(got)
		}
	}
}

func dialogMemory(t *testing.T) *memory {
	t.Helper()
	m, err := openMemory(t.TempDir() + "/profile.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.edit("enabled", "", true); err != nil {
		t.Fatal(err)
	}
	return m
}

func dialogTurn(t *testing.T, h http.Handler, text string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"text": text})
	req := httptest.NewRequest("POST", "/v1/turn", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer local")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Robot-Face", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"type":"done"`) {
		t.Fatal(w.Body.String())
	}
	return w.Body.String()
}

func TestDialogForgetWithoutFile(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // A local command must not launch a model.
	c := &codexClient{}
	h := routes("local", withSearch(c))
	dialogTurn(t, h, "сколько минут в часе")
	if len(c.history.recent) == 0 {
		t.Fatal("missing initial context")
	}
	reply := dialogTurn(t, h, "Вася, забудь про часы!")
	if len(c.history.recent) != 0 || !strings.Contains(reply, "контекст") {
		t.Fatal(reply, c.history)
	}
}

func TestDialogChangeOfInterest(t *testing.T) {
	m := dialogMemory(t)
	for _, turn := range []struct{ text, key, opposite string }{
		{"я люблю шахматы", "hobby:шахматы", "dislike:шахматы"},
		{"мне больше не нравятся шахматы", "dislike:шахматы", "hobby:шахматы"},
		{"мне снова нравятся шахматы", "hobby:шахматы", "dislike:шахматы"},
	} {
		raw, _ := json.Marshal(map[string]string{turn.key: turn.text})
		if err := m.learn(m.job(turn.text), string(raw)); err != nil {
			t.Fatal(err)
		}
		reloaded, err := openMemory(m.path)
		if err != nil {
			t.Fatal(err)
		}
		m = reloaded
		if m.Rules[turn.key] != turn.text || m.Rules[turn.opposite] != "" || m.Updated[turn.opposite] != 0 {
			t.Errorf("%s: %v", turn.text, m.Rules)
		}
	}
}

func TestDialogResetAfterFollowUp(t *testing.T) {
	m := dialogMemory(t)
	now := time.Now()
	m.storyTurn("я собираю пазл", now.AddDate(0, 0, -2))
	var reset bool
	h := routes("local", func(_ context.Context, _ string, r bool, emit func(string) error) error {
		reset = r
		return emit("[neutral] Ладно.")
	}, memoryRuntime{store: m})
	if got := dialogTurn(t, h, "привет"); !strings.Contains(got, "пазл") || !strings.Contains(got, "curious") {
		t.Fatal(got)
	}
	r := httptest.NewRequest("POST", "/v1/turn", strings.NewReader(`{"text":"готово","reset":true}`))
	r.Header.Set("Authorization", "Bearer local")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !reset || m.Rules["event:пазл"] != "" {
		t.Fatal("stale continuation", m.Rules)
	}
}

func TestDialogMoodExpiry(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		previous string
		age      time.Duration
		want     string
	}{
		{"[sad]", time.Second, "[serious]"}, {"[angry]", time.Second, ""}, {"[excited]", 90 * time.Second, ""},
	} {
		h := conversation{last: now, expression: tc.previous}
		if got := h.takeMood("дальше", now.Add(tc.age)); got != tc.want || h.expression != "" {
			t.Fatal(tc, got)
		}
	}
}

// Opt-in real model check. Never attach a production profile or device.
func TestDialogLive(t *testing.T) {
	if os.Getenv("VASILIY_TEST_MODEL") != "1" {
		t.Skip("opt in with a dedicated Codex test account")
	}
	if !filepath.IsAbs(os.Getenv("CODEX_HOME")) {
		t.Fatal("use an isolated absolute CODEX_HOME")
	}
	m := dialogMemory(t)
	at := time.Now().AddDate(0, 0, -2)
	m.storyTurn("я проиграл в шахматы", at)
	m.storyTurn("я зевнул ладью", at.Add(time.Second))
	c := &codexClient{work: t.TempDir(), personalityPath: "personality.md", instruction: faceInstructions, preferences: m.preferences, memoryEpoch: func() uint64 { _, epoch := m.snapshot(); return epoch }}
	defer c.close()
	h := routes("local", withSearch(c), memoryRuntime{store: m})
	for _, tc := range []struct{ q, required, forbidden string }{
		{"Какую фигуру я зевнул в партии?", "ладь", "ферз"},
		{"забудь про шахматы", "удалил", "ладь"},
		{"Какую фигуру я зевнул? Если не знаешь, так и скажи.", "не ", "ладь"},
	} {
		raw := dialogTurn(t, h, tc.q)
		var speech strings.Builder
		dec := json.NewDecoder(strings.NewReader(raw))
		for dec.More() {
			var e event
			if err := dec.Decode(&e); err != nil {
				t.Fatal(err)
			}
			if e.Type == "delta" {
				speech.WriteString(e.Text)
			}
		}
		got := strings.ToLower(speech.String())
		if !strings.Contains(got, tc.required) || strings.Contains(got, tc.forbidden) || strings.ContainsAny(got, "[]`") {
			t.Errorf("%s: %s", tc.q, got)
		}
	}
}

func TestDialogProject(t *testing.T) {
	m := dialogMemory(t)
	now := time.Now().In(robotZone)
	before := now.AddDate(0, 0, -2)
	m.storyTurn("Я начал собирать модель самолёта", before)
	if m.storyTurn("привет", before.Add(time.Hour)) != "" {
		t.Fatal("asked too early")
	}
	m, err := openMemory(m.path)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.storyTurn("привет сколько времени", now); got != "" {
		t.Fatal("interrupted", got)
	}
	if got := m.storyTurn("Привет, Вася!", now); !strings.Contains(got, "моделью самолёта") {
		t.Fatal("no project follow-up", got)
	}
	m.storyTurn("уже закончил", now.Add(time.Minute))
	if m.Rules["event:самолёт"] == "" || m.Rules["asked:самолёт"] != "" {
		t.Fatal(m.Rules)
	}
	if got := m.storyTurn("привет", now.AddDate(0, 0, 1)); got != "" {
		t.Fatal("repeated", got)
	}
}

func TestDialogDoNotPress(t *testing.T) {
	m := dialogMemory(t)
	now := time.Now().In(robotZone)
	m.storyTurn("завтра у меня турнир", now.AddDate(0, 0, -2))
	if m.storyTurn("привет", now) == "" {
		t.Fatal("missing prompt")
	}
	if got := m.storyTurn("не хочу об этом говорить", now.Add(time.Second)); got == "" {
		t.Fatal("did not acknowledge refusal")
	}
	m.storyTurn("я выиграл", now.Add(time.Minute))
	if len(m.Rules) != 0 {
		t.Fatal("wrong association after refusal", m.Rules)
	}
}

func TestDialogGameDetail(t *testing.T) {
	m := dialogMemory(t)
	at := time.Now().AddDate(0, 0, -3)
	first := "Вась, я сегодня проиграл в шахматы."
	m.storyTurn(first, at)
	m.storyTurn("Ферзя потерял, не заметил слона.", at.Add(20*time.Second))
	if m.job(first).text != "" {
		t.Error("duplicate extraction")
	}
	m, err := openMemory(m.path)
	if err != nil {
		t.Fatal(err)
	}
	m.storyTurn("Я сегодня выиграл!", time.Now())
	got := m.preferences()
	for _, want := range []string{"проиграл в шахматы", "ферзя потерял", "не заметил слона"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q: %s", want, got)
		}
	}
	if strings.Contains(got, "выиграл") {
		t.Fatal("assumed the game", got)
	}
	if reply := m.forget("забудь про шахматы"); !strings.Contains(reply, "Удалил") || m.preferences() != "" {
		t.Fatal(reply)
	}
}

func TestDialogBoundaries(t *testing.T) {
	now := time.Now()
	for _, s := range []string{"друг проиграл в шахматы", "я проиграл в шахматы?", "не запоминай я проиграл в шахматы", "мой брат собирает пазл", "я не собираю пазл", "я собираю пазл с секретом"} {
		m := dialogMemory(t)
		m.storyTurn(s, now)
		if len(m.Rules) != 0 {
			t.Error(s, m.Rules)
		}
	}
	for _, s := range []string{"не запоминай, я потерял ферзя", "пароль ферзя потерял", "я потерял ферзя и мой адрес", "потерял ферзя?", "я проиграл в футбол"} {
		m := dialogMemory(t)
		m.storyTurn("я проиграл в шахматы", now)
		m.storyTurn(s, now.Add(time.Second))
		m.storyTurn("потерял ферзя", now.Add(2*time.Second))
		if m.Rules["story:шахматы"] != "я проиграл в шахматы" {
			t.Error(s, m.Rules)
		}
	}
}

func TestDialogTopicSwitch(t *testing.T) {
	m := dialogMemory(t)
	now := time.Now()
	m.storyTurn("я собираю пазл", now.AddDate(0, 0, -2))
	if m.storyTurn("привет", now) == "" {
		t.Fatal("no question")
	}
	m.storyTurn("Сколько времени?", now.Add(time.Second))
	m.storyTurn("готово", now.Add(time.Minute))
	if m.Rules["event:пазл"] != "" {
		t.Fatal("answered another question")
	}
	m.storyTurn("я сегодня закончил пазл", now.Add(3*time.Minute))
	if m.Rules["asked:пазл"] != "" || m.Rules["event:пазл"] == "" {
		t.Fatal(m.Rules)
	}
}

func TestDialogNoPhantomCorrection(t *testing.T) {
	m := dialogMemory(t)
	if err := m.edit("dislike:шахматы", "я не люблю шахматы", false); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ q, data string }{
		{"я не люблю шахматы", `{"hobby:шахматы":"люблю шахматы"}`},
		{"я люблю плавание", `{"hobby:шахматы":"я люблю плавание"}`},
		{"я люблю шахматы", `{"hobby:шахматы":"я люблю шахматы","dislike:шахматы":"я люблю шахматы"}`},
	} {
		if err := m.learn(m.job(tc.q), tc.data); err != nil {
			t.Fatal(err)
		}
		if m.Rules["dislike:шахматы"] == "" || m.Rules["hobby:шахматы"] != "" {
			t.Fatal(tc.q, m.Rules)
		}
	}
}
