package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func otaArmedRelease(minutes int) *otaRelease {
	return &otaRelease{from: "2.6.30", to: "2.6.31", sourceELF: strings.Repeat("a", 64), targetELF: strings.Repeat("b", 64), deadline: time.Now().Add(time.Duration(minutes) * time.Minute)}
}

func otaTestBridge(release *otaRelease) *bridge {
	return &bridge{deviceToken: "test", deviceID: "device", active: make(chan struct{}, 1), ota: release}
}

func dialOTAStandby(t *testing.T, srv *httptest.Server, capability string) (*websocket.Conn, int) {
	t.Helper()
	h := http.Header{"Authorization": {"Bearer test"}, "Device-Id": {"device"}, "Protocol-Version": {"1"}, "X-Voice-Standby": {"1"}, "X-Voice-Wake-Link": {"1"}, "X-Voice-Wake-Diag": {"1"}, "Client-Id": {"12345678-9abc-4def-8123-123456789abc"}}
	if capability != "" {
		h.Set("X-Voice-Ota", capability)
	}
	c, res, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/voice/ws", h)
	if err != nil {
		if res != nil && res.StatusCode == http.StatusTooManyRequests {
			res.Body.Close()
			return nil, res.StatusCode
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	return c, res.StatusCode
}

func otaFrame(t *testing.T, c *websocket.Conn, input, want string) {
	t.Helper()
	if err := c.WriteMessage(websocket.TextMessage, []byte(input)); err != nil {
		t.Fatal(err)
	}
	kind, data, err := c.ReadMessage()
	if err != nil || kind != websocket.TextMessage || string(data) != want {
		t.Fatalf("%q: got %q kind=%d error=%v; want %q", input, data, kind, err, want)
	}
}

func TestOTATriggerBoundedRetry(t *testing.T) {
	b := otaTestBridge(otaArmedRelease(20))
	now := time.Now()
	first := b.reserveOtaTrigger(now)
	if first == 0 || b.reserveOtaTrigger(now.Add(otaTriggerRetry-time.Millisecond)) != 0 {
		t.Fatal("missing reservation or retry storm")
	}
	second := b.reserveOtaTrigger(now.Add(otaTriggerRetry))
	at := now.Add(otaTriggerRetry + time.Millisecond)
	if second <= first || b.acknowledgeOtaTrigger(first, at) || !b.acknowledgeOtaTrigger(second, at) || b.acknowledgeOtaTrigger(second, at) {
		t.Fatal("missing retry or accepted stale/duplicate ACK")
	}
	if b.reserveOtaTrigger(at.Add(otaTriggerBootWait-time.Millisecond)) != 0 {
		t.Fatal("did not allow time to boot")
	}
	third := b.reserveOtaTrigger(at.Add(otaTriggerBootWait))
	if third == 0 || !b.acknowledgeOtaTrigger(third, at.Add(otaTriggerBootWait)) {
		t.Fatal("missing bounded retry after boot timeout")
	}
	if b.reserveOtaTrigger(at.Add(3*otaTriggerBootWait)) != 0 {
		t.Fatal("ACK budget exceeded")
	}
}

func TestOTAStandbyReconnectRetriesWithoutAck(t *testing.T) {
	b := otaTestBridge(otaArmedRelease(20))
	srv := httptest.NewServer(b.routes())
	defer srv.Close()
	first, code := dialOTAStandby(t, srv, "2")
	if code != 101 {
		t.Fatal(code)
	}
	otaFrame(t, first, "watch", "empty-ota2")
	first.Close() // Simulate a lost command or disconnect before ACK.
	// Advance only the test release's retry deadline; don't sleep 12 seconds.
	b.otaTrigger.mu.Lock()
	b.otaTrigger.next = time.Now().Add(-time.Millisecond)
	b.otaTrigger.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for {
		c, status := dialOTAStandby(t, srv, "2")
		if status == 101 {
			// An ACK on a fresh socket before it has received a command changes nothing.
			if err := c.WriteMessage(websocket.TextMessage, []byte("ota-ack")); err != nil {
				t.Fatal(err)
			}
			otaFrame(t, c, "watch", "empty-ota2")
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("old standby slot not released: %d", status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestOTATriggerInertStates(t *testing.T) {
	offered, closed := otaArmedRelease(20), otaArmedRelease(20)
	offered.offered.Store(true)
	closed.closed.Store(true)
	for name, release := range map[string]*otaRelease{"absent": nil, "past": otaArmedRelease(-1), "margin": otaArmedRelease(8), "offered": offered, "closed": closed} {
		t.Run(name, func(t *testing.T) {
			if otaTestBridge(release).reserveOtaTrigger(time.Now()) != 0 {
				t.Fatal("unsafe reservation")
			}
		})
	}
}

func TestOTAStandbyLegacyAndBusy(t *testing.T) {
	for _, capability := range []string{"", "1", "2"} {
		t.Run("capability="+capability, func(t *testing.T) {
			b := otaTestBridge(otaArmedRelease(20))
			if capability == "2" {
				b.active <- struct{}{}
			}
			srv := httptest.NewServer(b.routes())
			defer srv.Close()
			c, code := dialOTAStandby(t, srv, capability)
			if code != 101 {
				t.Fatal(code)
			}
			otaFrame(t, c, "inbox", "empty")
			otaFrame(t, c, "watch", "empty2")
			if capability == "2" {
				<-b.active
				if !b.intercom.put("fixture", time.Now()) {
					t.Fatal("could not queue intercom")
				}
				// The existing watch may get the unsolicited intercom notification first.
				_, data, err := c.ReadMessage()
				if err != nil || string(data) != "wake!" {
					t.Fatalf("intercom hint: %q %v", data, err)
				}
				otaFrame(t, c, "watch", "ready2")
				b.intercom.cancel(time.Now())
				otaFrame(t, c, "watch", "empty-ota2")
			}
		})
	}
}

func TestOTAStatusExposesScopedDeployPreflight(t *testing.T) {
	b := otaTestBridge(nil)
	b.active <- struct{}{}
	if !b.intercom.put("private test sentence", time.Now()) {
		t.Fatal("queue unavailable")
	}
	defer b.intercom.cancel(time.Now())
	w := httptest.NewRecorder()
	b.routes().ServeHTTP(w, httptest.NewRequest("GET", "/internal/ota-status", nil))
	var got struct {
		Phase    string
		Voice    bool   `json:"voice_active"`
		Intercom string `json:"intercom_state"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 || !got.Voice || got.Intercom != "queued" || got.Phase != "inactive" || strings.Contains(w.Body.String(), "private test sentence") {
		t.Fatalf("invalid preflight: %q, HTTP %d: %v", w.Body.String(), w.Code, err)
	}
}

func TestOTAStatusDistinguishesAckOfferAndExactBoot(t *testing.T) {
	b := otaTestBridge(otaArmedRelease(20))
	s := httptest.NewServer(b.routes())
	defer s.Close()
	c, code := dialOTAStandby(t, s, "2")
	if code != 101 {
		t.Fatal(code)
	}
	otaFrame(t, c, "watch", "empty-ota2")
	if err := c.WriteMessage(websocket.TextMessage, []byte("ota-ack")); err != nil {
		t.Fatal(err)
	}
	otaFrame(t, c, "watch", "empty2") // Barrier: preceding ACK was processed.
	status := func(want string) {
		t.Helper()
		r, err := s.Client().Get(s.URL + "/internal/ota-status")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var st struct {
			Phase string
			Acks  int `json:"trigger_acks"`
		}
		if err := json.NewDecoder(r.Body).Decode(&st); err != nil || r.StatusCode != 200 || st.Phase != want || st.Acks != 1 {
			t.Fatalf("status=%+v HTTP %d err=%v", st, r.StatusCode, err)
		}
	}
	bootstrap := func(v, elf string) bool {
		t.Helper()
		body := fmt.Sprintf(`{"board":{"name":"quandong-s3-dev"},"application":{"version":%q,"elf_sha256":%q}}`, v, elf)
		req, err := http.NewRequest("POST", s.URL+"/voice/bootstrap/test", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Device-Id", "device")
		r, err := s.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var reply map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&reply); err != nil || r.StatusCode != 200 {
			t.Fatal(r.StatusCode, err)
		}
		return len(reply["firmware"]) != 0
	}
	status("armed")
	if bootstrap(b.ota.from, b.ota.targetELF) {
		t.Fatal("offered to wrong source ELF")
	}
	status("armed")
	if !bootstrap(b.ota.from, b.ota.sourceELF) {
		t.Fatal("exact source did not receive offer")
	}
	status("offered")
	if bootstrap(b.ota.to, b.ota.sourceELF) {
		t.Fatal("offered to wrong target")
	}
	status("offered")
	if bootstrap(b.ota.to, b.ota.targetELF) {
		t.Fatal("re-offered after boot")
	}
	status("boot_confirmed")
}

func TestOTAStandbyRefreshesBoardContactWithoutRewritingDisk(t *testing.T) {
	b := otaTestBridge(nil)
	path := filepath.Join(t.TempDir(), "board.json")
	b.board.load(path, strings.Repeat("a", 64))
	b.board.bootstrap("quandong-s3-dev/2.6.30")
	before := b.board.read()
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(b.routes())
	defer srv.Close()
	c, code := dialOTAStandby(t, srv, "1")
	if code != 101 {
		t.Fatal(code)
	}
	otaFrame(t, c, "watch", "empty2")
	seen := b.board.read()
	if seen.LastSeen == nil || !seen.LastSeen.After(*before.LastSeen) || seen.Firmware != before.Firmware || seen.Connected {
		t.Fatalf("bad standby contact: %+v", seen)
	}
	new, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(old, new) {
		t.Fatalf("standby rewrote persisted status: %v", err)
	}
}

func TestOTABootMarkerIncludesExactELF(t *testing.T) {
	b := otaTestBridge(otaArmedRelease(20))
	var output bytes.Buffer
	old := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(old)
	r := httptest.NewRequest("POST", "/voice/bootstrap/test", strings.NewReader(fmt.Sprintf(`{"board":{"name":"quandong-s3-dev"},"application":{"version":%q,"elf_sha256":%q}}`, b.ota.to, b.ota.targetELF)))
	r.Header.Set("Device-Id", "device")
	b.routes().ServeHTTP(httptest.NewRecorder(), r)
	if !strings.Contains(output.String(), "OTA: boot reported version="+b.ota.to+" ELF matched sha256="+b.ota.targetELF+"\n") {
		t.Fatalf("missing durable boot marker: %s", output.String())
	}
}
