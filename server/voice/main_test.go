package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestVoiceEndpoint(t *testing.T) {
	file := os.Getenv("VOICE_TEST_PCM")
	if file == "" {
		t.Skip("requires test fixture and deployed endpoint")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]int16, len(data)/2+16000)
	for i := 0; i < len(data)/2; i++ {
		pcm[i] = int16(binary.LittleEndian.Uint16(data[2*i:]))
	}
	key := os.Getenv("DEVICE_TOKEN")
	h := http.Header{"Authorization": {"Bearer " + key}, "Device-Id": {"c4:9e:7e:3a:62:34"}, "Protocol-Version": {"1"}}
	req, err := http.NewRequest("POST", "https://awak3r.ru/voice/bootstrap/"+key, strings.NewReader("{}"))
	if err != nil {
		t.Fatal("bootstrap request invalid")
	}
	req.Header = h.Clone()
	res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal("bootstrap failed")
	}
	var setup struct {
		Websocket struct {
			URL, Token string
			Version    int
		}
	}
	err = json.NewDecoder(res.Body).Decode(&setup)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 || setup.Websocket.Version != 1 || setup.Websocket.URL != "wss://awak3r.ru/voice/ws" || setup.Websocket.Token != key {
		t.Fatal("invalid bootstrap reply", res.StatusCode)
	}
	c, _, err := websocket.DefaultDialer.Dial(setup.Websocket.URL, h)
	if err != nil {
		t.Fatal(err)
	}
	checkVoiceReply(t, c, pcm)
}

func checkVoiceReply(t *testing.T, c *websocket.Conn, pcm []int16) {
	t.Helper()
	var err error
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(60 * time.Second))
	if err = c.WriteJSON(map[string]any{"type": "hello", "version": 1, "transport": "websocket", "audio_params": map[string]any{"format": "opus", "sample_rate": 16000, "channels": 1, "frame_duration": 60}}); err != nil {
		t.Fatal(err)
	}
	var hello message
	if err = c.ReadJSON(&hello); err != nil || hello.Type != "hello" || hello.Audio.Rate != 16000 {
		t.Fatalf("invalid hello: %v", err)
	}
	if err = c.WriteJSON(map[string]string{"type": "listen", "state": "start", "mode": "auto"}); err != nil {
		t.Fatal(err)
	}
	// Measure the round trip from the last loud input frame, excluding the fixture's trailing silence.
	last := 0
	for i, v := range pcm {
		if v > 400 || v < -400 {
			last = i / 960
		}
	}
	var end time.Time
	packet := 0
	decoder, err := newDecoder(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer decoder.close()
	// Read concurrently: otherwise the fixture's silence imposes a false
	// latency floor even when the reply is already waiting in the socket.
	sent := make(chan error, 1)
	go func() {
		err := encodeAudio(pcm, func(p []byte) error {
			time.Sleep(60 * time.Millisecond)
			if packet == last {
				end = time.Now()
			}
			packet++
			return c.WriteMessage(websocket.BinaryMessage, p)
		})
		if err != nil {
			c.Close()
		}
		sent <- err
	}()
	var firstVoice time.Time
	frames := 0
	var stt, reply string
	started := false
	var face []string
	for {
		kind, data, err := c.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.BinaryMessage {
			if !started {
				t.Fatal("binary audio before tts start")
			}
			if firstVoice.IsZero() {
				if _, err := decoder.feed(data, false); err != nil {
					t.Fatal(err)
				}
				for _, v := range decoder.samples {
					if v > 400 || v < -400 {
						firstVoice = time.Now()
						break
					}
				}
				decoder.samples = decoder.samples[:0]
			}
			frames++
			continue
		}
		var e struct{ Type, State, Text, Emotion string }
		if err = json.Unmarshal(data, &e); err != nil {
			t.Fatal(err)
		}
		if e.Type == "stt" {
			stt = e.Text
			face = append(face, "stt")
		}
		if e.Type == "llm" {
			face = append(face, e.Emotion)
		}
		if e.Type == "tts" && e.State == "start" {
			started = true
			face = append(face, "speaking")
		}
		if e.Type == "tts" && e.State == "sentence_start" {
			if strings.ContainsAny(e.Text, "[]") || len(face) == 0 || face[len(face)-1] == "speaking" {
				t.Fatal("missing face or leaked marker", e.Text)
			}
			reply = strings.TrimSpace(reply + " " + e.Text)
		}
		if e.Type == "tts" && e.State == "stop" {
			break
		}
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if end.IsZero() || !firstVoice.After(end) {
		t.Fatal("missing or premature voice")
	}
	t.Logf("last_input_to_voiced_opus_ms=%d", firstVoice.Sub(end).Milliseconds())
	wantFace := "stt,thinking,speaking,neutral"
	validInput := strings.Contains(stt, "час")
	if os.Getenv("VOICE_TEST_DIRECT") == "1" {
		wantFace = "thinking,speaking,neutral"
		validInput = stt == ""
	}
	validReply := strings.Contains(reply, "60") || strings.Contains(strings.ToLower(reply), "шестьдесят")
	if mood := os.Getenv("VOICE_TEST_MOOD"); mood != "" {
		wantFace = "stt,thinking,speaking," + mood
		word := os.Getenv("VOICE_TEST_WORD")
		validInput = word != "" && strings.Contains(stt, word)
		validReply = reply != "" && !strings.Contains(reply, "Не удалось")
	}
	if !validInput || !validReply || frames < 10 {
		t.Fatalf("stt=%q reply=%q frames=%d", stt, reply, frames)
	}
	if got := strings.Join(face, ","); got != wantFace {
		t.Fatalf("face events: %s", got)
	}
	t.Logf("STT: %s; reply: %s; Opus packets: %d; face events: %v", stt, reply, frames, face)
}

// Run against a disposable loopback robot instance with memory disabled.
func TestMoodVoice(t *testing.T) {
	if speechRate("neutral", "expressive") != 22050 || speechRate("happy", "") != 22050 || speechRate("happy", "expressive") <= 22050 || speechRate("sleepy", "expressive") >= 22050 || speechRate("neutral", "warm") >= 22050 {
		t.Fatal("unexpected speech rate")
	}
}

func TestVoiceSamples(t *testing.T) {
	dir := os.Getenv("SAMPLE_DIR")
	if dir == "" {
		t.Skip("needs local Piper")
	}
	for _, style := range []string{"standard", "warm", "expressive"} {
		var audio []int16
		for _, phrase := range [][2]string{{"happy", "Ух ты, с первой попытки! Красавчик!"}, {"worried", "Ты сам-то как? Всё в порядке?"}, {"sleepy", "Спокойной ночи. До завтра."}} {
			pcm, err := renderSpeech(context.Background(), phrase[1], phrase[0], style)
			if err != nil || len(pcm) < 1600 {
				t.Fatalf("%s %v", style, err)
			}
			audio = append(audio, pcm...)
			audio = append(audio, make([]int16, 4800)...)
		}
		data, err := binary.Append(nil, binary.LittleEndian, audio)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(dir+"/"+style+".pcm", data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFaceSpeechPreview(t *testing.T) {
	token := os.Getenv("FACE_PREVIEW_TOKEN")
	if token == "" {
		t.Skip("requires isolated robot and Piper")
	}
	b := bridge{robotToken: token}
	for _, q := range []string{"Вась, я разбил телефон и порезал руку.", "Вася, скажи, что гордишься мной, а потом шутливо подмигни.", "Сначала возмутись несправедливостью судьи, а потом предложи серьёзно разобрать матч."} {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		packets := 0
		err := b.streamInput(ctx, "http://127.0.0.1:18790/v1/turn", q, nil, func(text, mood string) error {
			if strings.ContainsAny(text, "[]") {
				return fmt.Errorf("leaked face tag")
			}
			pcm, err := renderSpeech(ctx, text, mood, "expressive")
			if err != nil {
				return err
			}
			t.Logf("%s: %s", mood, text)
			return encodeAudio(pcm, func(p []byte) error {
				if len(p) > 0 {
					packets++
				}
				return nil
			})
		})
		cancel()
		if err != nil || packets == 0 {
			t.Fatalf("%v packets=%d", err, packets)
		}
		t.Logf("%d Opus packets", packets)
	}
}

func TestApprovedFaces(t *testing.T) {
	const names = "neutral happy surprised thinking sleepy sad angry skeptical proud wink worried embarrassed excited serious curious confused laughing relaxed"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, m := range strings.Fields(names) {
			fmt.Fprintf(w, `{"type":"emotion","emotion":"%s"}
{"type":"delta","text":"Да."}
`, m)
		}
		fmt.Fprintln(w, `{"type":"done"}`)
	}))
	defer server.Close()
	var got []string
	err := (&bridge{}).streamInput(context.Background(), server.URL, "Привет", nil, func(s, mood string) error {
		if s != "Да." {
			t.Error(s)
		}
		got = append(got, mood)
		return nil
	})
	if err != nil || strings.Join(got, " ") != names {
		t.Fatalf("%v: %v", got, err)
	}
}

func TestEmotionStaysWithPhrase(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Robot-Face") != "1" {
			t.Error("missing face negotiation")
		}
		fmt.Fprintln(w, `{"type":"emotion","emotion":"surprised"}
{"type":"delta","text":"Ого!"}
{"type":"emotion","emotion":"happy"}
{"type":"delta","text":"Ты справился! Молодец."}
{"type":"emotion","emotion":"invalid"}
{"type":"delta","text":"Дальше?"}
{"type":"done"}`)
	}))
	defer server.Close()
	var got []string
	err := (&bridge{}).streamInput(context.Background(), server.URL, "Привет", nil, func(s, mood string) error { got = append(got, mood+":"+s); return nil })
	if err != nil || strings.Join(got, "|") != "surprised:Ого!|happy:Ты справился!|happy:Молодец.|neutral:Дальше?" {
		t.Fatalf("%v: %v", got, err)
	}
}

func TestAnswerEmitsFirstSentenceBeforeDone(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `{"type":"delta","text":"Да, помогу."}`)
		fmt.Fprintln(w, `{"type":"delta","text":" Давай начнём"}`)
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		fmt.Fprintln(w, `{"type":"delta","text":" с простого"}`)
		fmt.Fprintln(w, `{"type":"done"}`)
	}))
	defer server.Close()
	var got []string
	err := (&bridge{}).streamInput(ctx, server.URL, "Поможешь?", nil, func(s, _ string) error {
		got = append(got, s)
		if len(got) == 1 {
			close(release)
		}
		return nil
	})
	if err != nil || len(got) != 2 || got[0] != "Да, помогу." || got[1] != "Давай начнём с простого" {
		t.Fatalf("chunks=%q err=%v", got, err)
	}
}

func TestDirectAudioRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var samples [2]int16
		if r.Header.Get("Content-Type") != "application/octet-stream" || binary.Read(r.Body, binary.LittleEndian, &samples) != nil || samples != [2]int16{-20, 34} {
			t.Error("incorrect raw voice input")
		}
		fmt.Fprintln(w, `{"type":"delta","text":"Да."}`)
		fmt.Fprintln(w, `{"type":"done"}`)
	}))
	defer server.Close()
	var got string
	err := (&bridge{}).streamInput(context.Background(), server.URL, "", []int16{-20, 34}, func(s, _ string) error { got += s; return nil })
	if err != nil || got != "Да." {
		t.Fatalf("%q %v", got, err)
	}
}

func TestGigaAMRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var samples []int16 = make([]int16, 2)
		if r.Method != "POST" || binary.Read(r.Body, binary.LittleEndian, samples) != nil || samples[0] != -123 || samples[1] != 456 {
			t.Error("invalid PCM request")
			http.Error(w, "invalid", 400)
			return
		}
		fmt.Fprintln(w, `{"text":"Вась, привет"}`)
	}))
	defer server.Close()
	got, err := transcribeGigaAM(context.Background(), server.URL, []int16{-123, 456})
	if got != "Вась, привет" || err != nil {
		t.Fatalf("got %q, %v", got, err)
	}
}

type otaRecorder struct {
	*httptest.ResponseRecorder
	ends   []int
	cancel context.CancelFunc
}

func (w *otaRecorder) Flush() {
	w.ends = append(w.ends, w.Body.Len())
	w.ResponseRecorder.Flush()
	if w.cancel != nil {
		w.cancel()
	}
}

func TestOTAPacedDownload(t *testing.T) {
	url := "https://example.test/voice/firmware/test"
	image := strings.Repeat("a", 8192) + "tail"
	o := otaRelease{url: url, image: []byte(image), deadline: time.Now().Add(time.Minute)}
	for _, abort := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest("GET", url, nil).WithContext(ctx)
		req.SetPathValue("key", "test")
		w := &otaRecorder{ResponseRecorder: httptest.NewRecorder()}
		want, ends := image, "[4096 8192 8196]"
		if abort {
			w.cancel = cancel
			want = image[:4096]
			ends = "[4096]"
		}
		o.download(w, req)
		cancel()
		if fmt.Sprint(w.ends) != ends || w.Body.String() != want || w.Header().Get("Content-Length") != "8196" {
			t.Fatalf("abort=%t flushed=%v size=%d", abort, w.ends, w.Body.Len())
		}
	}
}

func TestOTAResume(t *testing.T) {
	url := "https://example.test/voice/firmware/test"
	o := otaRelease{url: url, image: []byte("abcdefgh"), deadline: time.Now().Add(time.Minute)}
	get := func(offset, tag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", url, nil)
		req.SetPathValue("key", "test")
		if offset != "" {
			req.Header.Set("Range", offset)
		}
		if tag != "" {
			req.Header.Set("If-Match", tag)
		}
		w := httptest.NewRecorder()
		o.download(w, req)
		return w
	}
	full := get("", "")
	tag := full.Header().Get("ETag")
	if len(tag) != 66 || full.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatal("no strong resume validator")
	}
	w := get("bytes=3-", tag)
	if w.Code != 206 || w.Header().Get("Content-Range") != "bytes 3-7/8" || w.Header().Get("Content-Length") != "5" || w.Header().Get("ETag") != tag || full.Body.String()[:3]+w.Body.String() != "abcdefgh" {
		t.Fatal("wrong resume")
	}
	if get("bytes=3-", `"stale"`).Code != 412 {
		t.Fatal("mixed releases")
	}
	for _, v := range []string{"bytes=8-", "bytes=-1", "bytes=0-1,4-", "bytes=+1-"} {
		if get(v, tag).Code != 416 {
			t.Fatalf("accepted %s", v)
		}
	}
}

func TestOTAReleaseWindow(t *testing.T) {
	const elf = "abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcd"
	o := &otaRelease{url: "https://example.test/voice/firmware/test", from: "2.6.6", to: "2.6.7", sourceELF: elf, targetELF: "target", deadline: time.Now().Add(15 * time.Minute)}
	ask := func(version, hash string) bool {
		req := httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"board":{"name":"quandong-s3-dev"},"application":{"version":%q,"elf_sha256":%q}}`, version, hash)))
		reply := map[string]any{}
		o.offer(httptest.NewRecorder(), req, reply)
		return reply["firmware"] != nil
	}
	if ask("2.6.6", "wrong") || ask("2.6.5", elf) || !ask("2.6.6", elf) || ask("2.6.6", elf) {
		t.Fatal("wrong source or repeated offer")
	}
	if ask("2.6.7", "wrong") || o.closed.Load() {
		t.Fatal("false confirmation")
	}
	if ask("2.6.7", "target") || !o.closed.Load() {
		t.Fatal("did not close")
	}
	o = &otaRelease{from: "2.6.6", to: "2.6.7", sourceELF: elf, deadline: time.Now().Add(-time.Minute)}
	if ask("2.6.6", elf) {
		t.Fatal("expired release")
	}
}

func TestOTAOfferPreservesVoice(t *testing.T) {
	b := &bridge{deviceToken: "private-device-key", deviceID: "test-device", endpoint: "wss://example.test/voice/ws",
		ota: &otaRelease{url: "https://example.test/voice/firmware/private-release-key", image: []byte("signed image"), from: "2.6.5", to: "2.6.6", targetELF: "expected", deadline: time.Now().Add(15 * time.Minute)}}
	for _, tc := range []struct {
		board, version, device string
		status                 int
		offer                  bool
	}{
		{"quandong-s3-dev", "2.6.4", "test-device", 200, false},
		{"quandong-s3-dev", "2.6.5", "test-device", 200, true},
		{"quandong-s3-dev", "2.6.6", "test-device", 200, false},
		{"other", "2.6.5", "test-device", 200, false},
		{"quandong-s3-dev", "2.6.5", "other", 404, false},
	} {
		body := fmt.Sprintf(`{"board":{"name":%q},"application":{"version":%q}}`, tc.board, tc.version)
		req := httptest.NewRequest("POST", "/voice/bootstrap/private-device-key", strings.NewReader(body))
		req.Header.Set("Device-Id", tc.device)
		res := httptest.NewRecorder()
		b.routes().ServeHTTP(res, req)
		if tc.offer && !strings.Contains(res.Body.String(), `"version":"2.6.6"`) {
			t.Fatal("wrong OTA version")
		}
		if res.Code != tc.status || (strings.Contains(res.Body.String(), `"firmware"`) != tc.offer) || (res.Code == 200 && !strings.Contains(res.Body.String(), b.endpoint)) {
			t.Fatalf("case %+v: %d %s", tc, res.Code, res.Body)
		}
	}
	for _, key := range []string{"private-release-key", "wrong"} {
		res := httptest.NewRecorder()
		b.routes().ServeHTTP(res, httptest.NewRequest("GET", "https://example.test/voice/firmware/"+key, nil))
		if key == "wrong" && res.Code != 404 || key != "wrong" && (res.Code != 200 || res.Body.String() != "signed image" || res.Header().Get("Content-Length") != "12") {
			t.Fatalf("download: %d %v %q", res.Code, res.Header(), res.Body)
		}
	}
}

func TestSlowPreviewUsesOneDecode(t *testing.T) {
	calls := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- struct{}{}
		if len(calls) == 1 {
			time.Sleep(2100 * time.Millisecond)
		}
		fmt.Fprint(w, `{"text":"сколько минут в часе"}`)
	}))
	defer server.Close()
	d := &decoder{silero: true}
	d.samples = make([]int16, 16000)
	d.voiced, d.quiet = 9000, 5760
	var draft earlyASR
	draft.observe(t.Context(), server.URL, d, true)
	d.quiet += 5760
	text, err := draft.finish(t.Context(), server.URL, d)
	if text != "сколько минут в часе" || err != nil || len(calls) != 1 {
		t.Fatalf("reply=%q err=%v decodes=%d", text, err, len(calls))
	}
}

func TestPreviewAfterPause(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var draft earlyASR
	defer draft.clear()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"text":"samples %d"}`, r.ContentLength/2)
	}))
	defer server.Close()
	d := &decoder{silero: true}
	d.samples = make([]int16, 16000)
	d.voiced = 9000
	d.quiet = 5760
	draft.observe(ctx, server.URL, d, true)
	if draft.done == nil {
		t.Fatal("didn't start")
	}
	d.quiet = 0
	draft.observe(ctx, server.URL, d, true)
	if draft.done != nil {
		t.Fatal("transcript survived speech resuming")
	}
	d.samples = make([]int16, 24000)
	d.quiet = 5760
	draft.observe(ctx, server.URL, d, true)
	d.samples = append(d.samples, make([]int16, 5760)...)
	d.quiet += 5760
	text, err := draft.finish(ctx, server.URL, d)
	if err != nil || text != "samples 24000" {
		t.Fatalf("%q %v", text, err)
	}
	draft.observe(ctx, server.URL, d, false)
	if draft.done != nil {
		t.Fatal("manual")
	}
}

func TestSileroEnd(t *testing.T) {
	var c capture
	for range 5 {
		if c.detect(960, true, true) {
			t.Fatal("early stop")
		}
	}
	for range 8 {
		if c.detect(960, true, false) {
			t.Fatal("cut off brief pause")
		}
	}
	if c.detect(960, true, true) {
		t.Fatal("cut off resumed speech")
	}
	for range 11 {
		if c.detect(960, true, false) {
			t.Fatal("early end")
		}
	}
	if !c.detect(960, true, false) {
		t.Fatal("missed end")
	}
	c = capture{}
	for range 100 {
		c.detect(960, false, false)
	}
	if c.detect(960, false, false) {
		t.Fatal("manual mode")
	}
}

func TestEndOfSpeech(t *testing.T) {
	var turn capture
	quiet := make([]int16, 960)
	speech := make([]int16, 960)
	for i := range speech {
		speech[i] = 1000
	}
	for range 16 {
		if turn.add(quiet, true) {
			t.Fatal("silence alone ended a turn early")
		}
	}
	for range 5 {
		if turn.add(speech, true) {
			t.Fatal("cut off speech")
		}
	}
	for range 11 {
		if turn.add(quiet, true) {
			t.Fatal("cut off pause")
		}
	}
	if !turn.add(quiet, true) {
		t.Fatal("did not end after trailing silence")
	}
}
