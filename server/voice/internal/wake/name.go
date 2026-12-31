package wake

import "strings"

// Match a complete call, not a mention in conversation.
func Name(text string) bool {
	s := strings.ToLower(strings.TrimSpace(text))
	s = strings.TrimRight(s, ".!?… ")
	if strings.HasPrefix(s, "эй, ") {
		s = strings.TrimPrefix(s, "эй, ")
	} else {
		s = strings.TrimPrefix(s, "эй ")
	}
	switch s {
	case "вася", "вась", "василий", "васька", "васёк", "васек":
		return true
	}
	return false
}

// OneMinuteTimer recognizes a whole direct request, never just a timer mention.
// This fixed action is executable without sending a transcript to the board.
func OneMinuteTimer(text string) bool {
	s := strings.TrimRight(strings.ToLower(strings.TrimSpace(text)), ".!… ")
	address, rest, ok := strings.Cut(s, " ")
	if !ok || !Name(strings.TrimSuffix(address, ",")) {
		return false
	}
	switch strings.Join(strings.Fields(rest), " ") {
	case "поставь таймер на минуту", "поставь таймер на одну минуту", "поставь таймер на 1 минуту", "запусти таймер на минуту":
		return true
	}
	return false
}
