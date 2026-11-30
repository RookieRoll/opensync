#!/usr/bin/env bash
# Thin wrapper around the Go release tool. The frozen Python implementation
# (scripts/release-checksums.py) is kept side by side for reference during the
# transition, but CI, the release jobs and the trust split call this wrapper, so
# no workflow runs Python any more.
#
#   scripts/release-checksums.sh dist [directory] <version>
#   scripts/release-checksums.sh collect <directory> <version> <output>
#   scripts/release-checksums.sh merge <previous|-> <addition> <output>
#   scripts/release-checksums.sh split [--probe] [--sources f] [--receipts d] \
#       <stable> <dev> <latest> [input...]
set -euo pipefail
cd "$(dirname "$0")/.."
exec go run ./cmd/taosync-release "$@"
