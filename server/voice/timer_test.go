package main

import (
	"encoding/json"
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTimerCommands(t *testing.T) {
	now := time.Unix(1000, 0)
	var s timerState
	reply, msg, next := s.plan("Вася, поставь таймер на десять минут", now, true)
	if msg == nil || msg.Action != "start" || msg.Seconds != 600 || !strings.Contains(reply, "10 минут") || !next.end.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("start: %q %+v %+v", reply, msg, next)
	}
	reply, msg, _ = next.plan("сколько осталось", now.Add(598*time.Second+time.Millisecond), true)
	if msg != nil || !strings.Contains(reply, "2 секунды") {
		t.Fatal(reply)
	}
	if reply, msg, _ = next.plan("поставь таймер на 1 минуту", now, true); msg != nil || !strings.Contains(reply, "уже идёт") {
		t.Fatal(reply, msg)
	}
	reply, msg, _ = next.plan("поставь новый таймер на одну минуту тридцать секунд", now, true)
	if msg == nil || msg.Seconds != 90 {
		t.Fatal(reply, msg)
	}
	reply, msg, next = next.plan("отмени таймер", now, true)
	if msg == nil || msg.Action != "cancel" || !next.end.IsZero() {
		t.Fatal(reply, msg, next)
	}
	reply, msg, next = s.plan("напомни через двадцать пять минут выключить духовку", now, true)
	if msg == nil || msg.Label != "выключить духовку" || msg.Seconds != 1500 {
		t.Fatal(reply, msg, next)
	}
	reply, msg, _ = next.plan("сколько осталось", now.Add(1500*time.Second), true)
	if msg != nil || !strings.Contains(reply, "нет") {
		t.Fatal(reply, msg)
	}
	reply, msg, _ = s.plan("поставь таймер на 5 минут", now, false)
	if msg != nil || !strings.Contains(reply, "не поддерживает") {
		t.Fatal(reply, msg)
	}
	for _, q := range []string{"почему таймер тикает", "как поставить таймер на 5 минут", "не ставь таймер на 3 минуты", "отмени таймер а потом расскажи сказку"} {
		if reply, msg, _ := s.plan(q, now, true); reply != "" || msg != nil {
			t.Fatal(q, reply, msg)
		}
	}
	for _, q := range []string{"поставь таймер на 0 минут", "поставь таймер на 25 часов", "поставь таймер на одну минуту две минуты", "напомни через 5 минут", "напомни через 5 минут и через десять выключить свет"} {
		if reply, msg, _ := s.plan(q, now, true); reply == "" || msg != nil {
			t.Fatal(q, reply, msg)
		}
	}
}

func TestTimerImplicitMinute(t *testing.T) {
	now := time.Unix(1000, 0)
	for _, state := range []timerState{{}, {end: now.Add(5 * time.Minute)}} {
		reply, msg, next := state.plan("поставь новый таймер на минуту", now, true)
		if msg == nil || msg.Action != "start" || msg.Seconds != 60 || !next.end.Equal(now.Add(time.Minute)) {
			t.Fatalf("got reply=%q event=%+v end=%v; want start for one minute", reply, msg, next.end)
		}
	}
}

func TestTimerWire(t *testing.T) {
	b := bridge{}
	done := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := websocket.Upgrader{}
		c, e := u.Upgrade(w, r, nil)
		if e != nil {
			done <- e
			return
		}
		defer c.Close()
		s := session{conn: c, bridge: &b, id: "fixture", timerCapable: true}
		_, e = s.handleTimer("напомни через пять минут выключить свет", time.Unix(1, 0))
		if e == nil {
			_, e = s.handleTimer("отмени напоминание", time.Unix(2, 0))
		}
		done <- e
	}))
	defer srv.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(time.Second))
	var got struct {
		Type, Action, Label string
		Seconds             int
		Session             string `json:"session_id"`
	}
	if err = c.ReadJSON(&got); err != nil || got.Type != "timer" || got.Action != "start" || got.Label != "выключить свет" || got.Seconds != 300 || got.Session != "fixture" {
		t.Fatal(got, err)
	}
	if err = c.ReadJSON(&got); err != nil || got.Action != "cancel" {
		t.Fatal(got, err)
	}
	if e := <-done; e != nil || !b.timer.end.IsZero() {
		t.Fatal(e, b.timer)
	}
}

func TestTimerSpoken(t *testing.T) {
	if os.Getenv("VOICE_TIMER_SMOKE") != "1" {
		t.Skip("requires resident loopback Eugene worker")
	}
	t.Setenv("VOICE_STREAM", "1")
	t.Setenv("VOICE_WORKER", "1")
	t.Setenv("VOICE_CACHE", "0")
	b := bridge{}
	done := make(chan error, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := websocket.Upgrader{}
		c, e := u.Upgrade(w, r, nil)
		if e != nil {
			done <- e
			return
		}
		defer c.Close()
		s := session{conn: c, bridge: &b, id: "fixture", timerCapable: true}
		done <- s.respond(r.Context(), "поставь новый таймер на минуту", nil)
	}))
	defer srv.Close()
	dial := websocket.Dialer{TLSClientConfig: srv.Client().Transport.(*http.Transport).TLSClientConfig}
	c, _, err := dial.Dial("wss"+strings.TrimPrefix(srv.URL, "https"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(25 * time.Second))
	d, err := newDecoder(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	var armed, voiced, started, stopped bool
	var count int
	var reply string
	for !stopped {
		kind, data, err := c.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.BinaryMessage {
			if !started || !armed {
				t.Fatal("audio before timer event")
			}
			count++
			if _, err = d.feed(data, false); err != nil {
				t.Fatal(err)
			}
			for _, p := range d.samples {
				if p > 400 || p < -400 {
					voiced = true
					break
				}
			}
			d.samples = d.samples[:0]
			continue
		}
		var e struct {
			Type, State, Action, Text string
			Seconds                   int
		}
		if e0 := json.Unmarshal(data, &e); e0 != nil {
			t.Fatal(e0)
		}
		switch e.Type {
		case "timer":
			armed = e.Action == "start" && e.Seconds == 60
		case "tts":
			switch e.State {
			case "start":
				started = true
			case "stop":
				stopped = true
			case "sentence_start":
				reply += e.Text + " "
			}
		}
	}
	if err = <-done; err != nil || count < 10 || !voiced || !strings.Contains(reply, "1 минута") {
		t.Fatal(strings.TrimSpace(reply), count, voiced, err)
	}
	t.Logf("timer event and %d Opus packets with audible samples; %s", count, strings.TrimSpace(reply))
}
