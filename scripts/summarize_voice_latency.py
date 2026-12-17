#!/usr/bin/env python3
"""Summarize only allowlisted timing fields from Vasiliy's opt-in trace lines."""

import argparse
from collections import defaultdict
import json
import math
import re
import statistics
import sys

ROBOT_PATHS = {"text", "chat", "fast_fact", "web", "clarify", "memory", "pcm"}
ROBOT_TRANSPORTS = {"none", "cold", "warm"}
VOICE_ASRS = {"none", "direct", "vosk", "final", "preview", "preview_fallback", "preview_cancelled", "short"}
OUTCOMES = {"ok", "fallback", "error", "canceled", "cancelled", "timeout",
            "complete", "completed", "aborted", "replaced", "interrupted", "failed", "disconnected"}
VOICE_BACKENDS = {"none", "pending", "ok", "error"}
ROBOT_FIELDS = {
    "dispatch_us", "app_ready_us", "thread_ready_us", "turn_accepted_us",
    "first_validated_us", "first_output_us", "backend_done_us", "total_us",
}
VOICE_FIELDS = {
    "last_speech_to_capture_ms", "asr_after_capture_ms", "asr_request_ms",
    "backend_to_first_sentence_ms", "first_sentence_to_tts_ready_ms",
    "tts_ready_to_first_useful_write_ms", "last_speech_to_first_write_ms",
    "last_speech_to_first_useful_write_ms", "opus_write_span_ms", "turn_ms",
}
MARKER = re.compile(r"(?:^|\s)(robot_latency|voice_latency)\s(?=\w+=)")


def documented(value, choices):
    return value if value in choices else "unknown"


def report(lines):
    groups = {}
    for line in lines:
        match = MARKER.search(line)
        if not match:
            continue
        tokens = dict(token.split("=", 1) for token in line[match.end():].split() if "=" in token)
        outcome = documented(tokens.get("outcome"), OUTCOMES)
        if match.group(1) == "robot_latency":
            label = ("robot", documented(tokens.get("path"), ROBOT_PATHS),
                     documented(tokens.get("transport"), ROBOT_TRANSPORTS), outcome)
            allowed = ROBOT_FIELDS
        else:
            label = ("voice", documented(tokens.get("asr"), VOICE_ASRS),
                     documented(tokens.get("backend"), VOICE_BACKENDS), outcome)
            allowed = VOICE_FIELDS
        group = groups.setdefault(label, {"turns": 0, "stages": defaultdict(list)})
        group["turns"] += 1
        for name in sorted(allowed):
            value = tokens.get(name, "")
            if not (value.isascii() and value.isdecimal() and len(value) <= 12):
                continue  # -1 and 'na' are missing, not zero milliseconds.
            group["stages"][name].append(int(value))
    result = []
    for label, group in sorted(groups.items()):
        stages = {}
        for name, values in group["stages"].items():
            values.sort()
            stages[name] = {
                "n": len(values), "p50": statistics.median(values),
                "p95": values[math.ceil(len(values) * 0.95) - 1],
            }
        result.append({"group": label, "turns": group["turns"], "stages": stages})
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("file", nargs="?", default="-", help="trace log file or stdin")
    args = parser.parse_args()
    if args.file == "-":
        result = report(sys.stdin)
    else:
        with open(args.file, encoding="utf-8", errors="replace") as source:
            result = report(source)
    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
