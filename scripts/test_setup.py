"""Offline setup checks; never uses the operator's credentials or database."""
import importlib.util
import json
import os
from pathlib import Path
from types import SimpleNamespace
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('setup', Path(__file__).with_name('setup.py'))
setup = importlib.util.module_from_spec(spec)
spec.loader.exec_module(setup)


class SetupTests(unittest.TestCase):
    def test_blank_install_generates_private_files_and_never_overwrites_keys(self):
        with tempfile.TemporaryDirectory() as d:
            directory = Path(d) / 'private'
            args = SimpleNamespace(directory=directory, database='fresh_bot', db_user='anybot', db_host='127.0.0.1', db_port=13306, listen='127.0.0.1:18880', codex_model=None)
            result = setup.initialize(args)
            config = json.loads((directory / 'config.yaml').read_text())
            self.assertEqual(config['runtime']['mode'], 'db-only')
            self.assertEqual(config['database']['name'], 'fresh_bot')
            self.assertFalse(result['native_login_performed'])
            original = (directory / 'env').read_bytes()
            self.assertEqual((directory / 'env').stat().st_mode & 0o777, 0o600)
            self.assertEqual(directory.stat().st_mode & 0o777, 0o700)
            with self.assertRaisesRegex(ValueError, 'preserved'):
                setup.initialize(args)
            self.assertEqual((directory / 'env').read_bytes(), original)

    def test_unsafe_literal_is_rejected(self):
        with self.assertRaises(ValueError):
            setup.literal('PASSWORD', 'first\nSECOND=bad')


if __name__ == '__main__':
    unittest.main()
