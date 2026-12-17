#!/usr/bin/env bash
# Local comparisons only: no real model, microphone, robot, or deployment.
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
export GOTOOLCHAIN=local GOMAXPROCS="${GOMAXPROCS:-4}"
turns="${VASILIY_OFFLINE_TURNS:-20}"
pcm_runs="${VASILIY_PCM_RUNS:-30}"
go version
ffmpeg -version | sed -n '1p'
printf 'revision: %s\n' "$(git rev-parse --short HEAD)"

(
  cd server/robot
  go test -mod=readonly -race -count=1 -run '^TestCodexFixtureReset$' .
  go test -mod=readonly -run '^$' -bench '^BenchmarkCodexFixtureLatency$' -benchtime=100x -count=3 .
)
(
  cd server/voice
  go test -mod=readonly -race -count=1 -v -run '^TestVAD(EndpointPauseMatrix|ShortUtteranceSilence|EarlyASRResumeMatrix)$' .
  VASILIY_OFFLINE_TURNS="$turns" go test -mod=readonly -count=1 -v -run '^TestOfflineVoice(Latency|AbortCapture)$' .
)
python3 scripts/bench_voice_pcm.py --runs "$pcm_runs"
