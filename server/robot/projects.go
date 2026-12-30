package main

import (
	"regexp"
	"strings"
	"time"
)

// Keep one bounded chain per object. Questions use only fixed vocabulary,
// never arbitrary saved text from this shared device.
const object = `(?:[а-яё]{3,24} )?([а-яё]{3,24})`

var (
	buildStart       = regexp.MustCompile(`^(?:я (?:собираю|строю|мастерю|чиню|ремонтирую|пишу|сочиняю|рисую|снимаю)|у меня есть (?:радиоуправляем[а-я]+|электронн[а-я]+|самодельн[а-я]+|игрушечн[а-я]+)) (` + object + `)$`)
	creativePlan     = regexp.MustCompile(`^я (?:решил[а]?|планирую|хочу) (дописать|дорисовать|доснять) (?:первую |вторую |последнюю |новую )?(главу|часть|страницу|сцену|серию|песню|картину)$`)
	brokenPart       = regexp.MustCompile(`^(?:у [а-яё]{3,24} )?(?:сломал(?:ся|ась|ось|ись)|треснул[аои]?|отвалил(?:ся|ась|ось|ись)|Уточнение о поломке:) ` + object + `$`)
	repairDone       = regexp.MustCompile(`^я (?:уже )?(?:заменил|напечатал|починил|склеил|поменял|покрасил|сделал)а? ([а-яё]{3,24}) (?:на|в|у|для) ([а-яё]{3,24})$`)
	partCorrection   = regexp.MustCompile(`^(?:нет )?не ([а-яё]{3,24}) а ([а-яё]{3,24})$`)
	repairPlan       = regexp.MustCompile(`^я (?:решил[а]?|планирую|хочу) (напечатать|заменить|починить|склеить|поменять|покрасить|сделать) ` + object + `(?: на (?:3d-|3д-)?принтере)?$`)
	repairReply      = regexp.MustCompile(`^(?:(?:да|нет) )?(?:получилось|не получилось|починил[а]?|заменил[а]?|напечатал[а]?|готово|ещ[её] нет|пока нет)$`)
	wholeProjectDone = regexp.MustCompile(`^я (?:уже )?(?:доделал|закончил|собрал|достроил|дописал|дорисовал|доснял)а? (` + object + `)$`)
)

func projectKey(s string) string {
	if projectStart(s) != "" {
		return ""
	}
	if match := buildStart.FindStringSubmatch(s); match != nil {
		return "project:" + match[2]
	}
	return ""
}

const askedProject = ". Вопрос задан"

func creativeAction(start, plan string) string {
	match := creativePlan.FindStringSubmatch(plan)
	if match == nil {
		return ""
	}
	verb := map[string]string{"пишу": "дописать", "сочиняю": "дописать", "рисую": "дорисовать", "снимаю": "доснять"}
	if fields := strings.Fields(start); len(fields) < 3 || verb[fields[1]] != match[1] {
		return ""
	}
	return match[1] + " " + match[2]
}

// Across conversations require an explicit, unambiguous object. Pronouns
// and answers like "готово" are never resolved from the persistent profile.
func (p profile) namedProject(name string) string {
	match := ""
	for key := range p.Rules {
		if !strings.HasPrefix(key, "project:") || !mentionsInterest(key, name) {
			continue
		}
		if match != "" {
			return ""
		}
		match = key
	}
	return match
}

func (m *memory) projectTurn(p profile, previous, s string, now time.Time) (string, bool) {
	key := projectKey(s)
	quote := s
	corrected := false
	if key != "" {
		if p.Rules[key] != "" {
			return "", true
		}
	} else if done := wholeProjectDone.FindStringSubmatch(s); done != nil && p.finishProject(done[1], s, now) {
		if err := m.save(p); err != nil {
			return "Не получилось обновить заметку.", true
		}
		return "", true
	} else if done := repairDone.FindStringSubmatch(s); done != nil {
		key = p.namedProject(done[2])
		prior := strings.TrimSuffix(p.Rules[key], askedProject)
		parts := strings.Split(prior, ". ")
		if len(parts) != 3 || !repairPlan.MatchString(parts[2]) {
			return "", false
		}
		part := brokenPart.FindStringSubmatch(parts[1])
		if part == nil || !mentionsInterest("part:"+part[1], done[1]) {
			return "", false
		}
		quote = prior + ". " + s
	} else if strings.HasPrefix(s, "у ") && brokenPart.MatchString(s) && !strings.HasPrefix(s, "у него ") && !strings.HasPrefix(s, "у нее ") && !strings.HasPrefix(s, "у неё ") {
		key = p.namedProject(strings.Fields(s)[1])
		if key == "" || strings.Contains(p.Rules[key], ". ") {
			return "", false
		}
		quote = p.Rules[key] + ". " + s
	} else {
		if !strings.HasPrefix(previous, "project:") || p.Rules[previous] == "" {
			return "", false
		}
		key = previous
		age := now.Sub(time.Unix(0, p.Updated[key]))
		if age < 0 || age >= 2*time.Minute {
			return "", false
		}
		prior := p.Rules[key]
		parts := strings.Split(prior, ". ")
		switch {
		case strings.HasSuffix(prior, askedProject):
			if declineFollowUp.MatchString(s) {
				delete(p.Rules, key)
				delete(p.Updated, key)
				if err := m.save(p); err != nil {
					return "Не удалось удалить заметку.", true
				}
				return "Хорошо, сменим тему.", true
			}
			if !repairReply.MatchString(s) && !projectResult.MatchString(s) {
				return "", false
			}
			prior = strings.TrimSuffix(prior, askedProject)
		case len(parts) == 1 && (brokenPart.MatchString(s) || creativeAction(prior, s) != ""):
		case len(parts) == 2 && partCorrection.MatchString(s):
			fix := partCorrection.FindStringSubmatch(s)
			part := brokenPart.FindStringSubmatch(parts[1])
			if part == nil || part[1] != fix[1] || fix[1] == fix[2] {
				return "", false
			}
			prior, s, corrected = parts[0], "Уточнение о поломке: "+fix[2], true
		case len(parts) == 2 && repairPlan.MatchString(s):
			part := brokenPart.FindStringSubmatch(parts[1])
			target := repairPlan.FindStringSubmatch(s)[2]
			if part == nil || target != "деталь" && !mentionsInterest("part:"+part[1], target) {
				return "", false
			}
		default:
			return "", false
		}
		quote = prior + ". " + s
	}
	if !ruleKey(key) || !validQuote(key, quote) || !safeRule(quote+askedProject) {
		return "", true
	}
	p.Rules[key] = quote
	p.Updated[key] = now.UnixNano()
	if err := m.save(p); err != nil {
		return "Не удалось сохранить историю.", true
	}
	m.awaiting = key
	if corrected {
		m.epoch++ // Discard stale extraction jobs and the previous model thread.
		return "Исправил запись о поломке.", true
	}
	return "", true
}

// Match the complete label, not a component sharing the final word (e.g.
// "двигатель ракеты" vs. "модель ракеты"). Never create a new note here.
func (p profile) finishProject(label, text string, now time.Time) bool {
	key, prior, start := "", "", ""
	fold := func(s string) string { return strings.ReplaceAll(s, "ё", "е") }
	for k, quote := range p.Rules {
		if !strings.HasPrefix(k, "project:") {
			continue
		}
		first, _, _ := strings.Cut(quote, ". ")
		match := buildStart.FindStringSubmatch(first)
		if match == nil || fold(label) != fold(match[1]) {
			continue
		}
		if key != "" {
			return false
		}
		key, prior, start = k, strings.TrimSuffix(quote, askedProject), first
	}
	if key == "" {
		return false
	}
	for _, clause := range strings.Split(prior, ". ") {
		if wholeProjectDone.MatchString(clause) {
			return false
		}
	}
	quote := prior + ". " + text
	if !validQuote(key, quote) {
		quote = start + ". " + text
	}
	if !validQuote(key, quote) {
		return false
	}
	p.Rules[key], p.Updated[key] = quote, now.UnixNano()
	return true
}

func (p profile) hasProjectCompletion(text string) bool {
	if !wholeProjectDone.MatchString(text) {
		return false
	}
	for key, quote := range p.Rules {
		if strings.HasPrefix(key, "project:") && strings.HasSuffix(quote, ". "+text) {
			return true
		}
	}
	return false
}

func (m *memory) askProject(p profile, now time.Time) string {
	var key, action string
	for k, quote := range p.Rules {
		if !strings.HasPrefix(k, "project:") || !promptDue(p.Updated[k], now) {
			continue
		}
		parts := strings.Split(quote, ". ")
		var candidate string
		switch len(parts) {
		case 2:
			candidate = creativeAction(parts[0], parts[1])
		case 3:
			if match := repairPlan.FindStringSubmatch(parts[2]); match != nil && brokenPart.MatchString(parts[1]) {
				candidate = match[1] + " деталь"
			}
		}
		if candidate == "" {
			continue
		}
		if key == "" || p.Updated[k] > p.Updated[key] || p.Updated[k] == p.Updated[key] && k < key {
			key, action = k, candidate
		}
	}
	if key == "" {
		return ""
	}
	p.Rules[key] += askedProject
	p.Updated[key] = now.UnixNano()
	p.LastPrompt = now.UnixNano()
	if !validQuote(key, p.Rules[key]) || m.save(p) != nil {
		return ""
	}
	m.awaiting = key
	return "Привет! Получилось " + action + "?"
}
