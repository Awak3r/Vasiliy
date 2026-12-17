package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"golang.org/x/text/encoding/charmap"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var rateQuestion = regexp.MustCompile(`^(?:скажи |подскажи )?(?:какой |сколько )?(?:(?:сегодня|сейчас) )?(?:стоит|курс) (доллар(?:а)?|евро|юан[ья])(?: сша)?(?: к рублю| в рублях)?(?: на сегодня| сегодня| сейчас)?$`)

type rateSheet struct {
	day    string
	prices map[string]int
}

func (f *facts) rate(ctx context.Context, unit string, now time.Time) string {
	const failure = "[confused] Не удалось проверить курс у Банка России."
	day := now.Format("02/01/2006")
	if f.rates.day != day {
		raw, err := f.fetch(ctx, "https://www.cbr.ru/scripts/XML_daily.asp?date_req="+day)
		if err != nil {
			return failure
		}
		dec := xml.NewDecoder(bytes.NewReader(raw))
		dec.CharsetReader = func(name string, r io.Reader) (io.Reader, error) {
			if !strings.EqualFold(name, "windows-1251") {
				return nil, fmt.Errorf("unsupported encoding")
			}
			return charmap.Windows1251.NewDecoder().Reader(r), nil
		}
		var data struct {
			XMLName xml.Name `xml:"ValCurs"`
			Date    string   `xml:"Date,attr"`
			Valute  []struct {
				CharCode, Value string
				Nominal         int
			}
		}
		if dec.Decode(&data) != nil {
			return failure
		}
		stamp, err := time.ParseInLocation("02.01.2006", data.Date, robotZone)
		if err != nil || stamp.After(now) || now.Sub(stamp) > 14*24*time.Hour {
			return failure
		}
		prices := map[string]int{}
		for _, v := range data.Valute {
			if v.Nominal < 1 || v.Nominal > 100000 || !rateValue.MatchString(v.Value) {
				continue
			}
			value, err := strconv.Atoi(strings.Replace(v.Value, ",", "", 1))
			if err != nil {
				continue
			}
			prices[v.CharCode] = (value + 50*v.Nominal) / (100 * v.Nominal)
		}
		if len(prices) == 0 {
			return failure
		}
		f.rates = rateSheet{day, prices}
	}
	code, name := "USD", "доллар"
	if unit == "евро" {
		code, name = "EUR", "евро"
	} else if strings.HasPrefix(unit, "юан") {
		code, name = "CNY", "юань"
	}
	price := f.rates.prices[code]
	if price <= 0 {
		return failure
	}
	result := quantity(price/100, "рубль", "рубля", "рублей", false)
	if price%100 != 0 {
		result += " " + quantity(price%100, "копейка", "копейки", "копеек", true)
	}
	return "[neutral] По курсу Банка России один " + name + " стоит " + result + "."
}

var rateValue = regexp.MustCompile(`^[0-9]{1,8},[0-9]{4}$`)
