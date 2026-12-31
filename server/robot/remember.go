package main

import (
	"regexp"
	"strings"
	"time"
)

var rememberRequest = regexp.MustCompile(`(?i)^(?:(?:вася|василий|вась|васька|васёк|васек)[, ]+)?(?:запомни|сохрани в памяти|запиши в память)(?:[, :]+(?:что[, :]+)?(.*))?$`)

// Keep the recognized style separate from single-word likes and preserve the original quote.
var tonePreference = regexp.MustCompile(`(?i)^(?:я люблю|мне нравится),? когда (?:со мной (?:ласково|лаского|мягко|спокойно|тепло|вежливо) (?:говорят|общаются|разговаривают)|ко мне (?:ласково|лаского|мягко|спокойно|тепло|вежливо) (?:обращаются|общаются))$`)

// Explicit commands never rely on a generated promise of persistence. Only
// small, first-person preferences are saved here; ordinary dialogue still
// uses the background extractor and its existing retention rules.
func (m *memory) remember(text string) string {
	match := rememberRequest.FindStringSubmatch(strings.TrimRight(strings.TrimSpace(text), ".!"))
	quote := strings.TrimRight(strings.TrimSpace(text), ".!")
	if match != nil {
		quote = strings.TrimSpace(match[1])
	}
	tone := tonePreference.MatchString(quote)
	if match == nil && (!tone || privateTurn(text) || !safeRule(quote)) {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.awaiting = ""
	if !m.Enabled {
		return "Память выключена. Ничего не сохранил."
	}
	if privateTurn(text) || !safeRule(quote) || strings.ContainsAny(quote, ".!?;:") {
		return "Не записал. Скажи одним предложением, что тебе нравится или как тебе проще учиться."
	}
	next := cloneProfile(m.profile)
	kind, topic := interestClaim(quote)
	key := ""
	if kind != "" {
		key = kind + topic
		// Reuse a unique existing inflected topic, including its opposite claim.
		found := ""
		for k := range next.Rules {
			if oppositeInterest(k) == "" || !mentionsInterest(k, topic) {
				continue
			}
			_, t, _ := strings.Cut(k, ":")
			if found != "" && found != t {
				return "Не записал: в памяти несколько похожих тем."
			}
			found = t
		}
		if found != "" {
			key = kind + found
		}
	} else {
		lower := strings.ToLower(quote)
		if tone {
			key = "tone"
		} else if strings.HasPrefix(lower, "мне проще учиться ") || strings.HasPrefix(lower, "мне легче учиться ") {
			key = "learning"
		}
	}
	if !ruleKey(key) || !validQuote(key, quote) {
		return "Не записал. Скажи одним предложением, что тебе нравится или как тебе проще учиться."
	}
	next.reconcile(key)
	next.Rules[key] = quote
	if topicKey.MatchString(key) {
		next.Updated[key] = time.Now().UnixNano()
	}
	if err := m.save(next); err != nil {
		return "Не удалось сохранить запись."
	}
	m.epoch++ // Do not let an older extraction supersede an explicit save.
	return "Записал в память."
}
