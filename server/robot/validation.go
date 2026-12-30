package main

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	sentenceEnd = regexp.MustCompile(`[.!?…]+(?:\*\*)?\s+`)
	moodTag     = regexp.MustCompile(`^\[[a-zA-Z_]{1,24}\]`)
	inlineMood  = regexp.MustCompile(`\[[a-zA-Z_]{1,24}\]`)
	emphasis    = regexp.MustCompile(`\*([\p{L}][\p{L}\s,!?-]*)\*`)
	markedLink  = regexp.MustCompile(`\[([^\]]+)\]\(https?://[^)]*\)`)
	badClock    = regexp.MustCompile(`(?i)(?:^|\s(?:в|к|до|после|сейчас|время)\s+)(?:(?:2[4-9]|[3-9]\d):\d\d|\d{1,2}:[6-9]\d)\b`)
	domain      = regexp.MustCompile(`(?i)(?:[a-z0-9-]+\.)+(?:org|ru|com|net|edu|gov|io|dev|info|ai)\b(?:/\S*)?`)
	sourceLine  = regexp.MustCompile(`(?i)^(?:источники?|подробнее|ссылки|sources?)\s*[:—]`)
)

// Hold only the current sentence, never stream a partial URL or an orphan emotion.
type replyFilter struct {
	answerFirst       bool
	emit              func(string) error
	carry, expression string
	pending           string
	seen              map[string]bool
	spoken            string
	stopped           bool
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
	text := strings.TrimSpace(strings.ReplaceAll(raw, "**", ""))
	prefix := moodTag.FindString(text)
	tag := strings.ToLower(prefix)
	text = strings.TrimSpace(strings.TrimPrefix(text, prefix))
	// A second eye cue inside a sentence is not spoken markup. Keep the words.
	text = inlineMood.ReplaceAllStringFunc(text, func(s string) string {
		if knownFace(strings.ToLower(s[1 : len(s)-1])) {
			return " "
		}
		return s
	})
	text = strings.Join(strings.Fields(emphasis.ReplaceAllString(text, "$1")), " ")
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
	if v.answerFirst && v.spoken == "" && !strings.HasSuffix(text, "?") {
		switch key {
		case "хороший вопрос", "отличный вопрос", "интересный вопрос", "давай разберёмся", "дай подумать":
			if tag != "" && tag != "[neutral]" && v.carry == "" {
				v.carry = tag
			}
			return nil
		}
	}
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
	if v.spoken == "" && v.carry != "" && (tag == "" || tag == "[neutral]") {
		tag = v.carry
	}
	if tag != "" {
		v.expression = tag
		tag += " "
	}
	if err := v.emit(tag + text + " "); err != nil {
		return err
	}
	v.spoken += text + " "
	return nil
}
func (v *replyFilter) flush() error {
	if !v.stopped && v.pending != "" {
		pending := v.pending
		v.pending = ""
		return v.sentence(pending)
	}
	return nil
}
func (v *replyFilter) finish() error {
	if err := v.flush(); err != nil {
		return err
	}
	if v.spoken == "" {
		return v.emit("[confused] Не получилось сформулировать ответ.")
	}
	return nil
}
