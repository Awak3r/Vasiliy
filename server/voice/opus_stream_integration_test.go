package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type opusPlaybackSentence struct {
	mood, text string
	duration   time.Duration
}

type opusPlaybackFixture struct {
	wire  *websocket.Conn
	stop  context.CancelFunc
	onset <-chan time.Time
	done  <-chan error
}

func opusPlaybackTransport(t *testing.T, sentences []opusPlaybackSentence) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("loopback playback requires FFmpeg")
	}
	t.Setenv("VOICE_WORKER", "1")
	t.Setenv("VOICE_STYLE", "expressive")
	sounds := make(map[string][]byte)
	var ndjson bytes.Buffer
	e := json.NewEncoder(&ndjson)
	for _, s := range sentences {
		n := int(s.duration * 22050 / time.Second)
		pcm := offlineTone(22050, n)
		blob, err := binary.Append(nil, binary.LittleEndian, pcm)
		if err != nil {
			t.Fatal(err)
		}
		sounds[s.text] = blob
		e.Encode(map[string]string{"type": "emotion", "emotion": s.mood})
		e.Encode(map[string]string{"type": "delta", "text": s.text})
	}
	e.Encode(map[string]string{"type": "done"})
	old := client
	client = &http.Client{Timeout: 4 * time.Second, Transport: offlineTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var body []byte
		switch {
		case r.URL.Host == "127.0.0.1:8790" && r.URL.Path == "/v1/turn":
			body = ndjson.Bytes()
		case r.URL.Host == "127.0.0.1:8794" && r.URL.Path == "/speak":
			q, err := io.ReadAll(io.LimitReader(r.Body, 1024))
			if err != nil {
				return nil, err
			}
			body = sounds[string(q)]
			if len(body) == 0 {
				return nil, fmt.Errorf("unknown fixture sentence %q", q)
			}
		default:
			return nil, fmt.Errorf("offline playback rejected %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}
	t.Cleanup(func() { client = old })
}

func opusPlaybackConnect(t *testing.T, bridge *bridge) opusPlaybackFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	start := make(chan time.Time, 1)
	end := make(chan error, 1)
	exited := make(chan struct{})
	up := websocket.Upgrader{HandshakeTimeout: 3 * time.Second}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(exited)
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			end <- err
			return
		}
		defer c.Close()
		s := session{conn: c, id: "offline-opus", bridge: bridge}
		start <- time.Now()
		end <- s.respond(ctx, "Синтетическая реплика.", nil)
	}))
	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		cancel()
		server.Close()
		if resp != nil {
			resp.Body.Close()
		}
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	t.Cleanup(func() {
		cancel()
		conn.Close()
		server.Close()
		select {
		case <-exited:
		case <-time.After(time.Second):
			t.Error("playback fixture did not exit")
		}
	})
	return opusPlaybackFixture{conn, cancel, start, end}
}

type opusPlaybackTrace struct {
	controls    []string
	atStart     time.Time
	pkts        [][]byte
	packetTimes []time.Time
}

func opusPlaybackRead(t *testing.T, fixture opusPlaybackFixture, cancelAfter int) opusPlaybackTrace {
	t.Helper()
	var trace opusPlaybackTrace
	for {
		kind, buf, err := fixture.wire.ReadMessage()
		at := time.Now()
		if err != nil {
			if cancelAfter > 0 && len(trace.pkts) > 0 && errors.Is(<-fixture.done, context.Canceled) {
				return trace
			}
			t.Fatalf("playback read: %v, controls=%q packets=%d", err, trace.controls, len(trace.pkts))
		}
		if kind == websocket.BinaryMessage {
			trace.pkts = append(trace.pkts, bytes.Clone(buf))
			trace.packetTimes = append(trace.packetTimes, at)
			if cancelAfter > 0 && len(trace.pkts) == cancelAfter {
				fixture.stop()
			}
			continue
		}
		var msg struct{ Type, State, Emotion, Text string }
		if err := json.Unmarshal(buf, &msg); err != nil {
			t.Fatal(err)
		}
		switch msg.Type {
		case "llm":
			trace.controls = append(trace.controls, "mood:"+msg.Emotion)
		case "tts":
			trace.controls = append(trace.controls, fmt.Sprintf("%s:%s", msg.State, msg.Text))
			if msg.State == "start" {
				trace.atStart = at
			}
			if msg.State == "sentence_start" {
				trace.controls = append(trace.controls, fmt.Sprintf("packet_index:%d", len(trace.pkts)))
			}
			if msg.State == "stop" {
				if cancelAfter > 0 {
					t.Fatal("canceled playback reported normal stop")
				}
				if err := <-fixture.done; err != nil {
					t.Fatal(err)
				}
				return trace
			}
		}
	}
}

func opusPlaybackReference(t *testing.T, sentences []opusPlaybackSentence) ([][]byte, []int) {
	t.Helper()
	var packets [][]byte
	var bounds []int
	for _, s := range sentences {
		bounds = append(bounds, len(packets))
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		pcm, err := renderSpeech(ctx, s.text, s.mood, "expressive")
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if err := encodeAudio(pcm, func(p []byte) error { packets = append(packets, bytes.Clone(p)); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	return packets, bounds
}

func TestOpusPlaybackWireContract(t *testing.T) {
	sentences := []opusPlaybackSentence{
		{"happy", "Коротко.", 170 * time.Millisecond},
		{"serious", "Более длинный ответ.", 970 * time.Millisecond},
	}
	opusPlaybackTransport(t, sentences)
	want, bounds := opusPlaybackReference(t, sentences)
	fixture := opusPlaybackConnect(t, &bridge{})
	trace := opusPlaybackRead(t, fixture, 0)
	if !slices.EqualFunc(want, trace.pkts, bytes.Equal) {
		t.Fatalf("wire packets differ from sequential reference: got %d, want %d", len(trace.pkts), len(want))
	}
	wantControls := []string{"mood:thinking", "start:", "mood:happy", "sentence_start:Коротко.", "packet_index:0", "mood:serious", "sentence_start:Более длинный ответ.", fmt.Sprintf("packet_index:%d", bounds[1]), "stop:"}
	if !slices.Equal(trace.controls, wantControls) {
		t.Fatalf("playback order got %q, want %q", trace.controls, wantControls)
	}
	// Measure application receipt in one process. Tolerate scheduler jitter:
	// the tail needs sustained 60ms pacing, not a precise interpacket gap.
	gotPrime := trace.packetTimes[0].Sub(trace.atStart)
	if trace.atStart.IsZero() || gotPrime < 45*time.Millisecond {
		t.Fatalf("missing 60ms priming wait: %s", gotPrime)
	}
	if len(trace.packetTimes) < 8 {
		t.Fatal("fixture did not span a paced tail")
	}
	gotTail := trace.packetTimes[len(trace.packetTimes)-1].Sub(trace.packetTimes[3])
	if wantTail := time.Duration(len(trace.packetTimes)-4) * 50 * time.Millisecond; gotTail < wantTail {
		t.Fatalf("paced tail compressed: %s < %s", gotTail, wantTail)
	}
	t.Logf("packets=%d priming=%s first-four-span=%s paced-tail=%s", len(trace.pkts), gotPrime, trace.packetTimes[3].Sub(trace.packetTimes[0]), gotTail)
}

func TestOpusPlaybackContextCancel(t *testing.T) {
	opusPlaybackTransport(t, []opusPlaybackSentence{{"neutral", "Длинный ответ.", 2400 * time.Millisecond}})
	fixture := opusPlaybackConnect(t, &bridge{})
	trace := opusPlaybackRead(t, fixture, 4)
	// The first four are already queued during the priming burst. At most a
	// few packets may arrive before the cancellation is observed.
	if span := trace.packetTimes[3].Sub(trace.packetTimes[0]); span > 150*time.Millisecond {
		t.Fatalf("first four packets not delivered as a priming burst: %s", span)
	}
	if len(trace.pkts) >= 12 {
		t.Fatalf("cancellation didn't stop the paced tail: %d packets", len(trace.pkts))
	}
}

func TestOpusPlaybackSyntheticTiming(t *testing.T) {
	raw := os.Getenv("VASILIY_OPUS_TIMING_TURNS")
	if raw == "" {
		t.Skip("set VASILIY_OPUS_TIMING_TURNS to enable synthetic timings")
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 30 {
		t.Fatalf("invalid VASILIY_OPUS_TIMING_TURNS %q", raw)
	}
	for _, d := range []time.Duration{170 * time.Millisecond, 6 * time.Second} {
		t.Run(d.String(), func(t *testing.T) {
			values := make([]time.Duration, 0, n)
			for range n {
				t.Run("sample", func(t *testing.T) {
					opusPlaybackTransport(t, []opusPlaybackSentence{{"neutral", "Длинный ответ.", d}})
					fixture := opusPlaybackConnect(t, &bridge{})
					cancelAfter := 0
					if d > time.Second {
						cancelAfter = 4
					}
					trace := opusPlaybackRead(t, fixture, cancelAfter)
					values = append(values, trace.packetTimes[0].Sub(<-fixture.onset))
				})
			}
			if len(values) != n {
				t.Fatalf("incomplete timing run: %d/%d", len(values), n)
			}
			slices.Sort(values)
			t.Logf("response_start_to_first_opus duration=%s n=%d p50=%.3fms p95=%.3fms", d, n, float64(values[(n*50+99)/100-1])/float64(time.Millisecond), float64(values[(n*95+99)/100-1])/float64(time.Millisecond))
		})
	}
}
