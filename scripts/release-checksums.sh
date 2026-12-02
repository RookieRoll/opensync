#!/usr/bin/env bash
# Run the Go release tool from the repository root.
#
#   scripts/release-checksums.sh dist [directory] <version>
#   scripts/release-checksums.sh collect <directory> <version> <output>
#   scripts/release-checksums.sh merge <previous|-> <addition> <output>
#   scripts/release-checksums.sh split [--probe] [--sources f] [--receipts d] \
#       <stable> <dev> <latest> [input...]
set -euo pipefail
cd "$(dirname "$0")/.."
exec go run ./cmd/opensync-release "$@"
