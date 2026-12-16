#!/usr/bin/env bash
# Native launchd lifecycle. Env files are passed to Go and never sourced.
set -euo pipefail
umask 077
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
[[ $(uname -s) == Darwin ]] || { printf 'controller_error=macos_required\n' >&2; exit 1; }
RUNTIME="$ROOT/.runtime"
CONFIG=${ANYBOT_CONFIG:-"$ROOT/.private/dev/config.yaml"}
ENV_FILE=${ANYBOT_ENV_FILE:-"$ROOT/.private/dev/env"}
LABEL=com.kid0317.any-workspace-bot
DOMAIN="gui/$(id -u)"
PLIST=${ANYBOT_LAUNCH_AGENTS_DIR:-"$HOME/Library/LaunchAgents"}/$LABEL.plist
SERVER="$RUNTIME/anybot-server"
CLI="$RUNTIME/anybot"
fail() { printf 'controller_error=%s\n' "$1" >&2; exit 1; }
[[ "$CONFIG" == /* ]] || CONFIG="$ROOT/$CONFIG"
[[ "$ENV_FILE" == /* ]] || ENV_FILE="$ROOT/$ENV_FILE"
cd "$ROOT"
build() {
    mkdir -p "$RUNTIME/builds"
    local stage version built_at name
    stage=$(mktemp -d "$RUNTIME/builds/build.XXXXXXXX")
    version="dev.$(date -u +%Y%m%dT%H%M%S).$$.${stage##*.}"
    built_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
    for name in anybot-server anybot; do
        local package=anybot
        [[ "$name" != anybot-server ]] || package=server
        go build -trimpath -ldflags "-X main.version=$version -X main.builtAt=$built_at" -o "$stage/$name" "./cmd/$package" || fail build_failed
    done
    printf '%s\n' "$version" > "$stage/version"
    ln -s "builds/${stage##*/}" "$RUNTIME/.current.$$"
    python3 - "$RUNTIME/.current.$$" "$RUNTIME/current" <<'PY'
import os, sys
os.replace(sys.argv[1],sys.argv[2])
PY
    for name in anybot-server anybot; do [[ -L "$RUNTIME/$name" ]] || ln -s "current/$name" "$RUNTIME/$name"; done
    printf 'build_version=%s\n' "$version"
}
pid() { launchctl print "$DOMAIN/$LABEL" 2>/dev/null | awk '/^[[:space:]]*pid = / { print $3; found=1; exit } END { if (!found) print 0 }'; }
owned() { [[ "$1" =~ ^[0-9]+$ && "$1" -gt 1 ]] && [[ $(ps -p "$1" -o command=) == "$SERVER --config "* ]]; }
write_plist() {
    mkdir -p "$(dirname "$PLIST")" "$RUNTIME"
    python3 - "$PLIST" "$LABEL" "$ROOT" "$SERVER" "$CONFIG" "$ENV_FILE" "$RUNTIME" "${ANYBOT_MODE:-}" "${ANYBOT_MIGRATION_VERIFY:-0}" <<'PY'
import os, plistlib, sys
target,label,root,server,config,env,runtime,mode,verification=sys.argv[1:]
args=[server,'--config',config,'--env-file',env]
if mode: args+=['--mode',mode]
if verification=='1': args+=['--migration-verify']
payload={'Label':label,'ProgramArguments':args,'WorkingDirectory':root,'RunAtLoad':True,'KeepAlive':False,'ExitTimeOut':65,
         'EnvironmentVariables':{'PATH':os.environ['PATH'],'HOME':os.environ['HOME']},
         'StandardOutPath':runtime+'/launchd-stdout.log','StandardErrorPath':runtime+'/launchd-stderr.log'}
with open(target,'wb') as f: plistlib.dump(payload,f)
os.chmod(target,0o600)
PY
    plutil -lint "$PLIST" >/dev/null || fail plist_invalid
}
check() {
    local service_pid origin version raw
    service_pid=$(pid) || fail launchd_unavailable
    owned "$service_pid" || fail owned_service_not_running
    origin=$("$CLI" --config "$CONFIG" --env-file "$ENV_FILE" config endpoint) || fail config_invalid
    version=$(cat "$RUNTIME/current/version")
    raw=$(curl --fail --silent --connect-timeout 2 --max-time 3 "$origin/readyz") || fail service_not_ready
    printf '%s' "$raw" | python3 -c 'import json,sys; s=json.load(sys.stdin); assert s["pid"]==int(sys.argv[1]) and s["version"]==sys.argv[2] and s["ready"]; print(json.dumps(s,ensure_ascii=False))' "$service_pid" "$version" || fail runtime_identity_mismatch
}
stop_owned() {
    local service_pid deadline
    service_pid=$(pid) || service_pid=0
    [[ "$service_pid" == 0 ]] || owned "$service_pid" || fail process_not_owned
    if launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1; then launchctl bootout "$DOMAIN/$LABEL" >/dev/null 2>&1 || fail launchd_stop_failed; fi
    deadline=$((SECONDS+65))
    while [[ "$service_pid" != 0 ]] && kill -0 "$service_pid" 2>/dev/null; do
        [[ $SECONDS -lt $deadline ]] || fail stop_unconfirmed
        sleep 0.2
    done
}
start_owned() {
    [[ -x "$SERVER" && -x "$CLI" && -f "$CONFIG" && -f "$ENV_FILE" ]] || fail setup_or_build_required
    if launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1; then check; return; fi
    write_plist
    launchctl bootstrap "$DOMAIN" "$PLIST" || fail launchd_start_failed
    local deadline=$((SECONDS+${ANYBOT_START_TIMEOUT:-30}))
    while ! (check >/dev/null 2>&1); do
        if [[ $SECONDS -ge $deadline ]]; then stop_owned; fail startup_not_ready; fi
        sleep 0.2
    done
    check
}
case ${1:-status} in
    build) build;;
    start) start_owned;;
    stop) stop_owned;;
    restart) stop_owned; start_owned;;
    status|doctor) check;;
    logs) [[ ${2:-100} =~ ^[0-9]+$ ]] || fail invalid_line_count; tail -n "${2:-100}" "$("$CLI" --config "$CONFIG" --env-file "$ENV_FILE" config log-file)";;
    *) fail usage_build_start_stop_restart_status_logs_doctor;;
esac
