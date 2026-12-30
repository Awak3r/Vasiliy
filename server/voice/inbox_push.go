package main

import (
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Only the watch-capable firmware receives unsolicited hints. Old firmware
// keeps the request/response inbox. The hint contains no audio or text.
// V2 boards may receive an OTA command in the reply to an empty watch.
func (b *bridge) waitStandby(c *websocket.Conn, hello *message, diagnostics, wakeLink, boardContact, otaV2 bool) (func(), error) {
	var subscribe chan struct{}
	var otaTicket uint64
	var done, joined chan struct{}
	var writing sync.Mutex
	put := func(s string) error {
		c.SetWriteDeadline(time.Now().Add(3 * time.Second))
		return c.WriteMessage(websocket.TextMessage, []byte(s))
	}
	cleanup := func() {
		if subscribe == nil {
			return
		}
		b.intercom.mu.Lock()
		b.intercom.wake = nil
		b.intercom.mu.Unlock()
		close(done)
		<-joined
	}
	for {
		c.SetReadDeadline(time.Now().Add(22 * time.Second))
		kind, p, err := c.ReadMessage()
		if err == nil && kind == websocket.BinaryMessage && wakeLink && subscribe != nil {
			answer := b.standbyWake(p)
			writing.Lock()
			c.SetWriteDeadline(time.Now().Add(3 * time.Second))
			err = c.WriteMessage(websocket.BinaryMessage, answer)
			writing.Unlock()
			if err == nil {
				continue
			}
		}
		if err != nil || kind != websocket.TextMessage || len(p) > 8<<10 {
			cleanup()
			return nil, errors.New("standby closed")
		}
		frame := string(p)
		if frame == "ota-ack" && otaV2 {
			if b.acknowledgeOtaTrigger(otaTicket, time.Now()) {
				log.Print("OTA: standby trigger acknowledged; awaiting bootstrap")
			}
			otaTicket = 0
			continue
		}
		watch := frame == "watch" || (diagnostics && strings.HasPrefix(frame, "watch d1 "))
		if watch && boardContact {
			b.board.standbyContact()
		}
		if diagnostics && watch {
			b.wakeDiag.record(frame, time.Now())
		}
		if frame != "inbox" && !watch {
			err = json.Unmarshal(p, hello)
			if err != nil {
				cleanup()
				return nil, err
			}
			return cleanup, nil
		}
		writing.Lock()
		b.intercom.mu.Lock()
		b.intercom.expire(time.Now())
		state := "empty"
		intercomBusy := b.intercom.state == "queued" || b.intercom.state == "sending"
		if b.intercom.state == "queued" {
			state = "ready"
		}
		if watch && subscribe == nil {
			subscribe, done, joined = make(chan struct{}, 1), make(chan struct{}), make(chan struct{})
			b.intercom.wake = subscribe
			go func() {
				defer close(joined)
				for {
					select {
					case <-done:
						return
					case <-subscribe:
						writing.Lock()
						select {
						case <-done:
							writing.Unlock()
							return
						default:
						}
						if b.intercom.status(time.Now()).State == "queued" && put("wake!") != nil {
							c.Close()
							writing.Unlock()
							return
						}
						writing.Unlock()
					}
				}
			}()
		}
		b.intercom.mu.Unlock()
		if watch && wakeLink {
			state += "2"
		} else if watch && diagnostics {
			state += "1"
		}
		trigger := false
		if watch && otaV2 && state == "empty2" && !intercomBusy && len(b.active) == 0 {
			if ticket := b.reserveOtaTrigger(time.Now()); ticket != 0 {
				otaTicket, state, trigger = ticket, "empty-ota2", true
			}
		}
		err = put(state)
		writing.Unlock()
		if err != nil {
			cleanup()
			return nil, err
		}
		if trigger {
			log.Printf("OTA: standby trigger sent; awaiting acknowledgement")
		}
	}
}
