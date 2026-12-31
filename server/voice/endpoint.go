package main

import (
	"os"
	"regexp"
	"strings"
)

// A partial transcript is not evidence that arbitrary conversation has ended.
// Shorten silence only for narrow, self-contained questions and commands.
const smallNumber = `(?:[0-9]{1,3}|ноль|один|два|три|четыре|пять|шесть|семь|восемь|девять|десять)`

var shortQuestion = regexp.MustCompile(`^(?:(?:вася|вась|василий|васька|васёк) )?(?:(?:скажи|подскажи) )?(?:` +
	`который (?:сейчас )?час|сколько (?:сейчас )?времени|какой сегодня день недели|какое сегодня число|` +
	`как тебя зовут|ты меня слышишь|расскажи анекдот|` +
	`сколько (?:минут|секунд) в (?:одном )?часе|сколько секунд в (?:одной )?минуте|` +
	`сколько часов в (?:одних )?сутках|сколько (?:дней|часов) в (?:одной )?неделе|` +
	`сколько сантиметров в (?:одном )?метре|сколько метров в (?:одном )?километре|` +
	`сколько граммов в (?:одном )?килограмме|` +
	`сколько будет ` + smallNumber + ` (?:плюс|минус|умножить на|разделить на) ` + smallNumber + `)$`)

var explicitEnd = regexp.MustCompile(`^(?:почему|зачем) [а-яё-]+(?: [а-яё-]+){1,7}[?!.]? ответь (?:кратко|коротко)$`)

// Only short clauses with a standalone verb. Do not infer completion from
// an arbitrary final word or from punctuation supplied by the recognizer.
var standaloneVerb = regexp.MustCompile(`^(?:поёт|поет|поют|спит|спят|летит|летят|тает|тают|гремит|гремят|трещит|трещат|хрустит|хрустят|мурлычет|мурлыкает|мурлыкают|светится|светятся|растёт|растет|растут|замерзает|замерзают|желтеет|желтеют|падает|падают|шумит|шумят|цветёт|цветет|цветут)$`)

// Unknown subjects keep the full pause. A word after the verb may be
// a determiner ("почему поют мои ..."), not the end of a sentence.
var subjectWord = regexp.MustCompile(`^(?:` +
	`птица|птицы|воробьи|соловьи|кошки|коты|кот|кошка|котёнок|котенок|котята|собаки|пёс|пес|щенки|рыбы|люди|дети|` +
	`лёд|лед|снег|вода|реки|река|море|моря|озёра|озера|гром|дождь|ветер|град|облака|тучи|звёзды|звезды|солнце|луна|` +
	`листья|листва|трава|деревья|дерево|цветы|растения|лес|грибы|самолёты|самолеты|самолёт|самолет|ракеты|машины)$`)
var instrumentalPlural = regexp.MustCompile(`^[а-яё]{2,}(?:ами|ями)$`)

// A few standalone adjective clauses do not have a final verb. Keep this
// closed set; an unknown adjective or trailing context keeps the full pause.
var closedCausalProperty = regexp.MustCompile(`^почему (?:небо голубое|снег белый|море сол[её]ное)$`)

func causalClause(q string) bool {
	q = strings.TrimPrefix(strings.TrimPrefix(q, "вася "), "василий ")
	if closedCausalProperty.MatchString(q) {
		return true
	}
	w := strings.Fields(q)
	if len(w) < 3 || w[0] != "почему" {
		return false
	}
	w = w[1:]
	switch w[0] {
	case "зимой", "летом", "осенью", "весной", "ночью", "днём", "днем":
		w = w[1:]
	}
	if len(w) == 4 && (w[2] == "под" || w[2] == "над") && instrumentalPlural.MatchString(w[3]) {
		w = w[:2]
	}
	if len(w) != 2 {
		return false
	}
	noun, verb := w[0], w[1]
	if standaloneVerb.MatchString(noun) {
		noun, verb = verb, noun
	}
	return subjectWord.MatchString(noun) && standaloneVerb.MatchString(verb)
}

func (a *earlyASR) fastEnd(d *decoder, auto bool) bool {
	if !auto || !d.silero || d.resumed || d.voiced < 360*16 || d.voiced > 3500*16 || d.quiet < 480*16 || a.done == nil {
		return false
	}
	complete := os.Getenv("VOICE_COMPLETE_END") == "1"
	if !complete && d.quiet < 540*16 {
		return false
	}
	// Never block the audio reader. A resumed utterance clears the preview.
	if a.ready == nil {
		select {
		case text := <-a.done:
			a.ready = &text
		default:
			return false
		}
	}
	q := strings.ToLower(strings.TrimRight(strings.TrimSpace(*a.ready), ".!?"))
	q = strings.Join(strings.Fields(strings.ReplaceAll(q, ",", " ")), " ")
	return shortQuestion.MatchString(q) || complete && causalClause(q) || os.Getenv("VOICE_EXPLICIT_END") == "1" && explicitEnd.MatchString(q)
}
