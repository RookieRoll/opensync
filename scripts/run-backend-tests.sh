#!/usr/bin/env bash
# Thin wrapper over cmd/taosync-testrun. Replaces the retired
# scripts/run-backend-tests.py: every package runs in its own empty temp dir,
# leftover files fail the run, and an empty run is never green.
set -euo pipefail
cd "$(dirname "$0")/.."

# Build then exec so the tool's own exit code reaches CI (go run reports 1 for
# any non-zero child exit).
bin=$(mktemp -d)/taosync-testrun
trap 'rm -rf "$(dirname "$bin")"' EXIT
go build -o "$bin" ./cmd/taosync-testrun
exec "$bin" "$@"
