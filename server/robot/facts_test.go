package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestFacts(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 2, 0, 0, time.UTC)
	count := 0
	f := facts{fetch: func(_ context.Context, url string) ([]byte, error) {
		count++
		switch {
		case strings.HasPrefix(url, "https://www.cbr.ru/scripts/XML_daily.asp?date_req=14/12/2026"):
			return []byte(`<ValCurs Date="12.12.2026"><Valute><CharCode>USD</CharCode><Nominal>1</Nominal><Value>81,0150</Value></Valute><Valute><CharCode>CNY</CharCode><Nominal>10</Nominal><Value>110,0000</Value></Valute></ValCurs>`), nil
		case strings.HasPrefix(url, "https://api.open-meteo.com/") && strings.Contains(url, "55.75204"):
			return []byte(`{"current":{"time":"2026-12-14T13:00","temperature_2m":-1.2,"weather_code":3},"daily":{"time":["2026-12-14","2026-12-15","2026-12-16"],"temperature_2m_min":[-3,-9,null],"temperature_2m_max":[1,-3,0],"weather_code":[1,71,0]}}`), nil
		}
		return nil, errors.New("unexpected request")
	}}
	for _, tc := range []struct{ q, want string }{
		{"Вась, который час?", "13 часов две минуты"}, {"сколько времени во Владивостоке", "20 часов две минуты"},
		{"какой курс доллара сегодня", "81 рубль две копейки"}, {"курс юаня", "11 рублей"},
		{"Вася, какая завтра погода в Москве?", "минус девяти"}, {"погода в Москве завтра", "снег"}, {"какая сейчас погода в Москве", "минус 1 градус"}, {"погода послезавтра в Москве", "не удалось"},
	} {
		got := f.answer(context.Background(), tc.q, now)
		if !strings.Contains(strings.ToLower(got), tc.want) {
			t.Errorf("%s => %q, want %s", tc.q, got, tc.want)
		}
	}
	if count != 2 {
		t.Fatalf("requests %d", count)
	}
	for _, q := range []string{"почему меняется погода в Москве", "сколько времени варить яйцо", "курс доллара в 2020 году", "который час в Нью-Йорке", "прогноз погоды на неделю в Москве", "я люблю погоду в Москве", "сколько стоит доллар в евро", "мой пароль погода в Москве"} {
		if a := f.answer(context.Background(), q, now); a != "" {
			t.Errorf("misroute: %s => %s", q, a)
		}
	}
}
func TestWeatherSpeech(t *testing.T) {
	for _, tc := range []struct {
		lo, hi int
		want   string
	}{{-9, -5, "от минус девяти до минус пяти градусов"}, {-1, 1, "от минус одного до одного градуса"}, {0, 22, "от нуля до двадцати двух градусов"}, {-2, -2, "минус 2 градуса"}} {
		if got := degreeRange(tc.lo, tc.hi); got != tc.want {
			t.Errorf("%q", got)
		}
	}
	var f forecast
	f.remember("погода в Нижнем Новгороде", time.Now())
	if f.next("А завтра?", time.Now()) != "погода завтра в нижнем новгороде" {
		t.Fatal(f)
	}
}
func TestBadFacts(t *testing.T) {
	f := facts{fetch: func(context.Context, string) ([]byte, error) { return []byte("{}"), nil }}
	for _, q := range []string{"курс евро", "погода в Казани"} {
		if !strings.Contains(strings.ToLower(f.answer(context.Background(), q, time.Now())), "не удалось") {
			t.Fatal(q)
		}
	}
}
