#!/usr/bin/env python3
"""No service is started: deterministic CLI/systemctl/HTTP contract doubles."""
import json
import os
from pathlib import Path
import shlex
import subprocess
import sys

root = Path(os.environ["FAKE_ROOT"])
name = Path(sys.argv[0]).name
args = sys.argv[1:]
state_file = root / "fake-state.json"
state = json.loads(state_file.read_text()) if state_file.exists() else {"active": False, "pid": 0, "generation": 0, "fragment": "", "result": "success"}
with (root / "events.jsonl").open("a") as log:
    log.write(json.dumps({"tool": name, "args": args, "bounded": os.environ.get("FAKE_BOUNDED_CALL") == "1"}) + "\n")


def save():
    state_file.write_text(json.dumps(state))


def unit_mode():
    values = state.get("start_args", [])
    selected = values[values.index("-mode") + 1] if "-mode" in values else ""
    return selected or os.environ.get("FAKE_CONFIG_MODE", "db-only")


if name == "go":
    target = args[-1]
    if os.environ.get("FAKE_GO_FAIL") == target:
        print("fake build failed", file=sys.stderr)
        sys.exit(1)
    output = Path(args[args.index("-o") + 1])
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_bytes(Path(__file__).read_bytes())
    output.chmod(0o755)
elif name == "anybot":
    expected = ["--config", str(root / ".private/dev/config.yaml"), "--env-file", str(root / ".private/dev/env"), "config"]
    if args[:-1] != expected or args[-1] not in {"endpoint", "log-file", "startup-seconds"}:
        sys.exit(3)
    if args[-1] == "startup-seconds":
        print(30)
    elif args[-1] == "log-file":
        if os.environ.get("FAKE_LOG_PATH_FAIL"):
            print("DO_NOT_LEAK", file=sys.stderr)
            sys.exit(1)
        print(os.environ.get("FAKE_LOG_FILE", str(root / ".private/dev/logs/anybot.log")))
    else:
        print(os.environ.get("FAKE_ENDPOINT", "http://127.0.0.1:18080"))
elif name == "systemctl":
    if not args or args[0] != "--user":
        sys.exit(99)
    command = args[1]
    if command in {"link", "daemon-reload", "reset-failed"} and os.environ.get("FAKE_MUTATIONS_REQUIRE_BOUND") and os.environ.get("FAKE_BOUNDED_CALL") != "1":
        sys.exit(124)
    unit = "any-workspace-bot-dev.service"
    if command in {"show", "start", "stop", "kill", "reset-failed"} and unit not in args:
        sys.exit(99)
    if command == "show":
        if os.environ.get("FAKE_SHOW_REQUIRES_BOUND") and os.environ.get("FAKE_BOUNDED_CALL") != "1":
            sys.exit(124)
        values = {"LoadState": state.get("load", "loaded" if state["fragment"] else "not-found"), "ActiveState": "active" if state["active"] else ("failed" if state.get("failed") else "inactive"), "MainPID": state["pid"], "FragmentPath": state["fragment"], "Result": state["result"]}
        fields = [arg.split("=", 1)[1] for arg in args if arg.startswith("--property=")]
        for field in fields:
            print(str(values[field]) if "--value" in args else field + "=" + str(values[field]))
    elif command == "link":
        state["fragment"] = args[-1]
        save()
    elif command == "daemon-reload":
        state["load"] = "loaded"
        save()
    elif command == "start":
        if os.environ.get("FAKE_START_REQUIRES_RESET") and state.get("failed"):
            sys.exit(1)
        if os.environ.get("FAKE_START_FAIL"):
            state["result"] = "exit-code"
            save()
            sys.exit(1)
        if not state["active"]:
            state["generation"] += 1
            state["pid"] = 41000 + state["generation"]
        state["active"] = True
        state["failed"] = False
        state["result"] = "success"
        lines = Path(state["fragment"]).read_text().splitlines()
        command_line = next(line.split("=", 1)[1] for line in lines if line.startswith("ExecStart="))
        state["start_args"] = [part.replace("%%", "%").replace("$$", "$") for part in shlex.split(command_line)]
        save()
        if os.environ.get("FAKE_START_FAIL_AFTER_ACTIVATE"):
            sys.exit(1)
    elif command in {"stop", "kill"}:
        if os.environ.get("FAKE_STOP_FAIL" if command == "stop" else "FAKE_KILL_FAIL"):
            print("DO_NOT_LEAK", file=sys.stderr)
            sys.exit(1)
        state["active"] = False
        state["failed"] = False
        state["pid"] = 0
        if command == "kill":
            state["result"] = "timeout"
        save()
    elif command == "reset-failed":
        if os.environ.get("FAKE_RESET_FAIL") or (os.environ.get("FAKE_RESET_INACTIVE_FAIL") and not state.get("failed")):
            print("DO_NOT_LEAK", file=sys.stderr)
            sys.exit(1)
        state["failed"] = False
        state["result"] = "success"
        save()
    else:
        sys.exit(98)
elif name == "kill":
    # Controller is allowed only an existence probe, never a PID signal.
    if len(args) != 2 or args[0] != "-0":
        sys.exit(99)
    sys.exit(0 if state["active"] and int(args[1]) == state["pid"] else 1)
elif name == "readlink":
    if args[-1].startswith("/proc/"):
        if not state["active"]:
            sys.exit(1)
        print("/tmp/unrelated-old-bot" if os.environ.get("FAKE_WRONG_EXE") else str((root / ".runtime/anybot-server").resolve()))
    else:
        sys.exit(subprocess.run(["/usr/bin/readlink", *args]).returncode)
elif name == "timeout":
    if os.environ.get("FAKE_STOP_TIMEOUT") and "stop" in args:
        sys.exit(124)
    index = next(i for i, arg in enumerate(args) if arg in {"systemctl", "bash"})
    sys.exit(subprocess.run(args[index:], env={**os.environ, "FAKE_BOUNDED_CALL": "1"}).returncode)
elif name == "curl":
    endpoint = args[-1]
    if os.environ.get("FAKE_CURL_FAIL"):
        sys.exit(22)
    if endpoint.endswith("/status"):
        mode = unit_mode()
        expected = int(os.environ.get("FAKE_EXPECTED_APPS", "1"))
        connected = int(os.environ.get("FAKE_CONNECTED", "1" if mode in ("observe", "chat") else "0"))
        receivers = [{"app_name": "fixture-app", "state": "connected"}] * connected if mode in ("observe", "chat") else []
        version = (root / ".runtime/current/version").read_text().strip()
        if os.environ.get("FAKE_MINIMAL_STATUS"):
            print(json.dumps({"pid": int(os.environ.get("FAKE_HTTP_PID", state["pid"])), "version": os.environ.get("FAKE_HTTP_VERSION", version), "mode": mode, "expected_apps": expected, "connected_receivers": connected, "ready": True}))
            sys.exit(0)
        kind = os.environ.get("FAKE_ENGINE_KIND", "mock") if mode == "chat" else ""
        real = mode == "chat" and kind != "mock"
        print(json.dumps({"pid": int(os.environ.get("FAKE_HTTP_PID", state["pid"])), "version": os.environ.get("FAKE_HTTP_VERSION", version), "mode": mode, "scope": ("feishu_agent_chat" if real else "feishu_mock_chat") if mode == "chat" else ("feishu_observe" if mode == "observe" else "database_only"), "db_ready": True, "schema_ready": True, "logging_ready": True, "expected_apps": expected, "connected_receivers": connected, "receivers": receivers, "observe_only": mode != "chat", "engine_execution_enabled": mode == "chat", "business_processing_enabled": mode == "chat", "engine_kind": kind, "real_engine_execution_enabled": real, "feishu_ready": mode in ("observe", "chat") and expected > 0 and connected == expected, "ready": True, "feishu_app_secret": "DO_NOT_LEAK"}))
    elif not endpoint.endswith(("/healthz", "/readyz")):
        sys.exit(22)
elif name == "anybot-server":
    sys.exit("a real fixture server must never execute")
else:
    sys.exit(99)
