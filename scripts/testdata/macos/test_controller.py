"""Isolated launchd command/plist contract; does not claim real macOS."""
import json
import os
from pathlib import Path
import plistlib
import shutil
import subprocess
import sys
import tempfile
import unittest

PROJECT = Path(sys.argv.pop(1))


class MacContract(unittest.TestCase):
    def test_launchd_paths_lifecycle_and_env_are_literal(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary) / "workspace & space"
            root.mkdir()
            for name in ["bot_controller.sh", "macos_bot_controller.sh"]:
                shutil.copy2(PROJECT / name, root / name)
            private = root / ".private/dev"
            private.mkdir(parents=True)
            (private / "config.yaml").write_text("fixture: true\n")
            (private / "env").write_text("INERT=$(touch '" + str(root / "bad-source") + "')\n")
            runtime = root / ".runtime"
            generation = runtime / "builds/build.fixture"
            generation.mkdir(parents=True)
            (runtime / "current").symlink_to("builds/build.fixture")
            (generation / "version").write_text("fixture-v1\n")
            log = private / "app.log"
            log.write_text("fixture log\n")
            tools = root / "fake-bin"
            tools.mkdir()

            def executable(path, source):
                path.write_text(source)
                path.chmod(0o700)

            executable(generation / "anybot-server", "#!/bin/sh\nexit 0\n")
            executable(generation / "anybot", "#!/usr/bin/env python3\nimport os,sys\nprint('http://127.0.0.1:18080' if sys.argv[-1]=='endpoint' else os.environ['FIXTURE_LOG'])\n")
            for name in ["anybot-server", "anybot"]:
                (runtime / name).symlink_to("current/" + name)
            executable(tools / "uname", "#!/bin/sh\necho Darwin\n")
            executable(tools / "ps", "#!/usr/bin/env python3\nimport os\nprint(os.environ['FIXTURE_ROOT']+'/.runtime/anybot-server --config fixture')\n")
            executable(tools / "curl", '#!/bin/sh\nprintf \'{"pid":99999999,"version":"fixture-v1","ready":true}\'\n')
            executable(tools / "plutil", "#!/usr/bin/env python3\nimport plistlib,sys\nplistlib.load(open(sys.argv[-1],'rb'))\n")
            executable(tools / "launchctl", """#!/usr/bin/env python3
import os,sys
from pathlib import Path
state=Path(os.environ['FIXTURE_ROOT'])/'loaded'
op=sys.argv[1]
if op=='print':
    if not state.exists(): sys.exit(1)
    print('    pid = 99999999')
elif op=='bootstrap': state.write_text('loaded')
elif op=='bootout': state.unlink(missing_ok=True)
else: sys.exit(1)
""")
            env = {**os.environ, "PATH": str(tools) + ":" + os.environ["PATH"],
                   "ANYBOT_LAUNCH_AGENTS_DIR": str(root / "LaunchAgents"),
                   "FIXTURE_ROOT": str(root), "FIXTURE_LOG": str(log), "ANYBOT_MODE": "chat"}

            def run(operation):
                result = subprocess.run([str(root / "bot_controller.sh"), operation], env=env, cwd=root, capture_output=True, text=True, timeout=5)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                return result.stdout

            run("start")
            with open(root / "LaunchAgents/com.kid0317.any-workspace-bot.plist", "rb") as source:
                payload = plistlib.load(source)
            self.assertEqual(payload["ProgramArguments"], [str(runtime / "anybot-server"), "--config", str(private / "config.yaml"), "--env-file", str(private / "env"), "--mode", "chat"])
            self.assertEqual(payload["WorkingDirectory"], str(root))
            self.assertTrue(json.loads(run("doctor"))["ready"])
            self.assertIn("fixture log", run("logs"))
            run("restart")
            run("stop")
            self.assertFalse((root / "loaded").exists())
            self.assertFalse((root / "bad-source").exists())


if __name__ == "__main__":
    unittest.main(verbosity=2)
