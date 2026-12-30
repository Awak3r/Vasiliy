package main

import (
	"regexp"
	"strings"
	"time"
)

var robotZone = time.FixedZone("MSK", 3*60*60)

// The shared profile may prompt only about these ordinary activities. Never read
// arbitrary remembered text aloud to someone who just said hello.
var activities = []struct{ name, stem, question string }{
	{"контрольная", "контрольн", "Как прошла контрольная?"},
	{"экзамен", "экзамен", "Как прошёл экзамен?"},
	{"турнир", "турнир", "Как прошёл турнир?"},
	{"матч", "матч", "Как прошёл матч?"},
	{"выступление", "выступлен", "Как прошло выступление?"},
	{"олимпиада", "олимпиад", "Как прошла олимпиада?"},
	{"соревнования", "соревнован", "Как прошли соревнования?"},
	{"самолёт", "модель самол", "Как дела с моделью самолёта?"},
	{"пазл", "пазл", "Как там пазл, много осталось собрать?"},
	{"рисунок", "рисунок", "Как продвигается рисунок?"},
}
var tomorrowPlan = regexp.MustCompile(`^(?:у меня завтра|завтра у меня|я завтра сдаю|завтра я сдаю) (?:будет |будут )?([а-яё]+)(?: по (?:математике|русскому|английскому|физике|истории|биологии|химии|геометрии|алгебре|информатике|шахматам|плаванию|футболу))?$`)
var outcome = regexp.MustCompile(`(?:^| )(?:сдал[аи]?|написал[аи]?|прош[её]л[аи]?|прошла|прошли|выиграл[аи]?|проиграл[аи]?|получил[аи]?|закончил[аи]?|справил(?:ся|ась)|отменили|перенесли|отмен[её]н[ао]?)(?: |$)`)
var greeting = regexp.MustCompile(`^(?:привет|здравствуй|добрый вечер|добрый день|доброе утро|приветик)(?: вася| василий| вась| васька)?$`)
var addressPrefix = regexp.MustCompile(`^(?:вася|василий|вась|васька|васёк|васек) `)

var shortResult = regexp.MustCompile(`^(?:на (?:пять|четыре|три|два|отлично|хорошо|[2-5])|(?:я )?(?:сдал[аи]?|выиграл[аи]?|проиграл[аи]?|справил(?:ся|ась))|отменили|перенесли|отлично|хорошо|не очень)$`)

func storyText(text string) string {
	lower := strings.ToLower(strings.Trim(text, " ,.!"))
	return addressPrefix.ReplaceAllString(strings.Join(strings.Fields(strings.ReplaceAll(lower, ",", " ")), " "), "")
}

// A hobby or an arbitrary remembered quote is not an invitation to follow up.
func projectStart(s string) string {
	s = strings.TrimPrefix(s, "сегодня ")
	s = strings.Replace(s, "я сегодня ", "я ", 1)
	switch strings.ReplaceAll(s, "ё", "е") {
	case "я начал собирать модель самолета", "я начала собирать модель самолета", "я собираю модель самолета":
		return "самолёт"
	case "я начал собирать пазл", "я начала собирать пазл", "я собираю пазл":
		return "пазл"
	case "я начал новый рисунок", "я начала новый рисунок", "я рисую картину":
		return "рисунок"
	}
	return ""
}

var declineFollowUp = regexp.MustCompile(`^(?:не хочу (?:об этом говорить|обсуждать|рассказывать)|давай не сейчас|не спрашивай(?: об этом)?|сменим тему|не сейчас)$`)
var projectResult = regexp.MustCompile(`^(?:я )?(?:уже )?(?:закончил[аи]?|доделал[аи]?|собрал[аи]?|готово|почти готово|ещё нет|еще нет)$`)
var projectDone = regexp.MustCompile(`^я (?:уже )?(?:собрал[аи]?|закончил[аи]?|доделал[аи]?|дорисовал[аи]?|бросил[аи]?) `)

func (m *memory) endFollowUp() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.awaiting = ""
}

func (m *memory) storyTurn(text string, now time.Time) string {
	lower := storyText(text)
	m.mu.Lock()
	defer m.mu.Unlock()
	awaiting := m.awaiting
	m.awaiting = ""
	if !m.Enabled || strings.Contains(text, "?") || privateTurn(text) {
		return ""
	}
	now = now.In(robotZone)
	next := cloneProfile(m.profile)
	next.prune(now)
	if greeting.MatchString(lower) {
		return m.greet(next, now)
	}
	if reply := m.correctInterest(next, lower, now); reply != "" {
		return reply
	}
	if reply, ok := m.projectTurn(next, awaiting, lower, now); ok {
		return reply
	}
	if key, quote := gameStory(next, awaiting, lower, now); key != "" {
		next.Rules[key] = quote
		next.Updated[key] = now.UnixNano()
		if err := m.save(next); err != nil {
			return "Не удалось сохранить историю."
		}
		if key == "story:шахматы" && gameResult.MatchString(lower) {
			m.awaiting = key
		}
		return ""
	}
	match := tomorrowPlan.FindStringSubmatch(lower)
	project := projectStart(lower)
	// The event timestamp already captures today's date.
	lower = strings.TrimPrefix(lower, "сегодня ")
	if strings.HasPrefix(lower, "я сегодня ") {
		lower = "я " + strings.TrimPrefix(lower, "я сегодня ")
	}
	for _, a := range activities {
		planned, asked := "plan:"+a.name, "asked:"+a.name
		isProject := a.name == "самолёт" || a.name == "пазл" || a.name == "рисунок"
		if project == a.name || !isProject && match != nil && (match[1] == a.name || match[1] == "контрольную" && a.name == "контрольная") {
			if isProject && (next.Rules[planned] != "" || next.Rules[asked] != "") {
				return ""
			}
			if next.Rules[planned] == lower && sameDay(next.Updated[planned], now) {
				return ""
			}
			delete(next.Rules, asked)
			delete(next.Updated, asked)
			next.Rules[planned] = lower
			next.Updated[planned] = now.UnixNano()
			if err := m.save(next); err != nil {
				return "Не удалось сохранить план."
			}
			return ""
		}
		if next.Rules[planned] == "" && next.Rules[asked] == "" {
			continue
		}
		elapsed := now.Sub(time.Unix(0, next.Updated[asked]))
		answering := awaiting == asked && next.Rules[asked] != "" && elapsed >= 0 && elapsed < 2*time.Minute
		if answering && declineFollowUp.MatchString(lower) {
			delete(next.Rules, asked)
			delete(next.Updated, asked)
			if err := m.save(next); err != nil {
				return "Хорошо. Не удалось удалить заметку о вопросе."
			}
			return "Хорошо, сменим тему."
		}
		if answering && (isProject && projectResult.MatchString(lower) || !isProject && shortResult.MatchString(lower)) {
			lower = a.name + ": " + lower
		} else {
			finished := outcome.MatchString(lower)
			if isProject {
				finished = projectDone.MatchString(lower)
			}
			if !strings.Contains(lower, a.stem) || !finished || !safeRule(lower) {
				continue
			}
			if !strings.HasPrefix(lower, "я ") && !strings.HasPrefix(lower, a.name+" ") {
				continue
			}
		}
		for _, key := range []string{planned, asked} {
			delete(next.Rules, key)
			delete(next.Updated, key)
		}
		key := "event:" + a.name
		next.Rules[key] = lower
		next.Updated[key] = now.UnixNano()
		if err := m.save(next); err != nil {
			return "Не удалось обновить запись."
		}
		return ""
	}
	return ""
}

func sameDay(stamp int64, now time.Time) bool {
	return time.Unix(0, stamp).In(robotZone).Format("2006-01-02") == now.In(robotZone).Format("2006-01-02")
}

func promptDue(stamp int64, now time.Time) bool {
	day := time.Unix(0, stamp).In(robotZone)
	return !now.Before(time.Date(day.Year(), day.Month(), day.Day()+1, 16, 0, 0, 0, robotZone))
}

func (m *memory) greet(next profile, now time.Time) string {
	if sameDay(next.LastPrompt, now) {
		return ""
	}
	for _, a := range activities {
		planned, asked := "plan:"+a.name, "asked:"+a.name
		if next.Rules[planned] == "" {
			continue
		}
		if !promptDue(next.Updated[planned], now) {
			continue
		}
		delete(next.Rules, planned)
		delete(next.Updated, planned)
		next.LastPrompt = now.UnixNano()
		next.Rules[asked] = "Василий уже спросил: " + a.question
		next.Updated[asked] = now.UnixNano()
		if err := m.save(next); err != nil {
			return ""
		}
		m.awaiting = asked
		return "Привет! " + a.question
	}
	return m.askProject(next, now)
}

func storyClause(s string) bool {
	lower := strings.ToLower(s)
	return strings.Contains(" "+lower, " я ") && !strings.Contains(lower, "только сегодня") && !strings.ContainsAny(s, "?[]") && safeRule(strings.ReplaceAll(lower, "сегодня", "в тот день"))
}

func validQuote(key, value string) bool {
	kind, _, _ := strings.Cut(key, ":")
	switch kind {
	case "story":
		return storyClause(value) || safeRule(value)
	case "plan", "asked":
		if kind == "plan" && projectStart(value) == strings.TrimPrefix(key, "plan:") {
			return true
		}
		return safeRule(strings.ReplaceAll(strings.ToLower(value), "завтра", "на следующий день"))
	}
	return safeRule(value)
}
