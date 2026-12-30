import sys
import os
import threading
from http.server import HTTPServer

sys.path.append(os.getcwd())
import streaming
import speech_worker as sw
import gigaam_worker as gw


def serve():
    with HTTPServer(('127.0.0.1', 8793), gw.Handler) as asr, HTTPServer(('127.0.0.1', 8794), streaming.Handler) as tts:
        asr.recognizer = gw.sherpa_onnx.OfflineRecognizer.from_nemo_ctc(
            model='model.int8.onnx', tokens='tokens.txt', num_threads=2)
        tts.vad = sw.Detector()
        tts.voice = streaming.e
        # Exit if either serving loop stops so runit can restart both models.
        def recognize():
            try:
                asr.serve_forever()
            finally:
                os._exit(1)
        threading.Thread(target=recognize, daemon=True).start()
        print('ready', os.getpid(), flush=True)
        tts.serve_forever()


if __name__ == '__main__':
    serve()
