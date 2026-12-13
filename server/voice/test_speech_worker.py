import unittest

from speech_worker import spoken_text


class VoiceTextTest(unittest.TestCase):
    def test_numbers(self):
        self.assertEqual(spoken_text('В одном часе 60 минут.'), 'В одном часе шестьдесят минут.')
        self.assertEqual(spoken_text('−5°C'), 'минус пять градусов Цельсия')
        self.assertEqual(spoken_text('Всё-таки да!'), 'Всё-таки да!')