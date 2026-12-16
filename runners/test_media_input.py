import base64
import tempfile
from pathlib import Path
import unittest
from common import input_parts

class MediaInputTests(unittest.TestCase):
    def test_order_and_real_image_bytes(self):
        with tempfile.TemporaryDirectory() as root:
            image=Path(root)/'image.png';raw=b'\x89PNG\r\n\x1a\n'+b'fixture';image.write_bytes(raw)
            parts=input_parts({'cwd':root},{'prompt':'fallback','content':[{'type':'text','text':'before'},{'type':'image','path':str(image),'mime':'image/png'},{'type':'text','text':'after'}]})
            self.assertEqual([p['type'] for p in parts],['text','image','text'])
            self.assertEqual(base64.b64decode(parts[1]['data']),raw)
            self.assertEqual(parts[0]['text'],'before');self.assertEqual(parts[2]['text'],'after')

    def test_legacy_text_and_invalid_media(self):
        self.assertEqual(input_parts({'cwd':'/workspace'},{'prompt':'hello'}),[{'type':'text','text':'hello'}])
        with self.assertRaisesRegex(ValueError,'input_part_invalid'):
            input_parts({'cwd':'/workspace'},{'prompt':'','content':[{'type':'video','path':'/x'}]})

if __name__=='__main__':unittest.main()
