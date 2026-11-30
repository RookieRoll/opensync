#!/usr/bin/env bash
# Thin wrapper around the Go release tool; replaces scripts/publish-r2.py for the
# publish-r2 job. Reads the same R2_* environment variables.
#
#   scripts/publish-r2.sh <dist_dir> <version> [--receipt <path>]
set -euo pipefail
cd "$(dirname "$0")/.."
exec go run ./cmd/taosync-release r2 "$@"
