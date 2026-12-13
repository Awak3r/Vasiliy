"""Local, single-request GigaAM worker; audio never leaves memory."""

import array
from http.server import BaseHTTPRequestHandler, HTTPServer
import json

import sherpa_onnx


class Handler(BaseHTTPRequestHandler):
    def setup(self):
        self.request.settimeout(8)
        super().setup()

    def do_GET(self):
        if self.path != "/healthz":
            self.send_error(404)
            return
        self.reply({"ok": True})

    def do_POST(self):
        if self.path != "/transcribe":
            self.send_error(404)
            return
        try:
            size = int(self.headers.get("Content-Length", "0"))
        except ValueError:
            size = 0
        if not 0 < size <= 21 * 16000 * 2 or size % 2:
            self.send_error(400)
            return
        data = self.rfile.read(size)
        if len(data) != size:
            self.send_error(400)
            return
        pcm = array.array("h", data)
        stream = self.server.recognizer.create_stream()
        stream.accept_waveform(16000, [sample / 32768 for sample in pcm])
        self.server.recognizer.decode_stream(stream)
        self.reply({"text": stream.result.text})

    def reply(self, payload):
        data = json.dumps(payload, ensure_ascii=False).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *_):
        pass


if __name__ == "__main__":
    recognizer = sherpa_onnx.OfflineRecognizer.from_nemo_ctc(
        model="model.int8.onnx", tokens="tokens.txt", num_threads=1
    )
    with HTTPServer(("127.0.0.1", 8793), Handler) as server:
        server.recognizer = recognizer
        server.serve_forever()