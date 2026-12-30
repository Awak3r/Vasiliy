#!/usr/bin/env python3
"""Exercise the compiled C++ wake detector on licensed, externally labeled PCM.

Each filename's stem is the spoken label; an optional '--speaker' suffix
identifies a separate recording. Use mono signed PCM16 LE, 16 kHz.
Acoustic variants are stress checks, not independent utterances.
"""
import argparse
import array
import json
from pathlib import Path
import random
import struct
import subprocess
import sys


NAMES = {'вася', 'вась', 'василий', 'васька', 'васёк', 'васек'}


def variants(data):
    samples = array.array('h')
    samples.frombytes(data)
    if sys.byteorder != 'little':
        samples.byteswap()
    rng = random.Random(37)
    silence = [0] * 8000
    return {
        'original': [*silence, *samples, *silence],
        'quiet': [*silence, *(round(x * .2) for x in samples), *silence],
        'room_noise': [max(-32768, min(32767, x + rng.randrange(-160, 161)))
                       for x in (*silence, *samples, *silence)],
    }


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument('detector', type=Path)
    ap.add_argument('pcm', type=Path)
    args = ap.parse_args()
    paths = sorted(args.pcm.glob('*.pcm'))
    labels = [p.stem.split('--', 1)[0].casefold() for p in paths]
    if not any(w in NAMES for w in labels) or not any(w not in NAMES for w in labels):
        ap.error('expected both target and non-target labeled PCM clips')
    results = []
    for p, label in zip(paths, labels):
        data = p.read_bytes()
        if not data or len(data) % 2:
            ap.error(f'invalid PCM16 file: {p.name}')
        for variant, xs in variants(data).items():
            packet = struct.pack(f'<I{len(xs)}h', len(xs), *xs)
            out = subprocess.run([args.detector.resolve()], input=packet, stdout=subprocess.PIPE,
                                 check=True, timeout=5).stdout.decode().strip()
            count = int(out)
            if count < 0:
                raise ValueError(f'negative detection count: {p.name}')
            results.append({'clip': p.stem, 'expected': label in NAMES, 'variant': variant, 'count': count})
    summary = {}
    for variant in ('original', 'quiet', 'room_noise'):
        group = [r for r in results if r['variant'] == variant]
        summary[variant] = {'hits': sum(r['expected'] and r['count'] == 1 for r in group),
                            'positives': sum(r['expected'] for r in group),
                            'false_triggers': sum(not r['expected'] and r['count'] > 0 for r in group),
                            'negatives': sum(not r['expected'] for r in group),
                            'duplicate': sum(r['count'] > 1 for r in group)}
    print(json.dumps({'unique_recordings': len(paths), 'summary': summary, 'results': results}, ensure_ascii=False))


if __name__ == '__main__':
    main()
