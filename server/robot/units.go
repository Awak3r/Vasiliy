package main

import (
	"regexp"
	"strconv"
	"strings"
)

// Only exact, context-independent conversions. No months, school hours or estimates.
type measure struct {
	kind           string
	scale          int
	single, plural string
	one, few, many string
}

var measures = []measure{
	{"time", 1, "секунде", "секундах", "секунда", "секунды", "секунд"},
	{"time", 60, "минуте", "минутах", "минута", "минуты", "минут"},
	{"time", 3600, "часе", "часах", "час", "часа", "часов"},
	{"time", 86400, "сутках", "сутках", "день", "дня", "дней"},
	{"time", 604800, "неделе", "неделях", "неделя", "недели", "недель"},
	{"length", 1, "миллиметре", "миллиметрах", "миллиметр", "миллиметра", "миллиметров"},
	{"length", 10, "сантиметре", "сантиметрах", "сантиметр", "сантиметра", "сантиметров"},
	{"length", 1000, "метре", "метрах", "метр", "метра", "метров"},
	{"length", 1000000, "километре", "километрах", "километр", "километра", "километров"},
	{"mass", 1, "грамме", "граммах", "грамм", "грамма", "граммов"},
	{"mass", 1000, "килограмме", "килограммах", "килограмм", "килограмма", "килограммов"},
}
var unitQuery = regexp.MustCompile(`^(?:(?:вася|вась|васька|васёк|василий)[, ]+)?(?:(?:скажи|подскажи)[, ]+)?сколько ([а-я]+) в ((?:(одном|одной|одних|двух|трёх|трех|четырёх|четырех|пяти|[1-9][0-9]?) )?([а-я]+))$`)

func unitAnswer(text string) string {
	m := unitQuery.FindStringSubmatch(strings.ToLower(strings.Trim(text, " .?!")))
	if m == nil {
		return ""
	}
	n := map[string]int{"": 1, "одном": 1, "одной": 1, "одних": 1, "двух": 2, "трёх": 3, "трех": 3, "четырёх": 4, "четырех": 4, "пяти": 5}[m[3]]
	if n == 0 {
		n, _ = strconv.Atoi(m[3])
	}
	for _, from := range measures {
		if (n == 1 && from.single != m[4]) || (n > 1 && from.plural != m[4]) {
			continue
		}
		for _, to := range measures {
			if to.kind != from.kind || to.scale >= from.scale || to.many != m[1] {
				continue
			}
			value := n * (from.scale / to.scale)
			return "[neutral] В " + m[2] + " " + quantity(value, to.one, to.few, to.many, false) + "."
		}
	}
	return ""
}
