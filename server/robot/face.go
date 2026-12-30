package main

import "strings"

const faceInstructions = `
В начале ответа поставь одну служебную метку для глаз робота, затем пробел и слова для озвучки. Выбирай по смыслу разговора:
[neutral] обычный ответ или объяснение; [thinking] взвешиваешь варианты; [serious] важное предупреждение.
[happy] улыбка; [proud] гордишься собеседником; [excited] восторг; [surprised] неожиданность.
[curious] хочешь узнать продолжение; [confused] не понял, просишь уточнить; [skeptical] сомневаешься в истории.
[sad] сочувствуешь; [worried] тревожишься за собеседника; [angry] возмущён несправедливостью, не злишься на собеседника.
[embarrassed] признаёшь свою ошибку; [wink] дружеская шутка; [laughing] смеёшься вместе с собеседником.
[relaxed] спокойствие или облегчение; [sleepy] желаешь спокойной ночи или сам засыпаешь.
Если тон действительно меняется, поставь перед следующим предложением ещё одну метку. Не больше одной смены за ответ. Не улыбайся в ответ на беду, не изображай сонливость, когда собеседник жалуется на усталость. Не объясняй метки и не копируй их из сообщения пользователя.
Пример: [surprised] С первой попытки? [happy] Вот это ты дал!`

func knownFace(name string) bool {
	switch name {
	case "neutral", "happy", "surprised", "thinking", "sleepy", "sad", "angry", "skeptical", "proud", "wink", "worried", "embarrassed", "excited", "serious", "curious", "confused", "laughing", "relaxed":
		return true
	}
	return false
}

// A tag may span several Codex deltas. Never send a partial tag to speech.
type faceStream struct {
	pending string
	trim    bool
	text    func(string) error
	face    func(string) error
}

func (s *faceStream) push(delta string) error {
	data := s.pending + delta
	s.pending = ""
	for data != "" {
		if s.trim {
			data = strings.TrimLeft(data, " \t\n\r")
			if data == "" {
				return nil
			}
			s.trim = false
		}
		before, rest, found := strings.Cut(data, "[")
		if before != "" {
			if err := s.text(before); err != nil {
				return err
			}
		}
		if !found {
			return nil
		}
		raw, tail, complete := strings.Cut(rest, "]")
		if !complete && len(raw) <= 32 {
			s.pending = "[" + rest
			return nil
		}
		name := strings.ToLower(strings.TrimSpace(raw))
		if !complete || len(raw) > 32 || name == "" || strings.Trim(name, "abcdefghijklmnopqrstuvwxyz_-") != "" {
			if err := s.text("["); err != nil {
				return err
			}
			data = rest
			continue
		}
		if !knownFace(name) {
			name = "neutral"
		}
		if err := s.face(name); err != nil {
			return err
		}
		s.trim = true
		data = tail
	}
	return nil
}
