package main

import (
	"regexp"
	"time"
)

const gameOpening = `^(?:сегодня |вчера )?я (?:сегодня |вчера )?(?:проиграл[аи]?|выиграл[аи]?)`

var gameResult = regexp.MustCompile(gameOpening + ` в (шахматы|шашки|нарды|футбол|теннис|хоккей)$`)
var bareResult = regexp.MustCompile(gameOpening + `$`)

// Only the immediate reply can add a detail. Do not join arbitrary messages
// from a shared device or infer a game from an unspecified win.
const piece = `(?:ферзя|ладью|слона|коня|пешку|королеву)`
const move = `(?:потерял[аи]?|зевнул[аи]?|отдал[аи]?|не заметил[аи]?|взял[аи]?)`
const play = `(?:я )?(?:` + move + ` ` + piece + `|` + piece + ` ` + move + `)`

var chessDetail = regexp.MustCompile(`^` + play + `(?:(?: и | )` + play + `)?$`)

func gameStory(p profile, awaiting, text string, now time.Time) (string, string) {
	if match := gameResult.FindStringSubmatch(text); match != nil {
		return "story:" + match[1], text
	}
	if awaiting != "story:шахматы" || !chessDetail.MatchString(text) {
		return "", ""
	}
	age := now.Sub(time.Unix(0, p.Updated[awaiting]))
	quote := p.Rules[awaiting] + ". " + text
	if age < 0 || age >= 2*time.Minute || !gameResult.MatchString(p.Rules[awaiting]) || !validQuote(awaiting, quote) {
		return "", ""
	}
	return awaiting, quote
}
