#!/usr/bin/env bash
# Publish release archives using the configured R2_* environment variables.
#
#   scripts/publish-r2.sh <dist_dir> <version> [--receipt <path>]
set -euo pipefail
cd "$(dirname "$0")/.."
exec go run ./cmd/opensync-release r2 "$@"
