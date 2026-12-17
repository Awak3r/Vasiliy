package main

import (
	"regexp"
	"strings"
	"time"
)

var (
	citation       = regexp.MustCompile(`(?i)\(?\s*\[[^\]]*\]\(https?://[^)]*\)\s*\)?|(?:www\.|https?://)\S+|[^]*|\[\d+\]|【[^】]*】`)
	attribution    = regexp.MustCompile(`(?is)(?:^|\s+)(?:источник(?:и)?\s*[:—-]|[—–-]\s*проверено по |проверено по |ссылки:|подробнее:).*`)
	interval       = regexp.MustCompile(`([−-]?\d+)\s*(?:…|–|—)\s*([−-]?\d+)`)
	negative       = regexp.MustCompile(`(^|[ (])[-−](\d)`)
	questionPrefix = regexp.MustCompile(`^(?:(?:вася|вась|василий|васька|васёк) )?(?:(?:найди|поищи|погугли|загугли|проверь|посмотри)(?: в интернете)? ?)?`)
	bareWeather    = regexp.MustCompile(`^(?:(?:а|какая|какую|что|там|с|будет|у|нас|на|про|сегодня|сейчас|завтра|послезавтра|выходных|выходные|неделю|прогноз|скажи|пожалуйста|покажи) )*погод[ауые](?: (?:будет|у|нас|на|там|завтра|сегодня|сейчас|послезавтра|выходных|выходные|неделю|пожалуйста))*$`)
	bareMatch      = regexp.MustCompile(`^(?:кто (?:вчера |сегодня )?(?:выиграл|победил)(?: в)?(?: матч[е]?)?|сч[её]т матча)(?: вчера| сегодня)?$`)
	forecastCity   = regexp.MustCompile(`погод[ауые](?: (?:будет|сейчас|сегодня|завтра|послезавтра|на выходных))* в ([а-яё-]{2,32})(?: (?:сегодня|завтра|послезавтра|сейчас|на выходных))?$`)
	forecastDate   = regexp.MustCompile(`^(?:а )?(сегодня|завтра|послезавтра|на выходных|вечером|утром)$`)
)

func spokenWeb(text string) string {
	text = strings.NewReplacer("**", "", "`", "", "__", "").Replace(text)
	text = attribution.ReplaceAllString(text, "")
	text = citation.ReplaceAllString(text, " ")
	text = interval.ReplaceAllString(text, "от $1 до $2")
	text = negative.ReplaceAllString(text, "${1}минус $2")
	text = strings.NewReplacer("°C", " градусов", "°С", " градусов", "м/с", "метров в секунду", "км/ч", "километров в час", "%", " процентов").Replace(text)
	text = strings.Join(strings.Fields(text), " ")
	text = strings.NewReplacer(" .", ".", " ,", ",", "()", "").Replace(text)
	if strings.ContainsAny(text, "[]<>|{}*_#") || strings.Contains(text, "turn0search") || len([]rune(text)) > 300 {
		return ""
	}
	text = strings.TrimSpace(text)
	if text != "" && !strings.HasSuffix(text, ".") && !strings.HasSuffix(text, "!") && !strings.HasSuffix(text, "?") {
		text += "."
	}
	return text
}

func question(text string) string {
	q := strings.Join(strings.Fields(strings.NewReplacer(",", " ", "?", " ", "!", " ").Replace(strings.ToLower(text))), " ")
	return questionPrefix.ReplaceAllString(strings.Trim(q, ". "), "")
}
func clarification(text string) string {
	q := question(text)
	switch {
	case q == "" || q == "в интернете":
		return "Что именно поискать?"
	case bareWeather.MatchString(q):
		return "В каком городе посмотреть погоду?"
	case bareMatch.MatchString(q):
		return "Какие команды играли?"
	}
	return ""
}

// Only a place or a fixed clarification pattern, never the chat or user profile.
type forecast struct {
	city, pending string
	at            time.Time
}

func (f *forecast) remember(text string, now time.Time) {
	*f = forecast{}
	if core, c := splitPlace(question(text)); c.name != "" && bareWeather.MatchString(core) && !privateText.MatchString(strings.ToLower(text)) {
		*f = forecast{city: strings.ToLower(c.loc), at: now}
		return
	}
	if match := forecastCity.FindStringSubmatch(question(text)); match != nil && !privateText.MatchString(strings.ToLower(text)) {
		*f = forecast{city: match[1], at: now}
	}
}
func (f *forecast) ask(text string, now time.Time) {
	q := question(text)
	if bareWeather.MatchString(q) || bareMatch.MatchString(q) {
		*f = forecast{pending: q, at: now}
	}
}

var shortCity = regexp.MustCompile(`^(?:в [а-яё-]{2,32}|москва|казань|питер|санкт-петербург|сочи|екатеринбург|новосибирск)$`)
var teams = regexp.MustCompile(`^[а-яёa-z-]{2,25} (?:и|против|с) [а-яёa-z-]{2,25}$`)

func (f forecast) next(text string, now time.Time) string {
	if f.pending != "" && now.Sub(f.at) < 45*time.Second && !privateText.MatchString(strings.ToLower(text)) {
		reply := strings.Trim(strings.ToLower(text), " ,.!")
		if (bareWeather.MatchString(f.pending) && shortCity.MatchString(reply)) || (bareMatch.MatchString(f.pending) && teams.MatchString(reply)) {
			return f.pending + " " + reply
		}
	}
	if f.city != "" && now.Sub(f.at) < 2*time.Minute {
		if match := forecastDate.FindStringSubmatch(question(text)); match != nil {
			return "погода " + match[1] + " в " + f.city
		}
	}
	return text
}
