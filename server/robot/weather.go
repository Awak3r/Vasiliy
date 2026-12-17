package main

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"strings"
	"time"
)

type weatherData struct {
	at      time.Time
	Current struct {
		Time string
		Temp *float64 `json:"temperature_2m"`
		Code *int     `json:"weather_code"`
	}
	Daily struct {
		Time []string
		Min  []*float64 `json:"temperature_2m_min"`
		Max  []*float64 `json:"temperature_2m_max"`
		Code []*int     `json:"weather_code"`
	}
}

var conditions = map[int]string{0: "ясно", 1: "почти ясно", 2: "переменная облачность", 3: "пасмурно", 45: "туман", 48: "туман с изморозью", 51: "лёгкая морось", 53: "морось", 55: "сильная морось", 56: "ледяная морось", 57: "ледяная морось", 61: "небольшой дождь", 63: "дождь", 65: "сильный дождь", 66: "ледяной дождь", 67: "ледяной дождь", 71: "небольшой снег", 73: "снег", 75: "сильный снег", 77: "снежная крупа", 80: "кратковременный дождь", 81: "ливень", 82: "сильный ливень", 85: "снегопад", 86: "сильный снегопад", 95: "гроза", 96: "гроза с градом", 99: "гроза с градом"}

// The synthesizer reads bare digits as nominative; a range requires genitive.
func genitive(n int) string {
	if n < 0 {
		return "минус " + genitive(-n)
	}
	small := [...]string{"нуля", "одного", "двух", "трёх", "четырёх", "пяти", "шести", "семи", "восьми", "девяти", "десяти", "одиннадцати", "двенадцати", "тринадцати", "четырнадцати", "пятнадцати", "шестнадцати", "семнадцати", "восемнадцати", "девятнадцати"}
	if n < len(small) {
		return small[n]
	}
	tens := [...]string{"", "", "двадцати", "тридцати", "сорока", "пятидесяти", "шестидесяти", "семидесяти", "восьмидесяти", "девяноста"}
	word := tens[n/10]
	if n%10 != 0 {
		word += " " + small[n%10]
	}
	return word
}
func degreeRange(low, high int) string {
	if low == high {
		v := float64(high)
		return temperature(&v)
	}
	unit := " градусов"
	n := int(math.Abs(float64(high)))
	if n%10 == 1 && n%100 != 11 {
		unit = " градуса"
	}
	return "от " + genitive(low) + " до " + genitive(high) + unit
}

func temperature(v *float64) string {
	if v == nil || *v < -95 || *v > 65 {
		return ""
	}
	n := int(math.Round(*v))
	sign := ""
	if n < 0 {
		sign = "минус "
		n = -n
	}
	return sign + quantity(n, "градус", "градуса", "градусов", false)
}
func (f *facts) weather(ctx context.Context, q string, c place, now time.Time) string {
	const fail = "[confused] Не удалось получить свежий прогноз."
	day := now.Format(time.DateOnly)
	data := f.forecasts[c.name]
	if data.at.Format(time.DateOnly) != day || now.Sub(data.at) >= 10*time.Minute {
		raw, err := f.fetch(ctx, "https://api.open-meteo.com/v1/forecast?latitude="+c.lat+"&longitude="+c.lon+"&timezone="+url.QueryEscape(c.zone)+"&current=temperature_2m,weather_code&daily=temperature_2m_max,temperature_2m_min,weather_code&forecast_days=3")
		data = weatherData{}
		if err != nil || json.Unmarshal(raw, &data) != nil || len(data.Daily.Time) != 3 || data.Daily.Time[0] != day {
			return fail
		}
		data.at = now
		if f.forecasts == nil {
			f.forecasts = map[string]weatherData{}
		}
		f.forecasts[c.name] = data
	}
	idx := -1
	for i, label := range []string{"сегодня", "завтра", "послезавтра"} {
		if strings.Contains(" "+q+" ", " "+label+" ") {
			idx = i
		}
	}
	if idx < 0 && strings.Contains(q, "прогноз") {
		idx = 0
	}
	if idx < 0 {
		cur := data.Current
		stamp, err := time.ParseInLocation("2006-01-02T15:04", cur.Time, now.Location())
		if err != nil || stamp.After(now) || now.Sub(stamp) > time.Hour || cur.Code == nil || conditions[*cur.Code] == "" || temperature(cur.Temp) == "" {
			return fail
		}
		return "[neutral] " + c.in() + " сейчас " + temperature(cur.Temp) + ", " + conditions[*cur.Code] + "."
	}
	d := data.Daily
	if len(d.Min) != 3 || len(d.Max) != 3 || len(d.Code) != 3 || d.Code[idx] == nil || conditions[*d.Code[idx]] == "" || d.Time[idx] != now.AddDate(0, 0, idx).Format(time.DateOnly) {
		return fail
	}
	lo, hi := temperature(d.Min[idx]), temperature(d.Max[idx])
	if lo == "" || hi == "" || *d.Min[idx] > *d.Max[idx] {
		return fail
	}
	label := []string{"сегодня", "завтра", "послезавтра"}[idx]
	temps := degreeRange(int(math.Round(*d.Min[idx])), int(math.Round(*d.Max[idx])))
	return "[neutral] " + c.in() + " " + label + " " + conditions[*d.Code[idx]] + ", " + temps + "."
}
