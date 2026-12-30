package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Only self-contained nature questions. Never hand arbitrary partial text to a model.
var previewQuestion = regexp.MustCompile(`^почему (?:(?:зимой |летом |осенью |весной )?(?:птицы|лёд|лед|реки|ветер|деревья|гром|кошки|снег|вода|звёзды|звезды|листья) (?:поют|тает|замерзают|шумит|растут|гремит|мурлыкают|хрустит(?: под ногами)?|замерзает|светятся|желтеют)|осенью желтеют листья|небо голубое ответь коротко)$`)
var previewID = regexp.MustCompile(`^[0-9a-f]{32}$`)

type previewKey struct{}
type isolatedAnswer struct {
	id, text string
	ready    chan struct{}
	reply    string
	ctx      context.Context
	start    time.Time
}

// The only owner of the ephemeral generator is the draft handler. A turn gets
// one chance to claim the pending request. Only the normal route can emit.
func previewRoutes(token string, next http.Handler, generate talk, recycle ...func()) http.Handler {
	var mu sync.Mutex
	var pending *isolatedAnswer
	slot := make(chan struct{}, 1)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Preview-ID")
		if r.URL.Path != "/v1/draft" {
			if r.URL.Path == "/v1/turn" && r.Method == "POST" && authorized(r, token) {
				mu.Lock()
				p := pending
				pending = nil
				mu.Unlock()
				if p != nil && p.id == id && time.Since(p.start) < 2*time.Second {
					r = r.WithContext(context.WithValue(r.Context(), previewKey{}, p))
				}
			}
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if !authorized(r, token) {
			w.WriteHeader(401)
			return
		}
		var v struct{ Text string }
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		d.DisallowUnknownFields()
		if r.Method != "POST" || !previewID.MatchString(id) || d.Decode(&v) != nil || d.Decode(new(any)) != io.EOF || !previewQuestion.MatchString(v.Text) {
			w.WriteHeader(400)
			return
		}
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
			if len(recycle) > 0 {
				defer recycle[0]()
			}
		default:
			w.WriteHeader(429)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		p := &isolatedAnswer{id, v.Text, make(chan struct{}), "", ctx, time.Now()}
		mu.Lock()
		pending = p
		mu.Unlock()
		defer func() {
			mu.Lock()
			if pending == p {
				pending = nil
			}
			mu.Unlock()
		}()
		var b strings.Builder
		err := generate(ctx, v.Text, true, func(delta string) error {
			if b.Len()+len(delta) > 8192 {
				return io.ErrShortBuffer
			}
			b.WriteString(delta)
			return ctx.Err()
		})
		if err == nil {
			p.reply = strings.TrimSpace(b.String())
		}
		close(p.ready)
		// The voice side owns this lease and closes it on abort, mismatch or playback completion.
		<-ctx.Done()
		w.WriteHeader(204)
	})
}
func confirmedAnswer(ctx context.Context, text string, eligible bool, emit func(string) error, normal func() error) error {
	p, _ := ctx.Value(previewKey{}).(*isolatedAnswer)
	if !eligible || p == nil || strings.TrimRight(strings.ToLower(strings.TrimSpace(text)), ".!?") != p.text {
		return normal()
	}
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return normal()
	case <-p.ctx.Done():
		return normal()
	case <-p.ready:
	}
	if p.reply == "" || p.ctx.Err() != nil {
		return normal()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	log.Print("preview confirmed")
	return emit(p.reply)
}
