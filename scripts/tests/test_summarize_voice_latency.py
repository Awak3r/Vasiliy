import importlib.util
import json
import pathlib
import unittest

path = pathlib.Path(__file__).resolve().parents[1] / "summarize_voice_latency.py"
spec = importlib.util.spec_from_file_location("timing", path)
timing = importlib.util.module_from_spec(spec)
spec.loader.exec_module(timing)


class TimingSummaryTest(unittest.TestCase):
    def test_ignores_missing_duration_and_groups_routes(self):
        groups = timing.report([
            "2026/12/17 00:00:00 robot_latency service=robot path=chat transport=warm outcome=ok first_validated_us=20 first_output_us=30",
            "2026/12/17 00:00:01 robot_latency service=robot path=chat transport=warm outcome=ok first_validated_us=-1 first_output_us=70",
            "robot_latency path=fast_fact transport=none outcome=ok first_output_us=3",
            "voice_latency asr=preview backend=ok outcome=complete asr_request_ms=na last_speech_to_capture_ms=720",
        ])
        self.assertEqual(groups[0]["stages"]["first_validated_us"], {"n": 1, "p50": 20, "p95": 20})
        self.assertEqual(groups[0]["stages"]["first_output_us"], {"n": 2, "p50": 50, "p95": 70})
        self.assertEqual(groups[1]["group"], ("robot", "fast_fact", "none", "ok"))
        self.assertEqual(groups[2]["group"], ("voice", "preview", "ok", "complete"))
        self.assertNotIn("asr_request_ms", groups[2]["stages"])

    def test_never_echoes_unknown_fields_or_labels(self):
        groups = timing.report([
            "arbitrary non-trace log line",
            "voice_latency asr=unexpected-place backend=private-url outcome=unknown-word raw_ms=99 unrelated=secret turn_ms=1000",
        ])
        self.assertEqual(groups[0]["group"], ("voice", "unknown", "unknown", "unknown"))
        self.assertEqual(groups[0]["stages"], {"turn_ms": {"n": 1, "p50": 1000, "p95": 1000}})
        for word in ("private", "unexpected", "secret", "arbitrary"):
            self.assertNotIn(word, json.dumps(groups))


if __name__ == "__main__":
    unittest.main()
