package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestProjectCreative(t *testing.T) {
	m := dialogMemory(t)
	now := time.Now()
	at := now.AddDate(0, 0, -3)
	for _, q := range []string{"Я пишу фантастический рассказ", "Я хочу дописать первую главу"} {
		m.storyTurn(q, at)
		if m.job(q).text != "" {
			t.Fatal("duplicate", q)
		}
	}
	m, err := openMemory(m.path)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.storyTurn("Привет", now); !strings.Contains(got, "дописать") || strings.Contains(got, "фантастический") {
		t.Fatal(got, m.Rules)
	}
	m.storyTurn("Уже закончил", now.Add(time.Second))
	if !strings.Contains(m.Rules["project:рассказ"], "закончил") || m.storyTurn("привет", now.AddDate(0, 0, 1)) != "" {
		t.Fatal(m.Rules)
	}
}

func TestProjectDifferentActivity(t *testing.T) {
	m := dialogMemory(t)
	now := time.Now()
	at := now.AddDate(0, 0, -2)
	m.storyTurn("Я пишу рассказ", at)
	m.storyTurn("Я хочу заменить шину", at)
	if reply := m.storyTurn("привет", now); reply != "" {
		t.Fatal(reply)
	}
}

func TestProjectAcrossDays(t *testing.T) {
	m := dialogMemory(t)
	now := time.Now().In(robotZone)
	m.storyTurn("У меня есть радиоуправляемая машинка", now.AddDate(0, 0, -4))
	m.storyTurn("Я собираю катер", now.AddDate(0, 0, -3))
	m, err := openMemory(m.path)
	if err != nil {
		t.Fatal(err)
	}
	at := now.AddDate(0, 0, -2)
	m.storyTurn("У машинки сломалась передняя подвеска", at)
	m.storyTurn("Я решил напечатать деталь на 3D-принтере", at.Add(time.Second))
	m, err = openMemory(m.path)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.storyTurn("привет", now); !strings.Contains(got, "напечатать") || !strings.Contains(m.Rules["project:машинка"], "передняя подвеска") || strings.Contains(m.Rules["project:катер"], "подвеска") {
		t.Fatal(got, m.Rules)
	}
}

func TestProjectCompletedBeforePrompt(t *testing.T) {
	m := dialogMemory(t)
	now := time.Now()
	at := now.AddDate(0, 0, -3)
	for _, q := range []string{"я собираю катер", "сломался винт", "я решил заменить винт"} {
		m.storyTurn(q, at)
	}
	m.storyTurn("я заменил винт на катере", now.Add(-time.Hour))
	if got := m.storyTurn("привет", now); got != "" || !strings.Contains(m.preferences(), "заменил винт") {
		t.Fatal(got, m.Rules)
	}
}

func TestProjectSameObjectAmbiguity(t *testing.T) {
	m := dialogMemory(t)
	now := time.Now()
	m.storyTurn("я собираю красный катер", now)
	m.storyTurn("я собираю синий катер", now)
	m.storyTurn("сломался винт", now)
	if strings.Contains(m.preferences(), "винт") {
		t.Fatal(m.Rules)
	}
}

func TestPersonalCorrection(t *testing.T) {
	m := dialogMemory(t)
	if err := m.edit("hobby:шахматы", "я люблю шахматы", false); err != nil {
		t.Fatal(err)
	}
	stale := m.job("я люблю шахматы")
	for _, q := range []string{"Нет, я не люблю шахматы?", "Нет, я не люблю футбол", "Нет, я не люблю шахматы по утрам", "Нет, у Земли две луны", "Нет, он не любит шахматы"} {
		if got := m.storyTurn(q, time.Now()); got != "" || len(m.Rules) != 1 || m.Rules["hobby:шахматы"] == "" {
			t.Fatal(q, got, m.Rules)
		}
	}
	if got := m.storyTurn("Вась, нет, я не люблю шахматы!", time.Now()); !strings.Contains(got, "Исправил") {
		t.Fatal(got)
	}
	if err := m.learn(stale, `{"hobby:шахматы":"я люблю шахматы"}`); err != nil {
		t.Fatal(err)
	}
	m, err := openMemory(m.path)
	if err != nil {
		t.Fatal(err)
	}
	if m.Rules["dislike:шахматы"] == "" || len(m.Rules) != 1 {
		t.Fatal(m.Rules)
	}
	if got := m.storyTurn("Нет, я люблю шахматы", time.Now()); !strings.Contains(got, "Исправил") || m.Rules["hobby:шахматы"] == "" || len(m.Rules) != 1 {
		t.Fatal(got, m.Rules)
	}
}

func TestPersonalContradiction(t *testing.T) {
	m := dialogMemory(t)
	if err := m.edit("dislike:шахматы", "я не люблю шахматы", false); err != nil {
		t.Fatal(err)
	}
	if err := m.learn(m.job("я больше не люблю шахматы"), `{"hobby:шахматы":"я больше не люблю шахматы"}`); err != nil {
		t.Fatal(err)
	}
	if m.Rules["dislike:шахматы"] == "" {
		t.Fatal(m.Rules)
	}
}

func TestProjectCorrection(t *testing.T) {
	m := dialogMemory(t)
	now := time.Now()
	m.storyTurn("Я собираю катер", now)
	m.storyTurn("У него сломался руль", now.Add(time.Second))
	stale := m.job("Я люблю катера")
	if got := m.storyTurn("Нет, не руль, а винт", now.Add(2*time.Second)); !strings.Contains(got, "Исправил") {
		t.Fatal(got)
	}
	m.storyTurn("Я решил заменить винт", now.Add(3*time.Second))
	if err := m.learn(stale, `{"story:катер":"Я люблю катера"}`); err != nil {
		t.Fatal(err)
	}
	m, err := openMemory(m.path)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Rules) != 1 || strings.Contains(m.preferences(), "руль") || !strings.Contains(m.preferences(), "заменить винт") {
		t.Fatal(m.Rules)
	}
}

func TestProjectEvidence(t *testing.T) {
	now := time.Now()
	for _, bad := range []string{"нет, не тормоз, а руль", "не запоминай, не винт, а руль", "нет, не винт, а пароль", "я решил заменить корпус", "нет, Земля плоская", "Сколько времени?"} {
		m := dialogMemory(t)
		m.storyTurn("Я собираю катер", now)
		m.storyTurn("У него сломался винт", now)
		orig := m.preferences()
		m.storyTurn(bad, now)
		m.storyTurn("я решил заменить винт", now)
		if m.preferences() != orig {
			t.Fatal(bad, m.Rules)
		}
	}
}

func TestTopicLinks(t *testing.T) {
	m := dialogMemory(t)
	for _, pair := range [][2]string{{"hobby:астрономия", "я увлекаюсь астрономией"}, {"goal:телескоп", "хочу научиться пользоваться телескопом"}, {"story:кратеры", "я рассматривал кратеры через телескоп"}} {
		if err := m.edit(pair[0], pair[1], false); err != nil {
			t.Fatal(err)
		}
	}
	m.storyTurn("я собираю телескоп", time.Now())
	var view map[string]string
	if err := json.Unmarshal([]byte(m.preferences()), &view); err != nil {
		t.Fatal(err)
	}
	if links := view["related:телескоп"]; !strings.Contains(links, "goal:телескоп") || !strings.Contains(links, "story:кратеры") || !strings.Contains(links, "project:телескоп") || strings.Contains(links, "астрономия") {
		t.Fatal(view)
	}
	m.edit("goal:телескоп", "", false)
	if strings.Contains(m.preferences(), "goal:телескоп") {
		t.Fatal("dangling link")
	}
}

func TestProjectChain(t *testing.T) {
	m := dialogMemory(t)
	now := time.Now().In(robotZone)
	at := now.AddDate(0, 0, -3)
	for i, q := range []string{"У меня есть радиоуправляемая машинка!", "У неё сломалась передняя подвеска.", "Я решил напечатать подвеску на 3D-принтере."} {
		m.storyTurn(q, at.Add(time.Duration(i)*time.Minute))
		if m.job(q).text != "" {
			t.Fatal("duplicated extraction", q)
		}
	}
	m, err := openMemory(m.path)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Rules) != 1 {
		t.Fatal(m.Rules)
	}
	for _, part := range []string{"машинка", "передняя подвеска", "напечатать подвеску"} {
		if !strings.Contains(m.preferences(), part) {
			t.Fatal(part, m.preferences())
		}
	}
	if got := m.storyTurn("Привет!", now); !strings.Contains(got, "напечатать") {
		t.Fatal("no specific follow-up", got)
	}
	m.storyTurn("Да, получилось!", now.Add(time.Minute))
	if !strings.Contains(m.preferences(), "получилось") || m.storyTurn("привет", now.AddDate(0, 0, 1)) != "" {
		t.Fatal(m.preferences())
	}
	if got := m.forget("забудь про машинку"); !strings.Contains(got, "Удалил") || m.preferences() != "" {
		t.Fatal(got, m.Rules)
	}
}

func TestProjectSeparateTopics(t *testing.T) {
	m := dialogMemory(t)
	at := time.Now().AddDate(0, 0, -2)
	m.storyTurn("Я собираю телескоп", at)
	m.storyTurn("Я собираю катер", at.Add(time.Second))
	m.storyTurn("У него сломался винт", at.Add(time.Minute))
	m.storyTurn("Я решил заменить винт", at.Add(80*time.Second))
	if len(m.Rules) != 2 || strings.Contains(m.Rules["project:телескоп"], "винт") || !strings.Contains(m.Rules["project:катер"], "заменить винт") {
		t.Fatal(m.Rules)
	}
	if got := m.storyTurn("привет", time.Now()); !strings.Contains(got, "заменить") {
		t.Fatal(got)
	}
	if got := m.storyTurn("не хочу об этом говорить", time.Now()); got == "" {
		t.Fatal("refusal ignored")
	}
	if got := m.storyTurn("привет", time.Now().AddDate(0, 0, 1)); got != "" {
		t.Fatal(got)
	}
}
