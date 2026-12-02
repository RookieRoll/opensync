#!/usr/bin/env bash
# Run Go packages with isolated temporary directories and check for leaked files.
set -euo pipefail
cd "$(dirname "$0")/.."

# Build then exec so the tool's own exit code reaches CI (go run reports 1 for
# any non-zero child exit).
bin=$(mktemp -d)/taosync-testrun
trap 'rm -rf "$(dirname "$bin")"' EXIT
go build -o "$bin" ./cmd/opensync-testrun
exec "$bin" "$@"
