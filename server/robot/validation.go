package main

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	sentenceEnd = regexp.MustCompile(`[.!?…]+(?:\*\*)?\s+`)
	moodTag     = regexp.MustCompile(`^\[[a-z_]{1,24}\]`)
	markedLink  = regexp.MustCompile(`\[([^\]]+)\]\(https?://[^)]*\)`)
	badClock    = regexp.MustCompile(`(?i)(?:^|\s(?:в|к|до|после|сейчас|время)\s+)(?:(?:2[4-9]|[3-9]\d):\d\d|\d{1,2}:[6-9]\d)\b`)
	domain      = regexp.MustCompile(`(?i)(?:[a-z0-9-]+\.)+(?:org|ru|com|net|edu|gov|io|dev|info|ai)\b(?:/\S*)?`)
	sourceLine  = regexp.MustCompile(`(?i)^(?:источники?|подробнее|ссылки|sources?)\s*[:—]`)
)

// Hold only the current sentence, never stream a partial URL or an orphan emotion.
type replyFilter struct {
	emit    func(string) error
	latency *turnLatency
	pending string
	seen    map[string]bool
	spoken  string
	stopped bool
}

func (v *replyFilter) push(delta string) error {
	if v.stopped {
		return nil
	}
	v.pending += delta
	for !v.stopped {
		end := sentenceEnd.FindStringIndex(v.pending)
		if end == nil {
			break
		}
		part := v.pending[:end[1]]
		v.pending = v.pending[end[1]:]
		if err := v.sentence(part); err != nil {
			return err
		}
	}
	return nil
}
func (v *replyFilter) sentence(raw string) error {
	text := strings.TrimSpace(raw)
	tag := moodTag.FindString(text)
	text = strings.TrimSpace(strings.TrimPrefix(text, tag))
	if sourceLine.MatchString(text) || strings.Contains(text, "```") || badClock.MatchString(text) {
		v.stopped = true
		return nil
	}
	text = markedLink.ReplaceAllString(text, "$1")
	text = spokenWeb(text)
	text = strings.TrimSpace(domain.ReplaceAllString(text, ""))
	if strings.IndexFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) < 0 {
		return nil
	}
	key := strings.ToLower(strings.TrimRight(text, " .!?…"))
	if v.seen[key] {
		return nil
	}
	if v.seen == nil {
		v.seen = map[string]bool{}
	}
	if utf8.RuneCountInString(v.spoken+text) > 540 {
		v.stopped = true
		return nil
	}
	v.seen[key] = true
	if tag != "" {
		tag += " "
	}
	if v.latency != nil && v.latency.firstValidated.IsZero() {
		v.latency.firstValidated = time.Now()
	}
	if err := v.emit(tag + text + " "); err != nil {
		return err
	}
	v.spoken += text + " "
	return nil
}
func (v *replyFilter) finish() error {
	if !v.stopped && v.pending != "" {
		if err := v.sentence(v.pending); err != nil {
			return err
		}
	}
	if v.spoken == "" {
		if v.latency != nil {
			v.latency.fallback = true
		}
		return v.emit("[confused] Не получилось сформулировать ответ.")
	}
	return nil
}
