package main

import (
	"encoding/json"
	"log"
	"os"
	"strings"
	"time"
)

const statusSpeakerTool = "self.get_device_status"
const setSpeakerTool = "self.audio_speaker.set_volume"
const volumeStatusBefore = 8011
const volumeSet = 8012
const volumeStatusAfter = 8013

type volumeOnce struct {
	path     string
	deadline time.Time
	step     int
}

func startVolumeOnce(path string, now time.Time) volumeOnce {
	if path == "" {
		return volumeOnce{}
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 48 || st.Mode().Perm()&0077 != 0 {
		return volumeOnce{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return volumeOnce{}
	}
	until, err := time.Parse(time.RFC3339, strings.TrimSpace(string(raw)))
	if err != nil || !now.Before(until) || until.Sub(now) > 20*time.Minute {
		return volumeOnce{}
	}
	return volumeOnce{path: path, deadline: until, step: volumeStatusBefore}
}

func (v volumeOnce) call() map[string]any {
	tool, args := statusSpeakerTool, map[string]int{}
	if v.step == volumeSet {
		tool = setSpeakerTool
		args["volume"] = 100
	}
	return map[string]any{"type": "mcp", "payload": map[string]any{"jsonrpc": "2.0", "id": v.step, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}}}
}

func (v *volumeOnce) accept(data []byte, now time.Time) bool {
	if v.step == 0 || !now.Before(v.deadline) {
		v.step = 0
		return false
	}
	var m struct {
		Payload struct {
			JSONRPC string
			ID      int
			Error   json.RawMessage
			Result  struct {
				IsError bool
				Content []struct{ Type, Text string }
			}
		}
	}
	if json.Unmarshal(data, &m) != nil || m.Payload.ID != v.step || m.Payload.JSONRPC != "2.0" {
		return false
	}
	r := m.Payload.Result
	if len(m.Payload.Error) != 0 || r.IsError || len(r.Content) != 1 || r.Content[0].Type != "text" {
		v.step = 0
		return false
	}
	text := r.Content[0].Text
	if v.step == volumeSet {
		if text != "true" {
			v.step = 0
			return false
		}
		v.step = volumeStatusAfter
		return true
	}
	var state struct {
		Speaker struct{ Volume *int } `json:"audio_speaker"`
	}
	if json.Unmarshal([]byte(text), &state) != nil || state.Speaker.Volume == nil || *state.Speaker.Volume < 0 || *state.Speaker.Volume > 100 {
		v.step = 0
		return false
	}
	if *state.Speaker.Volume == 100 {
		raw, _ := json.Marshal(struct {
			Volume     int       `json:"volume"`
			VerifiedAt time.Time `json:"verified_at"`
		}{100, now.UTC()})
		target := v.path + ".result"
		tmp := target + ".tmp"
		if err := os.WriteFile(tmp, raw, 0600); err == nil {
			if err = os.Rename(tmp, target); err == nil {
				os.Remove(v.path)
				log.Print("voice: speaker volume verified at 100")
			}
		}
		v.step = 0
		return false
	}
	if v.step == volumeStatusBefore {
		v.step = volumeSet
		return true
	}
	v.step = 0
	return false
}
