package main

import (
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const maxTimerSeconds = 86400

type timerState struct{ end time.Time }
type timerEvent struct {
	Action  string
	Seconds int
	Label   string
}

var timerStart = regexp.MustCompile(`^(?:поставь|запусти|заведи|установи)( новый)? таймер(?: на(?: (.*))?)?$`)
var reminderStart = regexp.MustCompile(`^(?:напомни|напомни мне)(?: через(?: (.*))?)?$`)
var timerPart = regexp.MustCompile(`^([0-9]{1,5}|[а-я]+(?: [а-я]+)?) (час(?:а|ов)?|минут(?:а|у|ы)?|секунд(?:а|у|ы)?)( |$)`)
var timerAddress = regexp.MustCompile(`^(?:вася|вась|васёк|васек|василий)[, ]+`)
var timerSmallNumber = map[string]int{"один": 1, "одна": 1, "одну": 1, "два": 2, "две": 2, "три": 3, "четыре": 4, "пять": 5, "шесть": 6, "семь": 7, "восемь": 8, "девять": 9, "десять": 10, "одиннадцать": 11, "двенадцать": 12, "тринадцать": 13, "четырнадцать": 14, "пятнадцать": 15, "шестнадцать": 16, "семнадцать": 17, "восемнадцать": 18, "девятнадцать": 19, "двадцать": 20, "тридцать": 30, "сорок": 40, "пятьдесят": 50}

func timerNumber(text string) int {
	if i, err := strconv.Atoi(text); err == nil {
		return i
	}
	first, rest, found := strings.Cut(text, " ")
	n := timerSmallNumber[first]
	if !found {
		return n
	}
	if d := timerSmallNumber[rest]; n >= 20 && d > 0 && d < 10 {
		return n + d
	}
	return 0
}

func timerDuration(text string) (int, string) {
	total, prev := 0, maxTimerSeconds
	for {
		m := timerPart.FindStringSubmatch(text)
		if m == nil {
			break
		}
		unit := 1
		if strings.HasPrefix(m[2], "час") {
			unit = 3600
		} else if strings.HasPrefix(m[2], "минут") {
			unit = 60
		}
		n := timerNumber(m[1])
		if n == 0 || unit >= prev || n > (maxTimerSeconds-total)/unit {
			return 0, ""
		}
		total += n * unit
		prev = unit
		text = text[len(m[0]):]
	}
	return total, text
}

func timerQuantity(n int, unit, few, one string) string {
	if tens := n % 100; tens < 11 || tens > 14 {
		switch n % 10 {
		case 1:
			unit = one
		case 2, 3, 4:
			unit = few
		}
	}
	return fmt.Sprintf("%d %s", n, unit)
}

func timerSeconds(n int) string {
	var parts []string
	if h := n / 3600; h > 0 {
		parts = append(parts, timerQuantity(h, "часов", "часа", "час"))
	}
	if m := n % 3600 / 60; m > 0 {
		parts = append(parts, timerQuantity(m, "минут", "минуты", "минута"))
	}
	if z := n % 60; z > 0 || n == 0 {
		parts = append(parts, timerQuantity(z, "секунд", "секунды", "секунда"))
	}
	return strings.Join(parts, " ")
}

func (s timerState) plan(text string, now time.Time, supported bool) (string, *timerEvent, timerState) {
	q := strings.Join(strings.Fields(strings.Trim(strings.ToLower(text), " .!?,")), " ")
	q = timerAddress.ReplaceAllString(q, "")
	start := timerStart.FindStringSubmatch(q)
	remind := reminderStart.FindStringSubmatch(q)
	active := now.Before(s.end)
	const unavailable = "Эта версия робота не поддерживает автономный таймер."
	switch q {
	case "сколько осталось", "сколько осталось на таймере", "сколько времени осталось на таймере":
		if !supported {
			if q == "сколько осталось" {
				return "", nil, s
			}
			return unavailable, nil, s
		}
		if !active {
			if q == "сколько осталось" && (s.end.IsZero() || now.Sub(s.end) > 2*time.Minute) {
				return "", nil, s
			}
			return "Активного таймера нет.", nil, s
		}
		return "Осталось " + timerSeconds(int((s.end.Sub(now)+time.Second-1)/time.Second)) + ".", nil, s
	case "отмени таймер", "выключи таймер", "останови таймер", "отмени напоминание":
		if !supported {
			return unavailable, nil, s
		}
		// Re-send cancel even after reconnect or a voice bridge restart; the board may still be counting.
		return "Отменил.", &timerEvent{Action: "cancel"}, timerState{}
	}
	if start == nil && remind == nil {
		return "", nil, s
	}
	if !supported {
		return unavailable, nil, s
	}
	if active && (start == nil || start[1] == "") {
		return "Таймер уже идёт. Чтобы заменить его, скажи: поставь новый таймер.", nil, s
	}
	var seconds int
	var label string
	if start != nil {
		if start[2] == "минуту" {
			seconds = 60
		} else if n, tail := timerDuration(start[2]); tail == "" {
			seconds = n
		}
	} else {
		seconds, label = timerDuration(remind[1])
	}
	if seconds == 0 {
		return "На какое время? Например, на пять минут.", nil, s
	}
	if remind != nil && !validReminder(label) {
		return "О чём напомнить? Скажи, например: напомни через пять минут выключить свет.", nil, s
	}
	reply := "Таймер запущен. " + timerSeconds(seconds) + "."
	if remind != nil {
		reply = "Напоминание поставлено. До сигнала " + timerSeconds(seconds) + "."
	}
	return reply, &timerEvent{Action: "start", Seconds: seconds, Label: label}, timerState{end: now.Add(time.Duration(seconds) * time.Second)}
}

func validReminder(s string) bool {
	if len(s) == 0 || len(s) > 96 || strings.HasPrefix(s, "и ") {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" -", r) {
			return false
		}
	}
	return true
}

// Called from the sole WebSocket writer before launching synthesis. Only assign
// the server's tracking state after the control message is sent successfully.
func (s *session) handleTimer(text string, now time.Time) (string, error) {
	reply, msg, next := s.bridge.timer.plan(text, now, s.timerCapable)
	if msg == nil {
		return reply, nil
	}
	event := map[string]any{"type": "timer", "action": msg.Action}
	if msg.Action == "start" {
		event["seconds"] = msg.Seconds
		event["label"] = msg.Label
	}
	if err := s.send(event); err != nil {
		return "", err
	}
	s.bridge.timer = next
	if s.traceBoard {
		log.Printf("voice board timer sent: action=%s seconds=%d", msg.Action, msg.Seconds)
	}
	return reply, nil
}
