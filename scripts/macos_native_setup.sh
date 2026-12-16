#!/usr/bin/env bash
# Re-runnable native setup; keeps existing configuration and login stores.
set -euo pipefail
umask 077
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)
[[ $(uname -s) == Darwin ]] || { printf 'macos_required\n' >&2; exit 1; }
for tool in go python3 mysql curl launchctl; do command -v "$tool" >/dev/null || { printf 'missing_dependency=%s (install with Homebrew before retrying)\n' "$tool" >&2; exit 1; }; done
CONFIG=${ANYBOT_CONFIG:-"$ROOT/.private/dev/config.yaml"}
ENV_FILE=${ANYBOT_ENV_FILE:-"$ROOT/.private/dev/env"}
mkdir -p "$(dirname "$CONFIG")" "$(dirname "$ENV_FILE")"
if [[ ! -f "$CONFIG" ]]; then cp "$ROOT/config.yaml.template" "$CONFIG"; chmod 600 "$CONFIG"; fi
if [[ ! -f "$ENV_FILE" ]]; then
    read -r -s -p 'Password for the MySQL user configured in config.yaml: ' db_password
    printf '\n'
    printf 'ANYBOT_DB_PASSWORD="%s"\n' "$db_password" > "$ENV_FILE"
    unset db_password
    chmod 600 "$ENV_FILE"
fi
"$ROOT/bot_controller.sh" build
printf 'Configure the local MySQL database/user and engine profiles in %s, then run:\n' "$CONFIG"
printf '  .runtime/anybot --config "%s" --env-file "%s" db migrate\n' "$CONFIG" "$ENV_FILE"
printf '  ./bot_controller.sh start\n  .runtime/anybot --help\n'
printf 'Use the existing app/provider/model/profile CLI to initialize your App; keep secrets in the private env file.\n'
