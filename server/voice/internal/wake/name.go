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
