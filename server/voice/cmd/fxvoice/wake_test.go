package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSealedWake(t *testing.T) {
	secret := "test-only-not-device-credentials-123456"
	calls := 0
	pcm := bytes.Repeat([]byte{0x36, 0x12}, 8000)
	longPCM := bytes.Repeat([]byte{0x78, 0x56}, 30720)
	commandPCM := bytes.Repeat([]byte{0x42, 0x12}, 44800)
	asr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		original, paddedSize := pcm, 21120
		if calls == 2 {
			original, paddedSize = longPCM, 64000
		} else if calls == 3 {
			original, paddedSize = commandPCM, 94720
		}
		body, err := io.ReadAll(r.Body)
		want := append(bytes.Clone(original), make([]byte, paddedSize-len(original))...)
		if r.URL.Path != "/transcribe" || r.ContentLength != int64(paddedSize) || err != nil || !bytes.Equal(body, want) {
			t.Errorf("unexpected ASR PCM: HTTP length %d, read length %d, error %v", r.ContentLength, len(body), err)
		}
		if calls == 1 {
			fmt.Fprint(w, `{"text":"Вася"}`)
		} else if calls == 2 {
			fmt.Fprint(w, `{"text":"Вася поставил таймер"}`)
		} else {
			fmt.Fprint(w, `{"text":"Вася, поставь таймер на минуту."}`)
		}
	}))
	defer asr.Close()
	h := wakeGate(secret, asr.URL+"/transcribe", http.NotFoundHandler())
	makeAE := func(scope string) cipher.AEAD {
		key := sha256.Sum256([]byte(scope + secret))
		b, _ := aes.NewCipher(key[:])
		a, _ := cipher.NewGCM(b)
		return a
	}
	seal := func(delta int64, source []byte) []byte {
		hdr := make([]byte, 20)
		hdr[0] = source[0]
		binary.LittleEndian.PutUint64(hdr[12:], uint64(time.Now().Unix()+delta))
		return makeAE("vasiliy-wake-in-v1:").Seal(hdr, hdr[:12], source, hdr)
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
	send(seal(-300, pcm), 401)
	bad := seal(0, pcm)
	bad[121] ^= 1
	send(bad, 401)
	if calls != 0 {
		t.Fatal("unauthenticated audio reached ASR")
	}
	request := seal(0, pcm)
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
	longRequest := seal(0, longPCM)
	longReply := send(longRequest, 200)
	v, e = a.Open(nil, longReply[:12], longReply[12:], longRequest[:20])
	if e != nil || !bytes.Equal(v, []byte{0}) {
		t.Fatalf("mention led to an activation: %v", e)
	}
	commandRequest := seal(0, commandPCM)
	commandReply := send(commandRequest, 200)
	v, e = a.Open(nil, commandReply[:12], commandReply[12:], commandRequest[:20])
	if e != nil || !bytes.Equal(v, []byte{2}) {
		t.Fatalf("missing one-minute timer command: %v", e)
	}
	send(commandRequest, 401)
	if calls != 3 {
		t.Fatalf("expected one ASR call per accepted request, got %d", calls)
	}
	request[0] ^= 1
	if _, e = a.Open(nil, reply[:12], reply[12:], request[:20]); e == nil {
		t.Fatal("unbound response")
	}
}
