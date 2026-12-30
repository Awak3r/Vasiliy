package main

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"
)

type speechKey struct{ text, mood, style, version string }
type recording struct {
	key     speechKey
	pcm     []int16
	created time.Time
}

// One slot per public phrase. Only the most recent rendition is useful.
type speechCache struct {
	mu    sync.Mutex
	clips map[string]recording
}

func publicPhrase(text string) bool {
	switch text {
	case "Сейчас посмотрю.", "В каком городе посмотреть погоду?",
		"Не расслышал. Повтори, пожалуйста.", "Не удалось проверить в интернете.",
		"Не удалось получить ответ. Попробуй ещё раз.", "Не получилось сформулировать ответ.",
		"Привет!", "Спокойной ночи!", "В одном часе 60 минут.", "В часе 60 минут.":
		return true
	}
	return false
}

func (c *speechCache) get(key speechKey, now time.Time) []int16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.clips[key.text]
	if !ok || r.key != key {
		return nil
	}
	if now.Sub(r.created) >= 30*time.Minute {
		delete(c.clips, key.text)
		return nil
	}
	// encodeAudio copies the samples into its own frame, never changing the clip.
	return r.pcm
}
func (c *speechCache) put(key speechKey, pcm []int16, now time.Time) {
	if !publicPhrase(key.text) || len(pcm) == 0 || len(pcm) > 4*16000 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.clips == nil {
		c.clips = make(map[string]recording)
	}
	key.text = strings.Clone(key.text)
	c.clips[key.text] = recording{key, pcm, now}
}

func (b *bridge) speech(ctx context.Context, text, mood string) ([]int16, error) {
	style := os.Getenv("VOICE_STYLE")
	if !publicPhrase(text) || os.Getenv("VOICE_WORKER") != "1" || os.Getenv("VOICE_CACHE") == "0" {
		return renderSpeech(ctx, text, mood, style)
	}
	return renderWithCache(ctx, speechKey{text, mood, style, os.Getenv("VOICE_CACHE_VERSION")}, &b.cache)
}
