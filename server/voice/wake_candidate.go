package main

import (
	"context"
	"errors"
	"xiaozhi/voice/internal/wake"
)

// Laboratory only. No listener or audio capture. The production board must not
// upload idle speech without an explicit decision about transport and privacy.
func checkWakePCM(ctx context.Context, endpoint string, pcm []int16) (bool, error) {
	if len(pcm) < 16000/5 || len(pcm) > 2*16000 {
		return false, errors.New("invalid wake clip length")
	}
	text, err := transcribeGigaAM(ctx, endpoint, pcm)
	if err != nil {
		return false, err
	}
	return wake.Name(text), nil
}
