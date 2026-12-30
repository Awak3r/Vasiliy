package main

import (
	"regexp"
	"strings"
)

var shortComparison = regexp.MustCompile(`^а [а-яё]{3,24}$`)
var topicShift = regexp.MustCompile(`(?i)^(?:(?:вася|вась|василий|васька|васёк)[, ]+)?(?:нет[, ]+)?(?:я (?:про|о) друг(?:ое|ом)|давай (?:про другое|сменим тему)|сменим тему)(?:$|[[:space:],.!?:;—-]+)`)
var listenRequest = regexp.MustCompile(`(?i)^(?:(?:вася|вась|василий|васька|васёк)[, ]+)?(?:без советов(?:[, ]+просто (?:послушай|выслушай)(?: меня)?)?|просто (?:послушай|выслушай)(?: меня)?(?:[, ]+без советов)?)(?:$|[[:space:],.!?:;—-]+)`)
var wantsAdvice = regexp.MustCompile(`^(?:(?:а |ну |ладно |теперь )*(?:что (?:мне )?делать|как (?:мне )?поступить|что (?:ты )?посоветуешь|(?:дай|нужен|хочу) совет)|посоветуй)(?:$| )`)

func stripDialogueRequest(text string, request *regexp.Regexp) (string, bool) {
	if prefix := request.FindString(text); prefix != "" {
		return strings.TrimSpace(text[len(prefix):]), true
	}
	return text, false
}

// Match only short forms that leave the subject or predicate unsaid. The
// model resolves them from the chat thread or a recent local/web exchange.
func followUpNote(text string) string {
	q := question(text)
	switch q {
	case "почему", "а почему", "и почему":
		return "Если связь с последним обменом репликами ясна, объясни причину сразу. Иначе уточни, о чём речь."
	}
	switch strings.TrimPrefix(q, "а ") {
	case "как", "где", "куда", "кто", "когда", "сколько", "что", "зачем", "откуда", "почему", "давай", "можно", "надо", "там", "тут", "дальше", "потом", "завтра", "сегодня", "вчера", "ещё", "еще", "вот", "это", "если":
		return ""
	}
	if shortComparison.MatchString(q) {
		return "Если это сравнение, ответь на тот же вопрос про новый объект. Если связь неясна, коротко уточни."
	}
	return ""
}
