package main

import (
	"regexp"
	"strings"
	"time"
)

// The previous public query is the only source of context. Never reuse a
// model answer, profile key, or conversation.recent for a web request.
type publicSearch struct {
	query, subject string
	at             time.Time
}

var (
	personalQuery  = regexp.MustCompile(`(?:^|[^а-яёa-z])(?:я|мы|мой|моя|моё|мое|мои|моих|моего|моей|мою|наш[аиуе]?|меня|мне домой|у нас дома|переписк[ауи]|адрес|почт[ау]|телефонный номер|номер телефона|диагноз|снилс|личн[а-яё]+)(?:$|[^а-яёa-z])`)
	productQuery   = regexp.MustCompile(`^(?:когда (?:выйдет|вышла|вышел|вышло)|сколько (?:сейчас )?(?:будет стоить|стоит)|цена на|последняя версия) ([а-яёa-z0-9][а-яёa-z0-9+-]{0,24}(?: [а-яёa-z0-9][а-яёa-z0-9+-]{0,24}){0,6})$`)
	askPrice       = regexp.MustCompile(`^(?:а )?сколько (?:(?:он|она|оно|они|это) )?(?:будет стоить|стоит|стоят|будут стоить)$`)
	askRelease     = regexp.MustCompile(`^(?:а )?когда (?:(?:он|она|оно|они) )?(?:выйдет|выйдут)$`)
	platformSuffix = regexp.MustCompile(` (?:на пк|на компьютере|на телефоне|на андроиде|на айфоне|на ps5|на xbox|в россии|в сша|в рублях|в долларах)$`)
	recheck        = regexp.MustCompile(`^(?:нет )?(?:(?:ты ошибся|это не так|неверно|это неправда|неправильно) )?(?:перепроверь|проверь ещё раз|проверь еще раз|ты ошибся|это неверно|неверно|ты уверен)(?: пожалуйста)?$`)
)

func publicQuery(s string) bool {
	return len(s) <= 600 && !privateTurn(s) && !personalQuery.MatchString(strings.ToLower(s))
}

func (p *publicSearch) remember(text string, now time.Time) {
	*p = publicSearch{}
	if !publicQuery(text) {
		return
	}
	q := question(text)
	if match := productQuery.FindStringSubmatch(q); match != nil {
		p.subject = match[1]
	} else if len([]rune(q)) > 96 || strings.ContainsAny(q, ";:\n") {
		return
	}
	p.query, p.at = q, now
}

func (p publicSearch) next(text string, now time.Time) (string, bool) {
	if !publicQuery(text) || p.query == "" || now.Before(p.at) || now.Sub(p.at) >= 2*time.Minute {
		return text, false
	}
	q := question(text)
	if recheck.MatchString(storyText(strings.TrimRight(text, "?! ."))) {
		return p.query, true
	}
	if p.subject == "" {
		return text, false
	}
	switch {
	case askPrice.MatchString(q):
		return "сколько стоит " + p.subject, false
	case askRelease.MatchString(q):
		return "когда выйдет " + p.subject, false
	case platformFollowUp(q):
		return platformSuffix.ReplaceAllString(p.query, "") + strings.TrimPrefix(q, "а"), false
	}
	return text, false
}

func platformFollowUp(q string) bool {
	return strings.HasPrefix(q, "а ") && platformSuffix.FindString(q) == strings.TrimPrefix(q, "а")
}

func missingSubject(text string) bool {
	q := question(text)
	return askPrice.MatchString(q) || askRelease.MatchString(q) || platformFollowUp(q)
}
