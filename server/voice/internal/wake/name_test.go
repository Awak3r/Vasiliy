package wake

import "testing"

func TestOneMinuteTimer(t *testing.T) {
	for _, c := range []struct {
		text string
		want bool
	}{
		{"вася поставь таймер на минуту", true},
		{"Вася, поставь таймер на одну минуту.", true},
		{"Вася", false}, {"вася поставил таймер на минуту", false},
		{"маша поставь таймер на минуту", false}, {"Вася не поставь таймер на минуту", false},
		{"сказал Вася поставь таймер на минуту", false},
		{"Вася поставь таймер на минуту а потом отмени", false},
		{"Вася поставь таймер на минуту?", false},
	} {
		if got := OneMinuteTimer(c.text); got != c.want {
			t.Errorf("%q: got %t, want %t", c.text, got, c.want)
		}
	}
}
