import ast
import unittest
from pathlib import Path


class Window:
    def size(self, axis):
        return 200

    def __getitem__(self, slices):
        self.frames = slices[-1].stop - slices[-1].start
        return self

    def contiguous(self):
        return self

    def numpy(self):
        return range(self.frames * 300)


class TestStreamWindow(unittest.TestCase):
    def test_short_first_block(self):
        # Execute the real segmentation without initializing the phone-only worker.
        spec = ast.parse(Path(__file__).with_name('streaming.py').read_text())
        spec.body = [f for f in spec.body if isinstance(f, ast.FunctionDef) and f.name == 'blocks']
        env = {'voc': lambda x, *args: [x]}
        exec(compile(spec, 'streaming.py', 'exec'), env)
        blocks = env['blocks']
        self.assertEqual(len(next(blocks(Window()))), 40 * 300)
        mel = Window()
        it = blocks(mel, first_frames=30)
        first = next(it)
        self.assertEqual(len(first), 30 * 300)
        self.assertEqual(mel.frames, 30 + 28)
        self.assertEqual(len(first) + sum(map(len, it)), 200 * 300)
