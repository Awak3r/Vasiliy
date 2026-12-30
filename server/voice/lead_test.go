package main

import (
	"slices"
	"testing"
)

func TestTrimLeadingQuiet(t *testing.T) {
	t.Setenv("VOICE_TRIM_LEAD", "0")
	d := &decoder{silero: true}
	frame := func(active bool, n int) {
		for i := 0; i < n; i++ {
			d.samples = append(d.samples, make([]int16, 960)...)
			d.samples[d.frames] = int16(i + 1)
			d.detect(960, true, active)
		}
	}
	frame(false, 50)
	frame(true, 7)
	frame(false, 8)
	frame(true, 8)
	frame(false, 2)
	if len(d.asrSamples()) != len(d.samples) {
		t.Fatal("default must keep all audio")
	}
	t.Setenv("VOICE_TRIM_LEAD", "1")
	if !slices.Equal(d.asrSamples(), d.samples[45*960:]) {
		t.Fatal("lost preroll or internal pause")
	}
	d.silero = false
	if len(d.asrSamples()) != len(d.samples) {
		t.Fatal("untrusted VAD")
	}
	d = &decoder{silero: true}
	frame(false, 4)
	frame(true, 8)
	if len(d.asrSamples()) != len(d.samples) {
		t.Fatal("clipped early speech")
	}
	d = &decoder{silero: true}
	frame(false, 70)
	if len(d.asrSamples()) != len(d.samples) {
		t.Fatal("missing onset")
	}
}
