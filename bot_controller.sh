#!/usr/bin/env bash
# Linux controller for this checkout only. Private env is parsed by Go, never sourced.
set -euo pipefail
umask 077

ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
if [[ $(uname -s) == Darwin ]]; then exec "$ROOT/macos_bot_controller.sh" "$@"; fi
RUNTIME="$ROOT/.runtime"
UNIT=any-workspace-bot-dev.service
UNIT_FILE="$RUNTIME/$UNIT"
SERVER="$RUNTIME/anybot-server"
CLI="$RUNTIME/anybot"
CONFIG=${ANYBOT_CONFIG:-"$ROOT/.private/dev/config.yaml"}
ENV_FILE=${ANYBOT_ENV_FILE:-"$ROOT/.private/dev/env"}
MODE=${ANYBOT_MODE:-}
OBSERVE_FOR=${ANYBOT_OBSERVE_FOR:-0}
START_TIMEOUT=${ANYBOT_START_TIMEOUT:-30}
POLL_INTERVAL=${ANYBOT_POLL_INTERVAL:-0.2}

fail() { printf 'controller_error=%s\n' "$1" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || fail "missing_$1"; }

manager_call() {
    local budget=$1
    shift
    timeout --signal=TERM --kill-after=1s "$budget" systemctl --user "$@"
}

init_runtime() {
    [[ ! -L "$RUNTIME" && (! -e "$RUNTIME" || -d "$RUNTIME") ]] || fail runtime_not_owned_directory
    mkdir -p -- "$RUNTIME"
    chmod 700 -- "$RUNTIME"
    [[ ! -L "$RUNTIME/builds" ]] || fail build_directory_is_symlink
}

absolute_path() {
    [[ "$1" != *$'\n'* && "$1" != *$'\r'* ]] || fail invalid_path
    if [[ "$1" == /* ]]; then printf '%s\n' "$1"; else printf '%s/%s\n' "$ROOT" "$1"; fi
}

require_artifacts() {
    local target name
    [[ -L "$RUNTIME/current" ]] || fail build_required
    target=$(readlink "$RUNTIME/current")
    [[ "$target" =~ ^builds/build\.[A-Za-z0-9]+$ && ! -L "$RUNTIME/$target" ]] || fail runtime_generation_not_owned
    for name in anybot-server anybot; do
        [[ -L "$RUNTIME/$name" && $(readlink "$RUNTIME/$name") == "current/$name" && -x "$RUNTIME/$name" ]] || fail build_required
    done
    [[ -f "$RUNTIME/current/version" && ! -L "$RUNTIME/current/version" ]] || fail version_missing
    VERSION=$(cat "$RUNTIME/current/version")
    [[ "$VERSION" =~ ^[A-Za-z0-9._-]+$ ]] || fail invalid_version
}

build() {
    need go
    local stage version built_at name link_tmp
    mkdir -p -- "$RUNTIME/builds"
    stage=$(mktemp -d "$RUNTIME/builds/build.XXXXXXXX")
    version="dev.$(date -u +%Y%m%dT%H%M%S).$$.${stage##*.}"
    built_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
    if ! (cd "$ROOT" && go build -trimpath -ldflags "-X main.version=$version -X main.builtAt=$built_at" -o "$stage/anybot-server" ./cmd/server &&
          go build -trimpath -ldflags "-X main.version=$version -X main.builtAt=$built_at" -o "$stage/anybot" ./cmd/anybot); then
        rm -rf -- "$stage"
        fail build_failed_previous_generation_preserved
    fi
    printf '%s\n' "$version" > "$stage/version"
    for name in anybot-server anybot; do
        if [[ -e "$RUNTIME/$name" || -L "$RUNTIME/$name" ]]; then
            [[ -L "$RUNTIME/$name" && $(readlink "$RUNTIME/$name") == "current/$name" ]] || fail runtime_layout_conflict
        else
            ln -s "current/$name" "$RUNTIME/$name"
        fi
    done
    [[ ! -e "$RUNTIME/current" || -L "$RUNTIME/current" ]] || fail runtime_layout_conflict
    link_tmp="$RUNTIME/.current.$$.tmp"
    ln -s "builds/${stage##*/}" "$link_tmp"
    mv -Tf -- "$link_tmp" "$RUNTIME/current"
    printf 'built version=%s server=%s cli=%s\n' "$version" "$SERVER" "$CLI"
}

read_unit() {
    local output rc=0 key value recover_inactive=${1:-false}
    output=$(manager_call 3s show "$UNIT" --property=LoadState --property=ActiveState --property=MainPID --property=FragmentPath --property=Result 2>/dev/null) || rc=$?
    LOAD= ACTIVE= PID= FRAGMENT= RESULT=
    while IFS='=' read -r key value; do
        case "$key" in
            LoadState) LOAD=$value;; ActiveState) ACTIVE=$value;; MainPID) PID=$value;;
            FragmentPath) FRAGMENT=$value;; Result) RESULT=$value;;
        esac
    done <<< "$output"
    if [[ "$LOAD" == not-found ]]; then ACTIVE=inactive; PID=0; FRAGMENT=; RESULT=success; return; fi
    [[ $rc == 0 && "$PID" =~ ^[0-9]+$ && -n "$ACTIVE" ]] || fail user_unit_state_unavailable
    [[ -n "$FRAGMENT" && $(readlink -f -- "$FRAGMENT") == "$UNIT_FILE" ]] || fail unit_fragment_not_owned
    # Only start may replace this checkout's broken inactive unit. No live PID,
    # foreign fragment, or other load failure can enter the rewrite path.
    if [[ "$recover_inactive" == true && "$LOAD" == bad-setting && "$PID" == 0 && ("$ACTIVE" == inactive || "$ACTIVE" == failed) ]]; then return; fi
    [[ "$LOAD" == loaded ]] || fail user_unit_state_unavailable
}

owns_pid() {
    local candidate=$1 executable
    [[ "$candidate" =~ ^[0-9]+$ && "$candidate" -gt 1 ]] || return 1
    env kill -0 "$candidate" 2>/dev/null || return 1
    executable=$(readlink "/proc/$candidate/exe" 2>/dev/null) || return 1
    executable=${executable%" (deleted)"}
    [[ "$executable" == "$RUNTIME"/builds/build.*/anybot-server ]]
}

endpoint() {
    local value
    value=$("$CLI" --config "$CONFIG" --env-file "$ENV_FILE" config endpoint 2>/dev/null) || fail config_endpoint_failed
    if [[ "$value" =~ ^https?://(127\.0\.0\.1|localhost|\[::1\]):([0-9]{1,5})$ ]]; then
        [[ ${BASH_REMATCH[2]} -gt 0 && ${BASH_REMATCH[2]} -le 65535 ]] || fail invalid_endpoint
    else
        fail invalid_endpoint
    fi
    printf '%s\n' "$value"
}

http_get() {
    curl --fail --silent --show-error --connect-timeout 2 --max-time 3 --max-filesize 1048576 "$1" 2>/dev/null
}

check_runtime() (
    local expected_mode=${1:-} origin temporary
    require_artifacts
    read_unit
    [[ "$ACTIVE" == active ]] || fail unit_not_active
    owns_pid "$PID" || fail unit_pid_not_owned
    origin=$(endpoint)
    http_get "$origin/healthz" >/dev/null || fail healthz_unavailable
    temporary=$(mktemp "$RUNTIME/.status.XXXXXXXX")
    trap 'rm -f -- "$temporary"' EXIT
    http_get "$origin/status" > "$temporary" || fail status_unavailable
    python3 - "$temporary" "$PID" "$VERSION" "$expected_mode" "$UNIT" <<'PY' || return 1
import json,sys
def error(code):
    print(json.dumps({"unit":sys.argv[5],"error_code":code}))
    raise SystemExit(1)
try:
    with open(sys.argv[1]) as f: data=json.load(f)
except (OSError,ValueError): error("invalid_status_json")
if not isinstance(data,dict): error("invalid_status_json")
if type(data.get("pid")) is not int or data["pid"]!=int(sys.argv[2]): error("runtime_pid_mismatch")
mode=data.get("mode")
if mode not in ("db-only","observe","chat") or (sys.argv[4] and mode!=sys.argv[4]): error("runtime_mode_mismatch")
admin_idle=data.get("expected_apps")==0 and data.get("scope")=="admin_idle" and data.get("business_processing_enabled") is False and data.get("engine_execution_enabled") is False
if mode=="chat" and not admin_idle:
    kind=data.get("engine_kind")
    if kind not in ("mock","codex","claude","antigravity","mixed"): error("chat_scope_mismatch")
    real=kind!="mock"
    if data.get("business_processing_enabled") is not True or data.get("real_engine_execution_enabled") is not real: error("chat_scope_mismatch")
    if data.get("scope")!=("feishu_agent_chat" if real else "feishu_mock_chat"): error("chat_scope_mismatch")
expected=data.get("expected_apps",0);connected=data.get("connected_receivers",0)
connected_ok=type(expected) is int and type(connected) is int and expected>0 and connected==expected
fields=("pid","version","mode","ready","expected_apps","connected_receivers","business_processing_enabled","engine_kind","real_engine_execution_enabled")
safe={k:data[k] for k in fields if k in data};safe["unit"]=sys.argv[5]
safe["scope"]=data["scope"] if mode=="chat" or admin_idle else {"db-only":"database_only","observe":"feishu_observe"}[mode]
safe["feishu_ready"]=mode!="db-only" and connected_ok
print(json.dumps(safe,ensure_ascii=False))
if data.get("ready") is not True or (mode!="db-only" and not connected_ok and not admin_idle): raise SystemExit(1)
PY
    http_get "$origin/readyz" >/dev/null || fail readyz_unavailable
)

quote_unit() {
    local value=$1
    value=${value//\\/\\\\}; value=${value//\"/\\\"}
    value=${value//%/%%}; value=${value//\$/\$\$}
    printf '"%s"' "$value"
}

write_unit() {
    local temporary arg
    temporary=$(mktemp "$RUNTIME/.unit.XXXXXXXX")
    {
        printf '[Unit]\nDescription=Any Workspace Bot service\n\n[Service]\nType=simple\nUMask=0077\n'
        printf 'Environment=%s\n' "$(quote_unit "PATH=$PATH")"
        # WorkingDirectory is a single path value, not an ExecStart word list.
        printf 'WorkingDirectory=%s\n' "${ROOT//%/%%}"
        printf 'ExecStart='
        for arg in "$SERVER" -config "$CONFIG" -env-file "$ENV_FILE" -mode "$MODE" -observe-for "$OBSERVE_FOR"; do
            printf '%s ' "$(quote_unit "$arg")"
        done
		if [[ ${ANYBOT_MIGRATION_VERIFY:-0} == 1 ]]; then printf '%s ' "$(quote_unit '-migration-verify')"; fi
        printf '\nRestart=on-failure\nRestartSec=10s\nTimeoutStopSec=65s\nKillMode=control-group\nSendSIGKILL=yes\n\n[Install]\nWantedBy=default.target\n'
    } > "$temporary"
    mv -f -- "$temporary" "$UNIT_FILE"
}

read_application_logs() {
    timeout --signal=TERM --kill-after=1s 5s bash -c '
        file=$("$1" --config "$2" --env-file "$3" config log-file 2>/dev/null) || {
            printf "controller_error=log_config_failed\n" >&2; exit 1;
        }
        [[ -f "$file" ]] || { printf "controller_error=log_file_unavailable\n" >&2; exit 1; }
        tail -n "$4" -- "$file" 2>/dev/null || {
            printf "controller_error=log_read_failed\n" >&2; exit 1;
        }
    ' anybot-logs "$CLI" "$CONFIG" "$ENV_FILE" "$1"
}

stop_owned() {
    local previous forced=0 deadline
    read_unit
    previous=$PID
    if [[ "$PID" == 0 && ("$ACTIVE" == inactive || "$ACTIVE" == failed) ]]; then
        printf 'stopped unit=%s pid=0\n' "$UNIT"
        return 0
    fi
    if [[ "$PID" != 0 ]]; then owns_pid "$PID" || fail unit_pid_not_owned; fi
    if ! manager_call 70s stop "$UNIT" >/dev/null 2>&1; then
        forced=1
        manager_call 3s kill --kill-who=all --signal=KILL "$UNIT" >/dev/null 2>&1 || fail owned_unit_kill_failed
    fi
    deadline=$((SECONDS+3))
    while :; do
        read_unit
        if [[ "$PID" == 0 && "$ACTIVE" != active && "$ACTIVE" != activating && "$ACTIVE" != deactivating ]] && ! owns_pid "$previous"; then break; fi
        [[ $SECONDS -lt $deadline ]] || fail owned_unit_stop_unconfirmed
        sleep "$POLL_INTERVAL"
    done
    printf 'stopped unit=%s previous_pid=%s forced=%s\n' "$UNIT" "$previous" "$forced"
    [[ $forced == 0 && "$RESULT" == success ]]
}

cleanup_failed_start() {
    local reason=$1
    printf 'controller_error=%s\n' "$reason" >&2
    # Keep exit in stop_owned/read_unit scoped to the cleanup child, while
    # preserving its fixed safe diagnostics for the caller.
    if (stop_owned); then
        printf 'startup_cleanup=confirmed unit=%s\n' "$UNIT" >&2
    else
        printf 'controller_error=startup_cleanup_unconfirmed\n' >&2
        (
            read_unit
            local owned=false
            if owns_pid "$PID"; then owned=true; fi
            printf 'controller_residual unit=%s state=%s pid=%s owned_pid=%s\n' "$UNIT" "$ACTIVE" "$PID" "$owned"
        ) >&2 || printf 'controller_residual unit=%s state=unknown pid=unknown owned_pid=unknown\n' "$UNIT" >&2
    fi
    return 1
}

start_owned() {
    local deadline
    require_artifacts
    [[ -z "$MODE" || "$MODE" == db-only || "$MODE" == observe || "$MODE" == chat ]] || fail invalid_mode
    [[ "$OBSERVE_FOR" =~ ^[0-9a-z.]+$ ]] || fail invalid_observe_for
    read_unit true
    if [[ "$ACTIVE" == active ]]; then check_runtime "$MODE"; return; fi
    endpoint >/dev/null
    write_unit
    manager_call 3s link "$UNIT_FILE" >/dev/null 2>&1 || fail owned_unit_link_failed
    manager_call 3s daemon-reload >/dev/null 2>&1 || fail user_unit_reload_failed
    if [[ "$ACTIVE" == failed ]]; then
        manager_call 3s reset-failed "$UNIT" >/dev/null 2>&1 || fail owned_unit_reset_failed
    fi
    if ! manager_call 10s start "$UNIT" >/dev/null 2>&1; then
        cleanup_failed_start owned_unit_start_failed
        return 1
    fi
    deadline=$((SECONDS+START_TIMEOUT))
    while :; do
        if check_runtime "$MODE" >/dev/null 2>&1; then check_runtime "$MODE"; return; fi
        if [[ $SECONDS -ge $deadline ]]; then
            cleanup_failed_start startup_not_ready
            return 1
        fi
        sleep "$POLL_INTERVAL"
    done
}

main() {
    local action=${1:-} lines
    case "$action" in build|start|stop|restart|status|logs|doctor) ;; *) fail usage_build_start_stop_restart_status_logs_doctor;; esac
    [[ $# == 1 ]] || fail unexpected_arguments
    need readlink; need python3
    init_runtime
    CONFIG=$(absolute_path "$CONFIG"); ENV_FILE=$(absolute_path "$ENV_FILE")
    if [[ -z ${ANYBOT_START_TIMEOUT+x} && ( "$action" == start || "$action" == restart ) && -x "$CLI" ]]; then
        START_TIMEOUT=$("$CLI" --config "$CONFIG" --env-file "$ENV_FILE" config startup-seconds) || fail startup_timeout_unavailable
    fi
    [[ "$START_TIMEOUT" =~ ^[0-9]+$ && "$START_TIMEOUT" -ge 1 && "$START_TIMEOUT" -le 120 ]] || fail invalid_start_timeout
    [[ "$POLL_INTERVAL" =~ ^[0-9]+([.][0-9]+)?$ ]] || fail invalid_poll_interval
    if [[ "$action" == build || "$action" == start || "$action" == stop || "$action" == restart ]]; then
        need flock
        exec 9>"$RUNTIME/controller.lock"
        flock -w 5 9 || fail controller_busy
    fi
    if [[ "$action" != build ]]; then need systemctl; need timeout; fi
    case "$action" in
        build) build;;
        start) need curl; start_owned;;
        stop) stop_owned;;
        restart) need curl; stop_owned && start_owned;;
        status|doctor) need curl; check_runtime;;
        logs)
            read_unit
            [[ "$LOAD" == loaded ]] || fail unit_not_installed
            [[ "$PID" == 0 ]] || owns_pid "$PID" || fail unit_pid_not_owned
            require_artifacts
            lines=${ANYBOT_LOG_LINES:-100}
            [[ "$lines" =~ ^[0-9]+$ && "$lines" -ge 1 && "$lines" -le 10000 ]] || fail invalid_log_lines
            printf 'unit_logs unit=%s pid=%s state=%s source=application_file runtime_ready=unverified\n' "$UNIT" "$PID" "$ACTIVE"
            read_application_logs "$lines";;
    esac
}

main "$@"
