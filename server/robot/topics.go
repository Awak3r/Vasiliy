package main

import (
	"regexp"
	"sort"
	"strings"
	"time"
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
		case "story", "plan", "asked":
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
	if !m.Enabled {
		return "Долговременная память отключена."
	}
	// Even an in-flight extraction must not write the forgotten text later.
	m.epoch++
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
