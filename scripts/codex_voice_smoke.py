"""Replay a WAV through the local robot and render its streamed reply (WSL)."""

import argparse
import base64
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import time
import urllib.request
import wave

from vosk import KaldiRecognizer, Model, SetLogLevel


def transcribe(model, path):
    with wave.open(str(path)) as audio:
        stt = KaldiRecognizer(model, audio.getframerate())
        words = []
        while chunk := audio.readframes(1600):
            if stt.AcceptWaveform(chunk):
                words.append(json.loads(stt.Result())["text"])
        words.append(json.loads(stt.FinalResult())["text"])
    return " ".join(filter(None, words))


def render(text, path):
    windows_path = subprocess.check_output(["wslpath", "-w", str(path)], text=True).strip()
    env = dict(os.environ, ROBOT_WAV=windows_path)
    env["WSLENV"] = ":".join(filter(None, (env.get("WSLENV"), "ROBOT_WAV")))
    script = r'''
    $ErrorActionPreference = 'Stop'
    Add-Type -AssemblyName System.Speech
    $text = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadToEnd()))
    $s = [System.Speech.Synthesis.SpeechSynthesizer]::new()
    try { $s.SelectVoice('Microsoft Irina Desktop'); $s.SetOutputToWaveFile($env:ROBOT_WAV); $s.Speak($text) }
    finally { $s.Dispose() }
    '''
    subprocess.run(["powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script],
                   input=base64.b64encode(text.encode()), env=env, check=True, timeout=15)
    with wave.open(str(path)) as audio:
        if not audio.getnframes():
            raise RuntimeError("TTS produced an empty WAV")
    return time.monotonic()


def reply(origin, transcript, reset, out):
    request = urllib.request.Request(origin + "/api/chat", json.dumps({"text": transcript, "reset": reset}).encode(),
                                     {"Origin": origin, "Content-Type": "application/json"})
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    started = time.monotonic()
    first = phrase = None
    answer, prefix = "", ""
    done = False
    with tempfile.TemporaryDirectory() as tmp, ThreadPoolExecutor(max_workers=1) as pool:
        head, tail = Path(tmp) / "head.wav", Path(tmp) / "tail.wav"
        audio = None
        with opener.open(request, timeout=55) as response:
            for line in response:
                event = json.loads(line)
                now = time.monotonic()
                if event["type"] == "error":
                    raise RuntimeError(event.get("text", "robot turn failed"))
                if event["type"] == "done":
                    done = True
                    break
                if event["type"] != "delta":
                    continue
                first = first or now
                answer += event["text"]
                sentence = re.search(r"[!?…。]+[»”\"]?(?:\s|$)|(?<!\d)\.[»”\"]?(?:\s|$)", answer)
                if audio is None and sentence and len(answer[:sentence.end()].split()) >= 2:
                    prefix = answer[:sentence.end()]
                    phrase = now
                    audio = pool.submit(render, prefix.strip(), head)
        if not done or not answer.strip():
            raise RuntimeError("robot stream ended without a reply")
        complete = time.monotonic()
        if audio is None:
            prefix, phrase = answer, complete
            audio = pool.submit(render, prefix.strip(), head)
        ready = audio.result()
        paths = [head]
        if remainder := answer[len(prefix):].strip():
            render(remainder, tail)
            paths.append(tail)
        with wave.open(str(out), "wb") as wav:
            for i, path in enumerate(paths):
                with wave.open(str(path)) as part:
                    if not i:
                        wav.setparams(part.getparams())
                    elif wav.getparams()[:3] != part.getparams()[:3]:
                        raise RuntimeError("TTS segments use different formats")
                    wav.writeframes(part.readframes(part.getnframes()))
    return answer, first-started, phrase-started, complete-started, ready-phrase, ready-started


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("wav", type=Path, nargs="+")
    p.add_argument("--origin", default="http://127.0.0.1:8791")
    p.add_argument("--out", type=Path, required=True)
    args = p.parse_args()
    if not re.fullmatch(r"http://127\.0\.0\.1:[0-9]{1,5}", args.origin):
        p.error("origin must be an IPv4 loopback HTTP URL")
    args.out.mkdir(parents=True, exist_ok=True)
    SetLogLevel(-1)
    model = Model(str(Path.home() / ".cache/xiaozhi-voice/vosk-model-small-ru-0.22"))
    with tempfile.TemporaryDirectory() as tmp:
        normalized = Path(tmp) / "input.wav"
        for i, source in enumerate(args.wav, 1):
            start = time.monotonic()
            subprocess.run(["ffmpeg", "-nostdin", "-v", "error", "-y", "-i", str(source), "-t", "30",
                            "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", str(normalized)], check=True, timeout=15)
            text = transcribe(model, normalized)
            stt = time.monotonic()-start
            if not text:
                raise RuntimeError(f"no speech found in {source}")
            output = args.out / f"codex-reply-{i}.wav"
            answer, first, phrase, complete, tts, ready = reply(args.origin, text, i == 1, output)
            print(json.dumps(dict(turn=i, transcript=text, reply=answer, stt_s=stt, first_text_s=first,
                                  first_phrase_s=phrase, text_done_s=complete, first_tts_s=tts,
                                  first_playable_wav_s=stt+ready, file=str(output)), ensure_ascii=False), flush=True)


if __name__ == "__main__":
    main()