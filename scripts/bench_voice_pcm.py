#!/usr/bin/env python3
"""Offline benchmark of renderSpeech's PCM post-processing (no TTS, Opus or board).

python3 scripts/bench_voice_pcm.py --runs 30
python3 scripts/bench_voice_pcm.py --runs 30 --native-rate  # numpy + soxr
Each case first warms both paths, then interleaves runs. Times include pipe I/O
and FFmpeg process startup/shutdown. --native-rate also times peak normalization
and the worker's first resample. No speech, external sources, or credentials.
"""
import argparse
from array import array
import hashlib
import json
import math
import os
import platform
import random
import resource
import shutil
import statistics
import subprocess
import sys
import time

RATES = {"neutral": 22050, "warm": 21200, "sleepy": 20400,
         "curious": 23150, "excited": 23600}
FILTER = "volume=4dB,alimiter=limit=0.85:level=0:latency=1"


def fixture(hz, seconds):
    # Deterministic envelope with a pause, harmonics and short plosive-like peaks.
    vals = []
    for n in range(round(hz * seconds)):
        t = n / hz
        envelope = min(1.0, t * 70, (seconds - t) * 45)
        envelope *= 0.04 if 0.38 < t % 0.85 < 0.50 else 1.0
        x = sum(a * math.sin(2 * math.pi * f * t) for a, f in
                [(0.68, 185), (0.22, 370), (0.20, 1133), (0.11, 4643)])
        click = 0.27 * math.exp(-180 * (t % 0.23)) * math.sin(2 * math.pi * 6701 * t)
        vals.append(envelope * (x + click))
    return vals


def to_pcm(vals):
    peak = max(abs(x) for x in vals)
    samples = array("h", (int(x * 23500 / peak) for x in vals))
    if sys.byteorder != "little":
        samples.byteswap()
    return samples.tobytes()


def samples(buf):
    out = array("h")
    out.frombytes(buf)
    if sys.byteorder != "little":
        out.byteswap()
    return out


def report_pcm(buf):
    x = samples(buf)
    if not x or not any(x):
        raise ValueError("missing voiced PCM")
    return {"samples": len(x), "seconds": round(len(x) / 16000, 6),
            "rms_pcm": round(math.sqrt(sum(i*i for i in x) / len(x)), 2),
            "peak_pcm": max(abs(i) for i in x),
            "saturated_samples": sum(i == 32767 or i == -32768 for i in x),
            "sha256": hashlib.sha256(buf).hexdigest()}


def compare(ref, alt):
    a, b = samples(ref), samples(alt)
    noise = sum((x-y)**2 for x, y in zip(a, b))
    power = sum(x*x for x in a[:min(len(a), len(b))])
    return {"byte_exact": ref == alt, "length_delta_samples": len(b)-len(a),
            "snr_db_common_prefix": None if noise == 0 else round(10*math.log10(power/noise), 2)}


def rank_stats(values):
    ordered = sorted(values)
    return {"n":len(values), "min_ms":round(ordered[0], 3),
            "p50_ms":round(statistics.median(ordered), 3),
            "p95_ms":round(ordered[math.ceil(len(ordered)*0.95)-1], 3),
            "max_ms":round(ordered[-1], 3)}


def run_ffmpeg(ffmpeg, pcm, hz, single):
    cmd = [ffmpeg, "-nostdin", "-v", "error"]
    if single:
        cmd += ["-filter_threads", "1"]
    cmd += ["-f", "s16le", "-ar", str(hz), "-ac", "1", "-i", "pipe:0",
            "-t", "25", "-ar", "16000", "-af", FILTER, "-f", "s16le", "pipe:1"]
    return subprocess.run(cmd, input=pcm, stdout=subprocess.PIPE,
                          stderr=None, check=True, timeout=30).stdout


def child_cpu_ms():
    u = resource.getrusage(resource.RUSAGE_CHILDREN)
    return (u.ru_utime + u.ru_stime) * 1000


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--style", action="append", choices=RATES, help="limit to one or more styles")
    p.add_argument("--runs", type=int, default=10, help="trials per treatment per rate")
    p.add_argument("--seconds", type=float, default=1.2, help="length of synthetic utterance")
    p.add_argument("--native-rate", action="store_true",
                   help="also compare 24 kHz source with no first resampling (numpy, soxr)")
    a = p.parse_args()
    if not (1 <= a.runs <= 500 and 0.12 <= a.seconds <= 10):
        p.error("runs must be 1..500, seconds must be 0.12..10")
    ffmpeg = shutil.which("ffmpeg")
    if not ffmpeg:
        p.error("ffmpeg required")
    if a.native_rate:
        try:
            import numpy as np
            import soxr
        except ImportError:
            p.error("--native-rate requires numpy and python-soxr")
        native = np.asarray(fixture(24000, a.seconds), dtype=np.float32)

        def pcm_for(direct):
            # Match speech_worker.Eugene peak normalization of ONE synthesized segment.
            x = native if direct else soxr.resample(native, 24000, 22050)
            return (x * (23500 / float(np.max(np.abs(x))))).astype("<i2").tobytes()
    else:
        prepared = to_pcm(fixture(22050, a.seconds))

        def pcm_for(_):
            return prepared

    rng = random.Random(20261217)
    result = {"scope": "synthetic mono signal; no model, Opus, network or speaker",
              "timed": "prep from float32 waveform + ffmpeg" if a.native_rate else "ffmpeg only",
              "ffmpeg": subprocess.check_output([ffmpeg,"-version"], text=True).splitlines()[0],
              "platform": platform.system() + " " + platform.machine(), "runs": a.runs,
              "seconds": a.seconds, "cpu_affinity_count": len(os.sched_getaffinity(0)) if
              hasattr(os, "sched_getaffinity") else os.cpu_count(), "cases": {}}
    if a.native_rate:
        result["numpy_version"], result["soxr_version"] = np.__version__, soxr.__version__
    ok = True
    # Startup probe is NOT subtracted from the timings: it has no PCM/filter graph.
    cli = []
    for j in range(a.runs + 1):
        start = time.perf_counter_ns()
        subprocess.run([ffmpeg, "-version"], check=True, stdout=subprocess.PIPE, timeout=30)
        if j:
            cli.append((time.perf_counter_ns() - start)/1e6)
    result["version_command_only"] = rank_stats(cli)
    for mood in dict.fromkeys(a.style or RATES):
        rate = RATES[mood]
        modes = ["current", "single_filter_thread"]
        if a.native_rate:
            modes.append("single_filter_thread_native24")
        times = {mode: [] for mode in modes}
        cpu_times = {mode: [] for mode in modes}
        outputs = {}
        for j in range(a.runs + 1):
            order = modes.copy()
            rng.shuffle(order)
            for mode in order:
                direct = mode.endswith("native24")
                # Preserve the original style pitch/tempo ratio; round only the FFmpeg clock.
                hz = round(24000 * rate / 22050) if direct else rate
                start = time.perf_counter_ns()
                cpu0 = child_cpu_ms()
                pcm = pcm_for(direct)
                out = run_ffmpeg(ffmpeg, pcm, hz, single=(mode != "current"))
                elapsed = (time.perf_counter_ns() - start)/1e6
                if not j:
                    outputs[mode] = out
                else:
                    if outputs[mode] != out:
                        raise RuntimeError(f"nondeterministic PCM: {mood} {mode}")
                    times[mode].append(elapsed)
                    cpu_times[mode].append(child_cpu_ms() - cpu0)
        cases = {mode: {"elapsed": rank_stats(times[mode]), "ffmpeg_cpu":rank_stats(cpu_times[mode]),
                        "pcm": report_pcm(outputs[mode]),
                        "vs_current": compare(outputs["current"], outputs[mode])} for mode in modes}
        ok &= cases["single_filter_thread"]["vs_current"]["byte_exact"]
        result["cases"][mood] = cases
    if platform.system() == "Linux":
        result["max_child_rss_kib_any_ffmpeg_process"] = resource.getrusage(resource.RUSAGE_CHILDREN).ru_maxrss
    print(json.dumps(result, ensure_ascii=False, indent=2))
    if not ok:
        sys.exit("single-filter-thread treatment differs: do not assume equivalence")


if __name__ == "__main__":
    main()
