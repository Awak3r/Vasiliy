package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Coordinates and time zones: Open-Meteo Geocoding (GeoNames). Only send coordinates, never chat text.
type place struct{ name, loc, lat, lon, zone string }

var cities = []place{
	{"Москва", "Москве", "55.75204", "37.61781", "Europe/Moscow"},
	{"Санкт-Петербург", "Санкт-Петербурге", "59.93863", "30.31413", "Europe/Moscow"},
	{"Казань", "Казани", "55.78874", "49.12214", "Europe/Moscow"},
	{"Новосибирск", "Новосибирске", "55.02259", "82.93175", "Asia/Novosibirsk"},
	{"Екатеринбург", "Екатеринбурге", "56.85733", "60.61529", "Asia/Yekaterinburg"},
	{"Сочи", "Сочи", "43.59699", "39.72477", "Europe/Moscow"},
	{"Краснодар", "Краснодаре", "45.04534", "38.98178", "Europe/Moscow"},
	{"Владивосток", "Владивостоке", "43.10562", "131.87354", "Asia/Vladivostok"},
	{"Уфа", "Уфе", "54.74306", "55.96779", "Asia/Yekaterinburg"},
	{"Пермь", "Перми", "58.01046", "56.25017", "Asia/Yekaterinburg"},
	{"Красноярск", "Красноярске", "56.03742", "92.93136", "Asia/Krasnoyarsk"},
	{"Омск", "Омске", "54.99244", "73.36859", "Asia/Omsk"},
	{"Самара", "Самаре", "53.20767", "50.13553", "Europe/Samara"},
	{"Челябинск", "Челябинске", "55.1611", "61.42877", "Asia/Yekaterinburg"},
	{"Воронеж", "Воронеже", "51.66833", "39.19204", "Europe/Moscow"},
	{"Калининград", "Калининграде", "54.70639", "20.51102", "Europe/Kaliningrad"},
	{"Тюмень", "Тюмени", "57.15222", "65.52722", "Asia/Yekaterinburg"},
	{"Томск", "Томске", "56.50049", "84.98216", "Asia/Tomsk"},
	{"Иркутск", "Иркутске", "52.29566", "104.29076", "Asia/Irkutsk"},
	{"Волгоград", "Волгограде", "48.71378", "44.4976", "Europe/Volgograd"},
	{"Нижний Новгород", "Нижнем Новгороде", "56.32867", "44.00205", "Europe/Moscow"},
	{"Ростов-на-Дону", "Ростове-на-Дону", "47.21997", "39.70769", "Europe/Moscow"},
}

// The HTTP handler serializes turns. Cache keys are restricted to known cities and one rate sheet.
type facts struct {
	fetch     func(context.Context, string) ([]byte, error)
	forecasts map[string]weatherData
	rates     rateSheet
}

var factClient = &http.Client{Timeout: 3500 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func getFact(ctx context.Context, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	res, err := factClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, errors.New("fact provider unavailable")
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if len(b) > 65536 {
		return nil, errors.New("oversize response")
	}
	return b, err
}
func quantity(n int, one, few, many string, feminine bool) string {
	word := strconv.Itoa(n)
	unit := many
	if n%100 < 11 || n%100 > 14 {
		switch n % 10 {
		case 1:
			unit = one
		case 2, 3, 4:
			unit = few
		}
		if feminine && (n%10 == 1 || n%10 == 2) {
			word = map[int]string{1: "одна", 2: "две"}[n%10]
			if n >= 20 {
				word = map[int]string{2: "двадцать", 3: "тридцать", 4: "сорок", 5: "пятьдесят", 6: "шестьдесят", 7: "семьдесят", 8: "восемьдесят", 9: "девяносто"}[n/10] + " " + word
			}
		}
	}
	return word + " " + unit
}
func clockAnswer(now time.Time, where string) string {
	h := quantity(now.Hour(), "час", "часа", "часов", false)
	if now.Minute() == 0 {
		return "[neutral] " + where + " ровно " + h + "."
	}
	return fmt.Sprintf("[neutral] %s %s %s.", where, h, quantity(now.Minute(), "минута", "минуты", "минут", true))
}

var clockQuestion = regexp.MustCompile(`^(?:скажи |подскажи )?(?:сейчас )?(?:который (?:сейчас )?час|сколько (?:сейчас )?(?:времени|время)|какое (?:сейчас )?время)(?: сейчас)?(?: по москве)?$`)

func splitPlace(q string) (string, place) {
	q = " " + q + " "
	q = strings.NewReplacer(" в питере ", " в санкт-петербурге ", " питер ", " санкт-петербург ").Replace(q)
	for _, c := range cities {
		for _, name := range []string{" в " + strings.ToLower(c.loc) + " ", " во " + strings.ToLower(c.loc) + " ", " " + strings.ToLower(c.name) + " "} {
			if strings.Contains(q, name) {
				return strings.TrimSpace(strings.Replace(q, name, " ", 1)), c
			}
		}
	}
	return strings.TrimSpace(q), place{}
}
func (f *facts) answer(ctx context.Context, text string, now time.Time) string {
	if privateText.MatchString(strings.ToLower(text)) {
		return ""
	}
	if answer := unitAnswer(text); answer != "" {
		return answer
	}
	q := question(text)
	if match := rateQuestion.FindStringSubmatch(q); match != nil {
		return f.rate(ctx, match[1], now.In(robotZone))
	}
	core, city := splitPlace(q)
	if city.name == "" {
		if clockQuestion.MatchString(q) {
			return clockAnswer(now.In(robotZone), "По Москве сейчас")
		}
		return ""
	}
	location, err := time.LoadLocation(city.zone)
	if err != nil {
		return "[confused] Не удалось определить часовой пояс."
	}
	local := now.In(location)
	if clockQuestion.MatchString(core) {
		return clockAnswer(local, city.in()+" сейчас")
	}
	if bareWeather.MatchString(core) && !strings.Contains(core, "выходн") && !strings.Contains(core, "неделю") {
		return f.weather(ctx, core, city, local)
	}
	return ""
}
func (p place) in() string {
	if p.name == "Владивосток" {
		return "Во " + p.loc
	}
	return "В " + p.loc
}
