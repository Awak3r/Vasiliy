package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSealedWake(t *testing.T) {
	secret := "test-only-not-device-credentials-123456"
	calls := 0
	asr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/transcribe" || r.ContentLength != 16000 {
			t.Error("unexpected ASR input")
		}
		fmt.Fprint(w, `{"text":"Вася"}`)
	}))
	defer asr.Close()
	h := wakeGate(secret, asr.URL+"/transcribe", http.NotFoundHandler())
	makeAE := func(scope string) cipher.AEAD {
		key := sha256.Sum256([]byte(scope + secret))
		b, _ := aes.NewCipher(key[:])
		a, _ := cipher.NewGCM(b)
		return a
	}
	seal := func(delta int64) []byte {
		hdr := make([]byte, 20)
		binary.LittleEndian.PutUint64(hdr[12:], uint64(time.Now().Unix()+delta))
		return makeAE("vasiliy-wake-in-v1:").Seal(hdr, hdr[:12], make([]byte, 16000), hdr)
	}
	send := func(body []byte, want int) []byte {
		r := httptest.NewRequest("POST", "/voice/wake", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/octet-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
		timing := w.Header().Get("X-Voice-Wake-Timing")
		if want == 200 {
			var asrMS, gateMS int64
			if _, err := fmt.Sscanf(timing, "%d,%d", &asrMS, &gateMS); err != nil || asrMS < 0 || gateMS < asrMS {
				t.Fatalf("invalid timing %q", timing)
			}
		} else if timing != "" {
			t.Fatalf("unexpected timing on %d", want)
		}
		return w.Body.Bytes()
	}
	send([]byte("Вася"), 400)
	send(seal(-300), 401)
	bad := seal(0)
	bad[121] ^= 1
	send(bad, 401)
	if calls != 0 {
		t.Fatal("unauthenticated audio reached ASR")
	}
	request := seal(0)
	reply := send(request, 200)
	send(request, 401)
	if calls != 1 || len(reply) != 29 {
		t.Fatal(calls, len(reply))
	}
	a := makeAE("vasiliy-wake-out-v1:")
	v, e := a.Open(nil, reply[:12], reply[12:], request[:20])
	if e != nil || !bytes.Equal(v, []byte{1}) {
		t.Fatal(e)
	}
	request[0] ^= 1
	if _, e = a.Open(nil, reply[:12], reply[12:], request[:20]); e == nil {
		t.Fatal("unbound response")
	}
}
