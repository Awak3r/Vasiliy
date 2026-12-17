#!/usr/bin/env python3
"""Measure FFmpeg output readiness on synthetic PCM; never calls TTS or Opus."""

import argparse
import array
import json
import math
import shutil
import statistics
import subprocess
import sys
import tempfile
import time

INPUT_HZ = 22050
OUTPUT_HZ = 16000
PREFILL_BYTES = 4 * 960 * 2  # four 60-ms mono s16 frames


def fixture(seconds):
    pcm = array.array("h", (
        int(12000 * math.sin(2 * math.pi * 233 * i / INPUT_HZ)
            + 4000 * math.sin(2 * math.pi * 512 * i / INPUT_HZ))
        for i in range(INPUT_HZ * seconds)
    ))
    if sys.byteorder != "little":
        pcm.byteswap()
    return pcm.tobytes()


def measures_ms(values):
    ordered = sorted(values)
    return {
        "p50": round(statistics.median(ordered), 2),
        "p95": round(ordered[math.ceil(len(ordered) * .95) - 1], 2),
    }


def benchmark(ffmpeg, seconds, runs):
    command = [
        ffmpeg, "-nostdin", "-v", "error", "-f", "s16le", "-ar",
        str(INPUT_HZ), "-ac", "1", "-i", "pipe:0", "-t", "25", "-ar",
        str(OUTPUT_HZ), "-af", "volume=4dB,alimiter=limit=0.85:level=0:latency=1",
        "-f", "s16le", "pipe:1",
    ]
    first, whole, remaining = [], [], []
    # File-backed stdin avoids including writer-thread scheduling in the comparison.
    # The same process invocation yields both timestamps; this is not a server A/B.
    with tempfile.TemporaryFile() as source:
        source.write(fixture(seconds))
        source.seek(0)
        reference = subprocess.run(
            command, stdin=source, stdout=subprocess.PIPE, check=True, timeout=15,
        ).stdout
        for attempt in range(runs + 1):
            source.seek(0)
            started = time.perf_counter_ns()
            with subprocess.Popen(command, stdin=source, stdout=subprocess.PIPE) as child:
                prefix = child.stdout.read(PREFILL_BYTES)
                prefilled = time.perf_counter_ns()
                # Finish reading and obtain a bounded exit wait; always check the full bytes.
                tail = child.stdout.read()
                code = child.wait(timeout=15)
                finished = time.perf_counter_ns()
            if code or len(prefix) != PREFILL_BYTES or prefix + tail != reference:
                raise RuntimeError("unexpected FFmpeg status, prefix size or PCM output")
            if attempt:
                first.append((prefilled - started) / 1e6)
                whole.append((finished - started) / 1e6)
                remaining.append((finished - prefilled) / 1e6)
    return {
        "duration_s": seconds, "n": runs,
        "first_240ms_ready_ms": measures_ms(first),
        "whole_process_ms": measures_ms(whole),
        "remaining_after_240ms_ms": measures_ms(remaining),
        "byte_exact": True,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runs", type=int, default=20)
    parser.add_argument("--durations", type=int, nargs="+", default=[1, 5, 15])
    args = parser.parse_args()
    if not 1 <= args.runs <= 100 or any(not 1 <= n <= 25 for n in args.durations):
        parser.error("use 1–100 runs and durations of 1–25 seconds")
    ffmpeg = shutil.which("ffmpeg")
    if not ffmpeg:
        parser.error("ffmpeg not found")
    for seconds in args.durations:
        print(json.dumps(benchmark(ffmpeg, seconds, args.runs)), flush=True)


if __name__ == "__main__":
    main()
