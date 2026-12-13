package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBriefAnswerAndCooldown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.json")
	m, err := openMemory(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.edit("enabled", "", true); err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(robotZone)
	then := now.Add(-48 * time.Hour)
	m.storyTurn("завтра у меня контрольная", then)
	m.storyTurn("завтра у меня турнир", then)
	if m.storyTurn("привет", now) == "" {
		t.Fatal("no followup")
	}
	m.storyTurn("на пять", now.Add(time.Minute))
	if m.Rules["event:контрольная"] == "" {
		t.Fatal(m.Rules)
	}
	m, err = openMemory(path)
	if err != nil || m.storyTurn("привет", now) != "" {
		t.Fatal("second prompt same day")
	}
	if m.storyTurn("привет", now.Add(24*time.Hour)) == "" {
		t.Fatal("skipped next day")
	}
}

func TestOneFollowUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.json")
	m, err := openMemory(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.edit("enabled", "", true); err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(robotZone)
	evening := time.Date(now.Year(), now.Month(), now.Day(), 17, 0, 0, 0, robotZone)
	for _, s := range []string{"не запоминай завтра у меня экзамен", "завтра у меня не будет экзамена", "завтра у меня экзамен?", "у брата завтра экзамен", "завтра у меня экзамен в больнице"} {
		m.storyTurn(s, now)
	}
	if len(m.Rules) > 0 {
		t.Fatal(m.Rules)
	}
	m.storyTurn("Вася, завтра у меня контрольная по математике", now)
	m, err = openMemory(path)
	if err != nil || len(m.Rules) != 1 {
		t.Fatal(err, m)
	}
	if m.storyTurn("привет", evening) != "" || m.storyTurn("привет", evening.Add(20*time.Hour)) != "" || m.storyTurn("привет сколько времени", evening.Add(24*time.Hour)) != "" {
		t.Fatal("interrupted")
	}
	if !strings.Contains(m.storyTurn("привет вася", evening.Add(24*time.Hour)), "контрольн") {
		t.Fatal("no followup")
	}
	m, err = openMemory(path)
	if err != nil || m.storyTurn("привет", evening.Add(25*time.Hour)) != "" {
		t.Fatal("repeated")
	}
	m.storyTurn("я написал контрольную на пять", evening.Add(25*time.Hour))
	if len(m.Rules) != 1 || m.Rules["event:контрольная"] == "" {
		t.Fatal(m.Rules)
	}
	m.storyTurn("у меня завтра экзамен", now)
	m.storyTurn("экзамен отменили", now)
	if m.Rules["plan:экзамен"] != "" {
		t.Fatal("cancelled")
	}
}

func TestConversationHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.json")
	m, err := openMemory(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.edit("enabled", "", true); err != nil {
		t.Fatal(err)
	}
	job := m.job("сегодня я собирал модель самолёта")
	if err = m.learn(job, `{"story:самолёт":"сегодня я собирал модель самолёта"}`); err != nil {
		t.Fatal(err)
	}
	m, err = openMemory(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.preferences(), "модель самолёта") {
		t.Fatal("lost conversation")
	}
	m.Updated["story:самолёт"] = time.Now().Add(-8 * 24 * time.Hour).UnixNano()
	if m.preferences() != "" {
		t.Fatal("did not expire")
	}
	for _, s := range []string{"сегодня я собирал модель мой пароль секрет", "не запоминай сегодня я собирал модель", "о чём мы говорили вчера?"} {
		if m.job(s).text != "" {
			t.Errorf("unsafe %q", s)
		}
	}
}

func TestExpireAndForget(t *testing.T) {
	m, err := openMemory(filepath.Join(t.TempDir(), "p.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = m.edit("enabled", "", true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if err = m.edit("hobby:тема"+string(rune('а'+i)), fmt.Sprintf("мне нравится занятие %d", i), false); err != nil {
			t.Fatal(err)
		}
	}
	if len(m.Rules) > 12 {
		t.Fatal("unbounded hobbies")
	}
	if err = m.edit("event:турнир", "я выиграл турнир", false); err != nil {
		t.Fatal(err)
	}
	m.Updated["event:турнир"] = time.Now().Add(-29 * 24 * time.Hour).UnixNano()
	if !strings.Contains(m.preferences(), "турнир") {
		t.Fatal("early expiry")
	}
	m.Updated["event:турнир"] = time.Now().Add(-31 * 24 * time.Hour).UnixNano()
	if strings.Contains(m.preferences(), "турнир") {
		t.Fatal("expired")
	}
	if err = m.edit("hobby:шахматы", "я люблю шахматы", false); err != nil {
		t.Fatal(err)
	}
	stale := m.job("я люблю шахматы")
	if reply := m.forget("Вася, забудь про шахматы!"); !strings.Contains(reply, "Удалил") {
		t.Fatal(reply)
	}
	if err = m.learn(stale, `{"hobby:шахматы":"я люблю шахматы"}`); err != nil {
		t.Fatal(err)
	}
	m, err = openMemory(m.path)
	if err != nil || strings.Contains(m.preferences(), "шахмат") || len(m.Rules) == 0 {
		t.Fatal("restored deleted topic")
	}
	if m.forget("не забудь про шахматы") != "" {
		t.Fatal("negative request")
	}
}

func TestMemoryTopics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.json")
	m, err := openMemory(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.edit("enabled", "", true); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ text, raw string }{
		{"я увлекаюсь шахматами и я люблю плавание", `{"hobby:шахматы":"я увлекаюсь шахматами","hobby:плавание":"я люблю плавание"}`},
		{"я выиграл турнир по шахматам", `{"event:турнир":"я выиграл турнир по шахматам"}`},
		{"я люблю плавание", `{"hobby:плавание":"я люблю плавание"}`},
		{"я больше не увлекаюсь шахматами", `{"hobby:шахматы":"я больше не увлекаюсь шахматами"}`},
	} {
		if err = m.learn(m.job(item.text), item.raw); err != nil {
			t.Fatal(err)
		}
	}
	m, err = openMemory(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Rules) != 3 || m.Rules["hobby:шахматы"] != "я больше не увлекаюсь шахматами" || m.Rules["event:турнир"] == "" {
		t.Fatal(m.Rules)
	}
	if ruleKey("tone:чужое") || ruleKey("goal:123") || ruleKey("event:пароль") {
		t.Fatal("unknown topic accepted")
	}
}

func TestPersonalMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.json")
	m, err := openMemory(path)
	if err != nil {
		t.Fatal(err)
	}
	if m.job("я увлекаюсь футболом").text != "" {
		t.Fatal("disabled memory")
	}
	if err = m.edit("enabled", "", true); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ key, value string }{{"hobby", "я увлекаюсь футболом"}, {"goal", "я хочу научиться играть на гитаре"}, {"learning", "мне проще понимать на примерах"}, {"dislike", "я не люблю спойлеры"}} {
		job := m.job(tc.value)
		if job.text == "" {
			t.Errorf("missed %s", tc.key)
			continue
		}
		if err = m.learn(job, `{"`+tc.key+`":"`+tc.value+`"}`); err != nil {
			t.Fatal(err)
		}
	}
	m, err = openMemory(path)
	if err != nil || len(m.Rules) != 4 {
		t.Fatalf("%v %v", err, m)
	}
	for _, s := range []string{"я увлекаюсь футболом мой пароль секрет", "мне нравится шутить только сегодня", "мой диагноз, отвечай короче", "не запоминай что я люблю хоккей"} {
		if m.job(s).text != "" {
			t.Error("unsafe job")
		}
	}
	if err = m.edit("hobby", "", false); err != nil || m.Rules["goal"] == "" {
		t.Fatal("selective delete")
	}
}

func TestMemoryLearnsEvidenceAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.json")
	m, err := openMemory(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.edit("enabled", "", true); err != nil {
		t.Fatal(err)
	}
	job := m.job("Слушай, не называй меня братан. Сегодня не до шуток.")
	if err := m.learn(job, `{"address":"не называй меня братан","humor":"Сегодня не до шуток","tone":"выдумка"}`); err != nil {
		t.Fatal(err)
	}
	m, err = openMemory(path)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := m.snapshot()
	if len(p.Rules) != 1 || p.Rules["address"] != "не называй меня братан" {
		t.Fatalf("stored %v", p.Rules)
	}
	job = m.job("Не называй меня дружище.")
	if err := m.edit("address", "", false); err != nil {
		t.Fatal(err)
	}
	if err := m.learn(job, `{"address":"Не называй меня дружище"}`); err != nil {
		t.Fatal(err)
	}
	p, _ = m.snapshot()
	if len(p.Rules) != 0 {
		t.Fatal("stale background job restored a deleted rule")
	}
}
