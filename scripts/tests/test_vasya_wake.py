from pathlib import Path
import unittest

class WakeRouting(unittest.TestCase):
    def test_idle_only_no_preroll(self):
        root=Path(__file__).resolve().parents[2]/'main'
        afe=(root/'audio/engines/afe_audio_engine.cc').read_text()
        handler=afe.split('void AfeAudioEngine::HandleWakeWordResult')[1].split('int model_index')[0]
        self.assertIn('result->vad_state == VAD_SPEECH', handler)
        self.assertIn('CanCaptureWake()',handler)
        self.assertNotIn('VasyaDetector',afe)
        local=(root/'wake_request.cc').read_text()
        self.assertIn('HandleToggleChatEvent();',local)
        self.assertIn('CanReceiveIntercom()',local)
        self.assertIn('wake_epoch_',local)
        self.assertNotIn('EncodeWakeWord',local)
        self.assertNotIn('BeginWakeWordInvoke',local)
