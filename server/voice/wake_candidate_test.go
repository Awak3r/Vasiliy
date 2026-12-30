package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"xiaozhi/voice/internal/wake"
)

func TestWakeCandidate(t *testing.T) {
	for _, s := range []string{"вася", "Вась!", "василий", "Васька", "Васёк", "Васек", "Эй, Вася!"} {
		if !wake.Name(s) {
			t.Error(s)
		}
	}
	for _, s := range []string{"", "Ася", "вас", "Ваня", "Василиса", "это Вася", "где Василий", "Вася пошёл домой", "Васька спит", "вас я", "квас", "Вася? Кто там?"} {
		if wake.Name(s) {
			t.Error(s)
		}
	}
	called := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called++; fmt.Fprint(w, `{"text":"Вася"}`) }))
	defer srv.Close()
	for _, n := range []int{0, 80, 32001} {
		if hit, err := checkWakePCM(context.Background(), srv.URL, make([]int16, n)); hit || err == nil {
			t.Fatal(n)
		}
	}
	if called != 0 {
		t.Fatal("invalid audio sent")
	}
	if hit, err := checkWakePCM(context.Background(), srv.URL, make([]int16, 16000)); !hit || err != nil {
		t.Fatal(hit, err)
	}
}
