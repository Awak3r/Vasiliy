import gain
import os, sys, time, torch, numpy as np
sys.path.append(os.getcwd())
import speech_worker as sw
torch._C._set_graph_executor_optimize(False)
torch.set_num_interop_threads(1)
clock = lambda: time.clock_gettime(time.CLOCK_BOOTTIME)
e = sw.Eugene()
m = e.model.packages[e.model.speaker_to_package['eugene']]
net = m.models[0]
voc = net.vocoder
# Split only the in-memory graph. The full model stays available for /speak.
g = net.forward.graph.copy()
pair = list(g.outputs())[0].node()
assert pair.kind() == 'prim::TupleConstruct'
n = pair.inputsAt(0).node()
assert n.kind() == 'prim::CallMethod' and n.inputsAt(0).node().s('name') == 'vocoder'
mel = n.inputsAt(1)
pair.replaceInput(0, mel)
n.destroy()
g.lint()
fn = torch._C._create_function_from_graph('mel_only', g)

class Front:

    def __getattr__(self, key):
        return getattr(net, key)

    def __call__(self, **kwargs):
        args = [kwargs[a.name] if a.name in kwargs else a.default_value for a in net.forward.schema.arguments[1:]]
        return fn(net, *args)
front = Front()

def blocks(mel, first_frames=40):
    if first_frames not in (30, 40):
        raise ValueError("unsupported first window")
    # Retain context on both sides and discard the overlap, 300 samples per frame.
    n = mel.size(-1)
    i = 0
    while i < n:
        end = min(n, i + (first_frames if i == 0 else 72))
        if n - end <= 12:
            end = n
        left = max(0, i - 28)
        right = min(n, end + 28)
        audio = voc(mel[:, :, left:right].contiguous(), 24000, 0.0, True)[0].numpy()
        yield audio[(i - left) * 300:(end - left) * 300]
        i = end

class Handler(sw.Handler):

    @torch.inference_mode()
    def do_POST(self):
        if self.path != '/stream':
            return super().do_POST()
        started = clock()
        sent = False
        try:
            size = int(self.headers.get('Content-Length', '0'))
            if not 0 < size <= 4096:
                raise ValueError()
            text = sw.spoken_text(self.rfile.read(size).decode())
            if not 0 < len(text) <= 180:
                raise ValueError()
            m.models[0] = front
            try:
                mel = e.model.apply_tts(text=text, speaker='eugene', sample_rate=24000).unsqueeze(0)
            finally:
                m.models[0] = net
            n = mel.size(-1)
            if not 0 < n <= 2000:
                raise ValueError()
            res = sw.soxr.ResampleStream(24000, 16000, 1, dtype='float32', quality='HQ')
            count = 0
            peak = 0
            first_frames = 30 if os.getenv("VOICE_SHORT_FIRST") == "1" else 40
            for block in blocks(mel, first_frames):
                count += len(block)
                last = count == n * 300
                wave = res.resample_chunk(block, last=last)
                if not np.isfinite(wave).all():
                    raise ValueError()
                if not len(wave):
                    continue
                peak = max(peak, float(np.max(np.abs(wave))))
                data = gain.pcm(wave)
                if not sent:
                    self.send_response(200)
                    self.send_header('Content-Length', str(n * 400))
                    self.end_headers()
                    sent = True
                    first = clock()
                self.wfile.write(data)
                self.wfile.flush()
            print('stream', round((first - started) * 1000), round((clock() - started) * 1000), n, round(peak, 3), flush=True)
        except Exception as ex:
            print('stream_error', type(ex).__name__, flush=True)
            self.close_connection = True
            if not sent:
                self.send_error(503)
