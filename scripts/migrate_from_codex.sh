#!/usr/bin/env bash
set -euo pipefail
umask 077
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)
cd "$ROOT"
mkdir -p .runtime
go build -o .runtime/anybot-migrate ./cmd/anybot-migrate
exec .runtime/anybot-migrate "$@"
