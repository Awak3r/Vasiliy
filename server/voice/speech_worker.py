"""One active XiaoZhi session; reset the Silero state at every listen/start."""
import re
from http.server import BaseHTTPRequestHandler, HTTPServer

import numpy as np
import onnxruntime as rt
import soxr
import torch
from num2words import num2words


def spoken_text(text):
    text = re.sub(r'(?<!\w)[−-](?=\d)', 'минус ', text)
    text = text.replace('°C', ' градусов Цельсия').replace('°С', ' градусов Цельсия')
    return re.sub(r'\d+', lambda n: num2words(int(n[0]), lang='ru')
                  if len(n[0]) <= 9 else '', text)


class Eugene:
    def __init__(self):
        torch.set_num_threads(1)
        self.model = torch.package.PackageImporter('voice.pt').load_pickle('tts_models', 'model')
        self.speak('Привет!')

    @torch.inference_mode()
    def speak(self, text):
        # Bound inference memory on one CPU. The Go bridge expects mono PCM at 22050 Hz.
        words = spoken_text(text).split()
        pcm = bytearray()
        while words and len(pcm) < 25 * 44100:
            part = words.pop(0)
            while words and len(part) + len(words[0]) < 140:
                part += ' ' + words.pop(0)
            if len(part) > 180:
                raise ValueError('Unpronounceable token')
            wave = self.model.apply_tts(text=part, speaker='eugene', sample_rate=24000)
            samples = soxr.resample(wave.numpy(), 24000, 22050)
            peak = float(np.max(np.abs(samples)))
            if not np.isfinite(peak) or peak < 0.001:
                raise ValueError('Invalid waveform')
            pcm.extend((samples * (23500 / peak)).astype('<i2').tobytes())
        return pcm[:25 * 44100]


class Detector:
    def __init__(self):
        opt = rt.SessionOptions()
        opt.intra_op_num_threads = opt.inter_op_num_threads = 1
        self.net = rt.InferenceSession('silero.onnx', opt, providers=['CPUExecutionProvider'])
        self.reset()

    def reset(self):
        self.state = np.zeros((2, 1, 128), np.float32)
        self.buffer = np.zeros(64, np.float32)
        self.active = False

    def feed(self, data):
        pcm = np.frombuffer(data, dtype='<i2').astype(np.float32) / 32768
        self.buffer = np.concatenate((self.buffer, pcm))
        detected = False
        while self.buffer.size >= 576:
            inputs = {'input': self.buffer[:576][None, :], 'state': self.state,
                      'sr': np.array(16000, dtype=np.int64)}
            prob, self.state = self.net.run(None, inputs)
            self.buffer = self.buffer[512:]
            self.active = prob.item() >= (0.35 if self.active else 0.5)
            detected |= self.active
        return detected or self.active


class Handler(BaseHTTPRequestHandler):
    def setup(self):
        self.request.settimeout(3)
        super().setup()

    def do_GET(self):
        if self.path == '/healthz':
            self.reply(b'ok')
        else:
            self.send_error(404)

    def do_POST(self):
        try:
            size = int(self.headers.get('Content-Length', '0'))
        except ValueError:
            size = 0
        if not 0 < size <= 4096:
            self.send_error(400)
            return
        data = self.rfile.read(size)
        if len(data) != size:
            self.send_error(400)
        elif self.path in ('/start', '/vad') and size % 2 == 0:
            if self.path == '/start':
                self.server.vad.reset()
            self.reply(b'1' if self.server.vad.feed(data) else b'0')
        elif self.path == '/speak':
            text = ' '.join(data.decode().split())
            if not 0 < len(text) <= 600:
                self.send_error(400)
                return
            try:
                audio = self.server.voice.speak(text)
            except (ValueError, RuntimeError, AssertionError):
                self.send_error(503)
                return
            self.reply(audio)
        else:
            self.send_error(400)

    def reply(self, body):
        self.send_response(200)
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_):
        pass


if __name__ == '__main__':
    with HTTPServer(('127.0.0.1', 8794), Handler) as server:
        server.vad = Detector()
        server.voice = Eugene()
        server.serve_forever()