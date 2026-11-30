#!/usr/bin/env bash
# Thin wrapper around the Go transfer benchmark; replaces
# scripts/benchmark-aliyun-transfer.py.
#
#   scripts/benchmark-aliyun-transfer.sh [--size-mib 64] [--workers 5] \
#       [--rate-mib-per-second 0] [--rounds 5] [--version <label>]
set -euo pipefail
cd "$(dirname "$0")/.."
exec go run ./cmd/taosync-release bench "$@"
