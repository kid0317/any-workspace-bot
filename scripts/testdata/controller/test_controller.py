"""Controller lifecycle through fakes, plus real read-only systemd unit parsing."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

PROJECT = Path(sys.argv.pop(1))


class Controller(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="anybot-controller-")
        self.root = Path(self.temp.name) / "space root"
        self.root.mkdir()
        self.controller = self.root / "bot_controller.sh"
        source = PROJECT / "bot_controller.sh"
        if source.exists():
            shutil.copy2(source, self.controller)
        private = self.root / ".private/dev"
        private.mkdir(parents=True)
        (private / "config.yaml").write_text("fixture: true\n")
        (private / "env").write_text("DONT_EXECUTE=$(touch '" + str(self.root / "sourced-env") + "')\n")
        self.log_file = private / "logs/anybot.log"
        self.log_file.parent.mkdir()
        self.log_file.write_text("".join(json.dumps({"event": "fixture_log", "sequence": n}) + "\n" for n in range(12)))
        tools = self.root / "fake-bin"
        tools.mkdir()
        for name in ["go", "systemctl", "curl", "readlink", "timeout", "kill"]:
            (tools / name).symlink_to(PROJECT / "scripts/testdata/controller/fake_tool.py")
        self.env = {"PATH": str(tools) + ":" + os.defpath, "HOME": str(self.root), "LANG": "C.UTF-8", "FAKE_ROOT": str(self.root), "ANYBOT_START_TIMEOUT": "1", "ANYBOT_POLL_INTERVAL": "0.05"}

    def tearDown(self):
        self.temp.cleanup()

    def run_controller(self, command, ok=True, **extra):
        result = subprocess.run(["bash", str(self.controller), command], cwd=self.root, env={**self.env, **extra}, capture_output=True, text=True, timeout=12)
        if ok:
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        else:
            self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertNotIn("DO_NOT_LEAK", result.stdout + result.stderr)
        return result

    def build(self):
        return self.run_controller("build")

    def state(self):
        return json.loads((self.root / "fake-state.json").read_text())

    def events(self):
        path = self.root / "events.jsonl"
        return [json.loads(line) for line in path.read_text().splitlines()] if path.exists() else []

    def seed_failed_unit(self):
        unit = self.root / ".runtime/any-workspace-bot-dev.service"
        unit.write_text("[Service]\n")
        (self.root / "fake-state.json").write_text(json.dumps({"active": False, "failed": True, "pid": 0, "generation": 0, "fragment": str(unit), "result": "exit-code"}))

    def test_build_publishes_both_binaries_as_one_generation(self):
        self.build()
        self.assertTrue((self.root / ".runtime/anybot-server").is_file())
        self.assertTrue((self.root / ".runtime/anybot").is_file())
        self.assertTrue((self.root / ".runtime/current").is_symlink())
        builds = [e for e in self.events() if e["tool"] == "go"]
        self.assertEqual([e["args"][-1] for e in builds], ["./cmd/server", "./cmd/anybot"])
        self.assertTrue(all("main.version=" in " ".join(e["args"]) for e in builds))

    def test_second_build_failure_preserves_previous_binary_pair(self):
        self.build()
        current = os.readlink(self.root / ".runtime/current")
        version = (self.root / ".runtime/current/version").read_text()
        self.run_controller("build", ok=False, FAKE_GO_FAIL="./cmd/anybot")
        self.assertEqual(os.readlink(self.root / ".runtime/current"), current)
        self.assertEqual((self.root / ".runtime/current/version").read_text(), version)

    def test_default_start_is_db_only_and_never_sources_env(self):
        self.build()
        self.run_controller("start")
        state = self.state()
        self.assertEqual(state["start_args"][state["start_args"].index("-mode") + 1], "")
        self.assertEqual(state["start_args"][state["start_args"].index("-observe-for") + 1], "0")
        self.assertFalse((self.root / "sourced-env").exists())
        unit = (self.root / ".runtime/any-workspace-bot-dev.service").read_text()
        self.assertIn("TimeoutStopSec=65s", unit)
        # On boot the database may start after this user service. Failed
        # starts must retry; explicit stop must retain systemd's stop semantics.
        self.assertIn("Restart=on-failure\n", unit)
        self.assertIn("RestartSec=10s\n", unit)
        # User-installed runtimes (Node/npx/uvx) must survive systemd's shorter
        # default PATH without sourcing a credential-bearing shell env file.
        self.assertIn('Environment="PATH='+self.env['PATH']+'"', unit)
        self.assertNotIn("EnvironmentFile=", unit)
        output = self.run_controller("status").stdout
        self.assertIn('"scope": "database_only"', output)
        self.assertIn('"feishu_ready": false', output)

    def test_generated_unit_passes_real_systemd_analyze_verify(self):
        self.build()
        self.run_controller("start")
        analyzer = shutil.which("systemd-analyze", path=os.defpath)
        self.assertIsNotNone(analyzer, "real systemd-analyze is required for unit syntax verification")
        result = subprocess.run([analyzer, "--user", "verify", str(self.root / ".runtime/any-workspace-bot-dev.service")],
                                env={"PATH": os.defpath, "HOME": str(self.root), "XDG_RUNTIME_DIR": self.temp.name, "LANG": "C.UTF-8"},
                                capture_output=True, text=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_start_recovers_owned_inactive_bad_setting(self):
        self.build()
        unit = self.root / ".runtime/any-workspace-bot-dev.service"
        unit.write_text('[Service]\nWorkingDirectory="/bad-old-controller-value"\n')
        (self.root / "fake-state.json").write_text(json.dumps({"active": False, "pid": 0, "generation": 0, "fragment": str(unit), "load": "bad-setting", "result": "success"}))
        self.run_controller("start")
        self.assertEqual(self.state()["load"], "loaded")
        self.assertTrue(self.state()["active"])
        self.assertIn("daemon-reload", [e["args"][1] for e in self.events() if e["tool"] == "systemctl"])
        self.assertNotIn("bad-old-controller-value", unit.read_text())

    def test_bad_setting_foreign_or_live_cannot_be_rewritten(self):
        self.build()
        unit = self.root / ".runtime/any-workspace-bot-dev.service"
        sentinel = "original unit must be preserved\n"
        for fragment, active, pid in [("/tmp/foreign.service", False, 0), (str(unit), False, 41001), (str(unit), True, 0)]:
            with self.subTest(fragment=fragment, active=active, pid=pid):
                unit.write_text(sentinel)
                (self.root / "fake-state.json").write_text(json.dumps({"active": active, "pid": pid, "generation": 0, "fragment": fragment, "load": "bad-setting", "result": "success"}))
                before = len(self.events())
                self.run_controller("start", ok=False)
                self.assertEqual(unit.read_text(), sentinel)
                self.assertFalse(any(e["tool"] == "systemctl" and e["args"][1] in {"link", "daemon-reload", "reset-failed", "start", "stop", "kill"} for e in self.events()[before:]))

    def test_repeated_start_is_idempotent_and_restart_changes_pid(self):
        self.build()
        self.run_controller("start")
        first = self.state()["pid"]
        self.run_controller("start")
        self.assertEqual(self.state()["pid"], first)
        self.run_controller("restart")
        self.assertNotEqual(self.state()["pid"], first)
        self.assertEqual(self.state()["generation"], 2)

    def test_start_and_restart_defer_to_configured_mode_unless_overridden(self):
        self.build()
        self.run_controller("start", FAKE_CONFIG_MODE="observe")
        first = self.state()["pid"]
        self.run_controller("restart", FAKE_CONFIG_MODE="observe")
        self.assertNotEqual(self.state()["pid"], first)
        self.assertEqual(json.loads(self.run_controller("status", FAKE_CONFIG_MODE="observe").stdout)["mode"], "observe")
        self.run_controller("restart", FAKE_CONFIG_MODE="observe", ANYBOT_MODE="db-only")
        self.assertEqual(json.loads(self.run_controller("status", FAKE_CONFIG_MODE="observe").stdout)["mode"], "db-only")

    def test_wrong_http_pid_cannot_pass_health_or_doctor(self):
        self.build()
        self.run_controller("start")
        self.run_controller("status", ok=False, FAKE_HTTP_PID="99999")
        self.run_controller("doctor", ok=False, FAKE_HTTP_PID="99999")

    def test_wrong_executable_is_rejected(self):
        self.build()
        self.run_controller("start")
        self.run_controller("status", ok=False, FAKE_WRONG_EXE="1")

    def test_status_accepts_core_fields_and_displays_running_version(self):
        self.build()
        self.run_controller("start")
        result = self.run_controller("status", FAKE_MINIMAL_STATUS="1", FAKE_HTTP_VERSION="previous-build")
        status = json.loads(result.stdout)
        self.assertEqual(status["pid"], self.state()["pid"])
        self.assertEqual(status["version"], "previous-build")
        self.assertEqual(status["mode"], "db-only")
        self.assertTrue(status["ready"])

    def test_observe_empty_receiver_set_is_not_ready(self):
        self.build()
        self.run_controller("start", ok=False, ANYBOT_MODE="observe", FAKE_EXPECTED_APPS="0", FAKE_CONNECTED="0")
        self.assertFalse(self.state()["active"])

    def test_observe_connected_and_disconnect_invalidate_readiness(self):
        self.build()
        self.run_controller("start", ANYBOT_MODE="observe")
        self.assertIn('"scope": "feishu_observe"', self.run_controller("status", FAKE_MINIMAL_STATUS="1").stdout)
        self.run_controller("doctor", ok=False, FAKE_MINIMAL_STATUS="1", FAKE_CONNECTED="0")

    def test_chat_mode_reports_mock_business_and_checks_receiver(self):
        self.build()
        self.run_controller("start", ANYBOT_MODE="chat")
        status = json.loads(self.run_controller("status").stdout)
        self.assertEqual(status["scope"], "feishu_mock_chat")
        self.assertTrue(status["business_processing_enabled"])
        self.assertEqual(status["engine_kind"], "mock")
        self.assertFalse(status["real_engine_execution_enabled"])
        self.run_controller("doctor", ok=False, FAKE_CONNECTED="0")

    def test_native_chat_scope_reports_actual_engine(self):
        self.build()
        self.run_controller("start", ANYBOT_MODE="chat", FAKE_ENGINE_KIND="claude")
        status = json.loads(self.run_controller("doctor", FAKE_ENGINE_KIND="claude").stdout)
        self.assertEqual(status["scope"], "feishu_agent_chat")
        self.assertEqual(status["engine_kind"], "claude")
        self.assertTrue(status["real_engine_execution_enabled"])
        self.assertNotIn("DO_NOT_LEAK", json.dumps(status))

    def test_stop_is_repeatable_and_forced_stop_only_targets_owned_unit(self):
        self.build()
        self.run_controller("start")
        self.run_controller("stop", ok=False, FAKE_STOP_TIMEOUT="1")
        self.assertFalse(self.state()["active"])
        self.run_controller("stop")
        kills = [e for e in self.events() if e["tool"] == "systemctl" and "kill" in e["args"]]
        self.assertEqual(len(kills), 1)
        self.assertEqual(kills[0]["args"][-1], "any-workspace-bot-dev.service")
        probes = [e for e in self.events() if e["tool"] == "kill"]
        self.assertTrue(all(e["args"][0] == "-0" for e in probes))

    def test_stop_bounds_unit_state_rpcs_before_and_after_stop(self):
        self.build()
        self.run_controller("start")
        self.run_controller("stop", FAKE_SHOW_REQUIRES_BOUND="1")
        self.assertFalse(self.state()["active"])
        queries = [e for e in self.events() if e["tool"] == "timeout" and "show" in e["args"]]
        self.assertTrue(queries)
        self.assertTrue(all("3s" in e["args"] for e in queries))

    def test_setup_rpcs_and_manager_calls_have_hard_timeouts(self):
        self.build()
        self.seed_failed_unit()
        self.run_controller("start", FAKE_MUTATIONS_REQUIRE_BOUND="1")
        self.run_controller("stop", ok=False, FAKE_STOP_TIMEOUT="1")
        self.run_controller("logs")
        calls = [e for e in self.events() if e["tool"] == "systemctl"]
        self.assertTrue(all(e["bounded"] for e in calls))
        envelopes = [e for e in self.events() if e["tool"] == "timeout"]
        self.assertTrue(all("--kill-after=1s" in e["args"] for e in envelopes))
        for action in ["link", "daemon-reload", "reset-failed", "show", "kill"]:
            self.assertTrue(any(action in e["args"] and "3s" in e["args"] for e in envelopes), action)

    def test_inactive_start_skips_reset_even_when_reset_would_fail(self):
        self.build()
        for loaded in [False, True]:
            with self.subTest(loaded=loaded):
                unit = self.root / ".runtime/any-workspace-bot-dev.service"
                unit.write_text("[Service]\n")
                (self.root / "fake-state.json").write_text(json.dumps({"active": False, "pid": 0, "generation": 0, "fragment": str(unit) if loaded else "", "result": "success"}))
                before = len(self.events())
                self.run_controller("start", FAKE_RESET_INACTIVE_FAIL="1")
                self.assertTrue(self.state()["active"])
                self.assertFalse(any(e["tool"] == "systemctl" and "reset-failed" in e["args"] for e in self.events()[before:]))

    def test_failed_unit_requires_reset_and_reports_reset_failure(self):
        self.build()
        self.seed_failed_unit()
        self.run_controller("start", FAKE_START_REQUIRES_RESET="1")
        resets = [e for e in self.events() if e["tool"] == "timeout" and "reset-failed" in e["args"]]
        self.assertEqual(len(resets), 1)
        self.assertIn("3s", resets[0]["args"])
        self.assertIn("--kill-after=1s", resets[0]["args"])
        self.seed_failed_unit()
        before = len(self.events())
        result = self.run_controller("start", ok=False, FAKE_RESET_FAIL="1")
        self.assertIn("controller_error=owned_unit_reset_failed", result.stderr)
        self.assertTrue(self.state()["failed"])
        self.assertFalse(any(e["tool"] == "systemctl" and "start" in e["args"] for e in self.events()[before:]))

    def test_not_ready_and_failed_stop_reports_owned_residual(self):
        self.build()
        result = self.run_controller("start", ok=False, ANYBOT_MODE="observe", FAKE_EXPECTED_APPS="0", FAKE_CONNECTED="0", FAKE_STOP_FAIL="1", FAKE_KILL_FAIL="1")
        self.assertTrue(self.state()["active"])
        output = result.stdout + result.stderr
        self.assertIn("controller_error=owned_unit_kill_failed", output)
        self.assertIn("controller_error=startup_cleanup_unconfirmed", output)
        self.assertIn("controller_residual unit=any-workspace-bot-dev.service state=active pid=41001 owned_pid=true", output)
        self.assertNotIn("own_unit_stopped", output)

    def test_start_command_failure_keeps_cleanup_error_visible(self):
        self.build()
        result = self.run_controller("start", ok=False, FAKE_START_FAIL_AFTER_ACTIVATE="1", FAKE_STOP_FAIL="1", FAKE_KILL_FAIL="1")
        self.assertTrue(self.state()["active"])
        self.assertIn("controller_error=owned_unit_start_failed", result.stderr)
        self.assertIn("controller_error=startup_cleanup_unconfirmed", result.stderr)
        self.assertIn("owned_pid=true", result.stderr)

    def test_foreign_unit_fragment_never_receives_mutating_actions_or_logs(self):
        self.build()
        (self.root / "fake-state.json").write_text(json.dumps({"active": True, "pid": 41001, "generation": 1, "fragment": "/tmp/old-codex.service", "result": "success"}))
        for command in ["start", "stop", "status", "logs", "doctor"]:
            self.run_controller(command, ok=False)
        actions = [e for e in self.events() if (e["tool"] == "systemctl" and any(a in e["args"] for a in ["start", "stop", "kill", "link"])) or e["tool"] == "journalctl"]
        self.assertEqual(actions, [])

    def test_start_failure_and_invalid_endpoint_are_nonzero(self):
        self.build()
        self.run_controller("start", ok=False, FAKE_START_FAIL="1")
        self.run_controller("start", ok=False, FAKE_ENDPOINT="http://secret@127.0.0.1:18080")
        self.assertFalse(self.state()["active"])

    def test_logs_work_after_stop_but_doctor_does_not_claim_ready(self):
        self.build()
        self.run_controller("start")
        self.run_controller("stop")
        self.assertIn("fixture_log", self.run_controller("logs").stdout)
        self.run_controller("doctor", ok=False)

    def test_logs_tail_configured_application_file_with_hard_timeout_and_pid_guard(self):
        self.build()
        self.run_controller("start")
        result = self.run_controller("logs", ANYBOT_LOG_LINES="7")
        records = [json.loads(line) for line in result.stdout.splitlines() if line.startswith("{")]
        self.assertEqual([row["sequence"] for row in records], list(range(5, 12)))
        self.assertIn("source=application_file", result.stdout)
        self.assertFalse(any(e["tool"] == "journalctl" for e in self.events()))
        queries = [e for e in self.events() if e["tool"] == "anybot" and e["args"][-2:] == ["config", "log-file"]]
        self.assertEqual(len(queries), 1)
        envelope = [e for e in self.events() if e["tool"] == "timeout" and "bash" in e["args"]]
        self.assertEqual(len(envelope), 1)
        self.assertIn("5s", envelope[0]["args"])
        self.assertIn("--kill-after=1s", envelope[0]["args"])
        self.run_controller("logs", ok=False, FAKE_WRONG_EXE="1")
        self.assertEqual(len([e for e in self.events() if e["tool"] == "anybot" and e["args"][-2:] == ["config", "log-file"]]), 1)

    def test_logs_missing_file_fails(self):
        self.build()
        self.run_controller("start")
        self.log_file.unlink()
        self.run_controller("logs", ok=False)

    def test_runtime_symlink_is_rejected_without_writing_elsewhere(self):
        other = self.root / "unowned"
        other.mkdir()
        (self.root / ".runtime").symlink_to(other, target_is_directory=True)
        self.run_controller("build", ok=False)
        self.assertEqual(list(other.iterdir()), [])


if __name__ == "__main__":
    unittest.main(verbosity=2)
