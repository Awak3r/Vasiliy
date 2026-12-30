package main

import (
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Only recent events expire. Keep stable preferences until corrected or deleted.
func (p profile) prune(now time.Time) bool {
	changed := false
	groups := map[string][]string{}
	for k := range p.Rules {
		kind, _, multi := strings.Cut(k, ":")
		if !multi {
			continue
		}
		ttl := time.Duration(0)
		switch kind {
		case "event":
			ttl = 30 * 24 * time.Hour
		case "story", "plan", "asked", "project":
			ttl = 7 * 24 * time.Hour
		}
		if ttl > 0 && p.Updated[k] <= now.Add(-ttl).UnixNano() {
			delete(p.Rules, k)
			delete(p.Updated, k)
			changed = true
			continue
		}
		groups[kind] = append(groups[kind], k)
	}
	for _, keys := range groups {
		if len(keys) <= 12 {
			continue
		}
		sort.Slice(keys, func(i, j int) bool {
			a, b := p.Updated[keys[i]], p.Updated[keys[j]]
			if a == b {
				return keys[i] < keys[j]
			}
			return a > b
		})
		for _, k := range keys[12:] {
			delete(p.Rules, k)
			delete(p.Updated, k)
			changed = true
		}
	}
	return changed
}

func oppositeInterest(key string) string {
	kind, name, ok := strings.Cut(key, ":")
	if !ok {
		return ""
	}
	switch kind {
	case "hobby":
		return "dislike:" + name
	case "dislike":
		return "hobby:" + name
	}
	return ""
}

func (p profile) reconcile(key string) {
	if opposite := oppositeInterest(key); opposite != "" {
		delete(p.Rules, opposite)
		delete(p.Updated, opposite)
	}
}

// Require evidence for the topic before removing a conflicting preference.
// Accept common Russian inflections, but don't guess synonyms from a model key.
func mentionsInterest(key, quote string) bool {
	_, topic, _ := strings.Cut(key, ":")
	topic = strings.ReplaceAll(topic, "ё", "е")
	stem := strings.TrimSuffix(topic, "ие")
	if stem == topic {
		stem = strings.TrimSuffix(topic, "ы")
		stem = strings.TrimSuffix(stem, "а")
	}
	for _, word := range strings.FieldsFunc(strings.ReplaceAll(strings.ToLower(quote), "ё", "е"), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if word == topic {
			return true
		}
		if len([]rune(stem)) >= 4 && strings.HasPrefix(word, stem) {
			switch strings.TrimPrefix(word, stem) {
			case "у", "е", "ы", "и", "ой", "ами", "ах", "ам", "ом", "ием", "ии", "ия", "ию":
				return true
			}
		}
	}
	return false
}

// Rebuild links from current quotes so a deletion cannot leave a hidden index.
func (p profile) linkTopics(view map[string]string) {
	seen := map[string]bool{}
	for key := range p.Rules {
		_, name, multi := strings.Cut(key, ":")
		if !multi || seen[name] {
			continue
		}
		seen[name] = true
		var related []string
		for k, quote := range p.Rules {
			if strings.Contains(k, ":") && mentionsInterest(key, quote) {
				related = append(related, k)
			}
		}
		if len(related) > 1 {
			sort.Strings(related)
			view["related:"+name] = strings.Join(related[:min(len(related), 5)], ", ")
		}
	}
}

// No longer practising a hobby does not imply disliking it.
var interestStatement = regexp.MustCompile(`^(?:я|мне) (?:(?:снова|больше) )?(не )?(?:люблю|нравится|нравятся) ([а-яёa-z]{2,32})$`)

func interestClaim(s string) (string, string) {
	match := interestStatement.FindStringSubmatch(strings.TrimPrefix(storyText(s), "нет "))
	if match == nil {
		return "", ""
	}
	if match[1] != "" {
		return "dislike:", match[2]
	}
	return "hobby:", match[2]
}

// Only replace a unique, contrary personal statement. Public facts require
// fresh evidence; a correction is never a new instruction to the model.
func (m *memory) correctInterest(p profile, s string, now time.Time) string {
	kind, topic := interestClaim(s)
	if kind == "" || !strings.HasPrefix(s, "нет ") || !safeRule(s) {
		return ""
	}
	target := ""
	for k := range p.Rules {
		other := oppositeInterest(k)
		if !strings.HasPrefix(other, kind) || !mentionsInterest(k, topic) {
			continue
		}
		if target != "" {
			return ""
		}
		target = other
	}
	if target == "" {
		return ""
	}
	p.reconcile(target)
	p.Rules[target] = strings.TrimPrefix(s, "нет ")
	p.Updated[target] = now.UnixNano()
	if err := m.save(p); err != nil {
		return "Не удалось исправить запись."
	}
	m.epoch++
	return "Понял. Исправил запись в общей памяти."
}

func wholePreference(text, quote string) bool {
	before, _, ok := strings.Cut(text, quote)
	if !ok {
		return false
	}
	before = strings.ToLower(strings.TrimSpace(before))
	return before != "не" && !strings.HasSuffix(before, " не")
}

var forgetRequest = regexp.MustCompile(`^(?:(?:вася|василий|вась|васька|васёк)[, ]+)?(?:забудь про|удали из памяти) (.+)$`)

// A shared device must never guess which of several records to delete.
func (m *memory) forget(text string) string {
	request := strings.Trim(strings.ToLower(text), " .!?,")
	match := forgetRequest.FindStringSubmatch(request)
	if match == nil {
		return ""
	}
	topic := strings.Join(strings.Fields(match[1]), " ")
	m.mu.Lock()
	defer m.mu.Unlock()
	// Invalidate the dialog even when the persistent profile is disabled.
	m.epoch++
	m.awaiting = ""
	if !m.Enabled {
		return "Долговременная память отключена."
	}
	next := cloneProfile(m.profile)
	found := ""
	for key, quote := range next.Rules {
		_, name, _ := strings.Cut(key, ":")
		sameTopic := name == topic || strings.HasSuffix(name, "а") && strings.TrimSuffix(name, "а")+"у" == topic || strings.HasSuffix(name, "я") && strings.TrimSuffix(name, "я")+"ю" == topic
		if topic == "" || (!sameTopic && !strings.EqualFold(strings.TrimSpace(quote), topic) && !strings.Contains(" "+strings.ToLower(quote)+" ", " "+topic+" ")) {
			continue
		}
		if found != "" {
			return "Есть несколько совпадений. Назови запись целиком."
		}
		found = key
	}
	if found == "" {
		return "Не нашёл такой записи в общей памяти."
	}
	delete(next.Rules, found)
	delete(next.Updated, found)
	if err := m.save(next); err != nil {
		return "Не удалось удалить запись."
	}
	return "Удалил запись из общей памяти."
}
