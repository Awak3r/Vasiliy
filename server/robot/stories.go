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
}
var tomorrowPlan = regexp.MustCompile(`^(?:у меня завтра|завтра у меня|я завтра сдаю|завтра я сдаю) (?:будет |будут )?([а-яё]+)(?: по (?:математике|русскому|английскому|физике|истории|биологии|химии|геометрии|алгебре|информатике|шахматам|плаванию|футболу))?$`)
var outcome = regexp.MustCompile(`(?:^| )(?:сдал[аи]?|написал[аи]?|прош[её]л[аи]?|прошла|прошли|выиграл[аи]?|проиграл[аи]?|получил[аи]?|закончил[аи]?|справил(?:ся|ась)|отменили|перенесли|отмен[её]н[ао]?)(?: |$)`)
var greeting = regexp.MustCompile(`^(?:привет|здравствуй|добрый вечер|добрый день|доброе утро|приветик)(?: вася| василий| вась| васька)?$`)
var addressPrefix = regexp.MustCompile(`^(?:вася|василий|вась|васька|васёк|васек) `)

var shortResult = regexp.MustCompile(`^(?:на (?:пять|четыре|три|два|отлично|хорошо|[2-5])|(?:я )?(?:сдал[аи]?|выиграл[аи]?|проиграл[аи]?|справил(?:ся|ась))|отменили|перенесли|отлично|хорошо|не очень)$`)

func (m *memory) storyTurn(text string, now time.Time) string {
	if strings.Contains(text, "?") {
		return ""
	}
	lower := strings.ToLower(strings.Trim(text, " ,.!"))
	lower = addressPrefix.ReplaceAllString(strings.Join(strings.Fields(strings.ReplaceAll(lower, ",", " ")), " "), "")
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.Enabled {
		return ""
	}
	now = now.In(robotZone)
	next := cloneProfile(m.profile)
	next.prune(now)
	if greeting.MatchString(lower) {
		return m.greet(next, now)
	}
	match := tomorrowPlan.FindStringSubmatch(lower)
	for _, a := range activities {
		planned, asked := "plan:"+a.name, "asked:"+a.name
		if match != nil && (match[1] == a.name || match[1] == "контрольную" && a.name == "контрольная") {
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
		if next.Rules[asked] != "" && elapsed >= 0 && elapsed < 2*time.Minute && shortResult.MatchString(lower) {
			lower = a.name + ": " + lower
		} else {
			if !strings.Contains(lower, a.stem) || !outcome.MatchString(lower) || !safeRule(lower) {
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

func (m *memory) greet(next profile, now time.Time) string {
	if sameDay(next.LastPrompt, now) {
		return ""
	}
	for _, a := range activities {
		planned, asked := "plan:"+a.name, "asked:"+a.name
		if next.Rules[planned] == "" {
			continue
		}
		day := time.Unix(0, next.Updated[planned]).In(robotZone)
		due := time.Date(day.Year(), day.Month(), day.Day()+1, 16, 0, 0, 0, robotZone)
		if now.Before(due) {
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
		return "Привет! " + a.question
	}
	return ""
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
		return safeRule(strings.ReplaceAll(strings.ToLower(value), "завтра", "на следующий день"))
	}
	return safeRule(value)
}
