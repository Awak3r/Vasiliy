"""Generate synthetic Russian wake-word fixtures and check frontend input."""

import argparse
import json
from array import array
from pathlib import Path
import subprocess
import wave

from pymicro_features import MicroFrontend
import torch


CASES = {
    'wake': ('Эй, Вася!', 'Эй, Вася, ты тут?', 'Эй, Вася, сколько времени?'),
    'reject': ('Вася уже ушёл.', 'Эй, Ваня!', 'Эй, Ася!', 'Эй, Васян!', 'Эй, слушай.', 'Вась, ты тут?'),
}


def features(path):
    frontend = MicroFrontend()
    count = 0
    with wave.open(str(path)) as clip:
        assert (clip.getframerate(), clip.getnchannels(), clip.getsampwidth()) == (16000, 1, 2)
        pcm = clip.readframes(clip.getnframes())
    while len(pcm) >= 320:
        frame = frontend.process_samples(pcm[:480])
        if not 0 < frame.samples_read <= min(len(pcm), 480) // 2:
            raise RuntimeError('invalid frontend consumption')
        pcm = pcm[2 * frame.samples_read:]
        if len(frame.features):
            if len(frame.features) != 40:
                raise RuntimeError('unexpected frontend width')
            count += 1
    if not count:
        raise RuntimeError('no feature frames')
    return count


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('model', type=Path)
    parser.add_argument('output', type=Path)
    args = parser.parse_args()
    args.output.mkdir(parents=True, exist_ok=False)
    torch.set_num_threads(4)
    model = torch.package.PackageImporter(str(args.model)).load_pickle('tts_models', 'model')
    cases = []
    for speaker in ('aidar', 'eugene', 'xenia'):
        split = 'train' if speaker != 'xenia' else 'synthetic_holdout'
        for label, texts in CASES.items():
            for index, text in enumerate(texts, 1):
                with torch.inference_mode():
                    sound = model.apply_tts(text=text, speaker=speaker, sample_rate=24000)
                pcm = array('h', (sound.clamp(-1, 1) * 32767).short().tolist()).tobytes()
                name = f'{speaker}-{label}-{index}.wav'
                path = args.output / name
                subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-f', 's16le', '-ar', '24000', '-ac', '1',
                                '-i', 'pipe:0', '-af', 'adelay=300,apad=pad_dur=0.3', '-ar', '16000', str(path)],
                               input=pcm, check=True, timeout=15)
                cases.append(dict(file=name, speaker=speaker, split=split, label=label, text=text,
                                  frames=features(path)))
    (args.output / 'manifest.json').write_text(json.dumps(cases, ensure_ascii=False, indent=2)+'\n', encoding='utf-8')
    print(f'{len(cases)} WAV files, {sum(c["frames"] for c in cases)} feature frames')


if __name__ == '__main__':
    main()