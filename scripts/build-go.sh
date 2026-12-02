#!/bin/sh
# Build the opensync main service (cmd/opensync) for one target or the whole matrix.
#
#   scripts/build-go.sh --target linux/amd64 --out dist --version 1.2.3 [--web-dist web/dist]
#   scripts/build-go.sh --all         --out dist --version 1.2.3 [--web-dist web/dist]
#   scripts/build-go.sh --list-targets
#
# Contract (consumed by CI and the Dockerfile):
#   --target <goos/goarch[/goarm]>   one target; linux/arm needs /v6 or /v7
#   --out <dir>                      output directory for the binaries
#   --version <ver>                  value of the version variable injected with ldflags
#   --web-dist <dir>                 copy this frontend build into internal/webfs/dist first
#   --all                            build every target of the release matrix
#   --list-targets                   print the matrix, one target per line
#
# Every build uses CGO_ENABLED=0 (the SQLite driver is pure Go) and -trimpath, and
# exits non-zero with the original go build output on failure.
set -eu

APP_NAME="opensync"
ENTRY="./cmd/opensync"
WEB_DIR="internal/webfs/dist"
# buildVersion is the variable cmd/opensync/main.go exposes to the update payload.
VERSION_VAR="main.Version"

TARGETS='windows/amd64 windows/arm64 darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 linux/386 linux/s390x linux/ppc64le linux/arm/v6 linux/arm/v7'

usage() {
  sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'
  exit 1
}

build_one() {
  target="$1"
  goos=${target%%/*}
  rest=${target#*/}
  goarch=${rest%%/*}
  goarm=""
  case "$rest" in
    */*) goarm=${rest#*/} ;;
  esac
  # Matches the frozen release asset naming: <app>-<version>-<os>-<arch>[-v<N>].
  suffix=$(echo "$target" | tr '/' '-')
  out_file="$OUT/${APP_NAME}-${VERSION}-${suffix}"
  if [ "$goos" = "windows" ]; then
    out_file="$out_file.exe"
  fi

  echo "building $target -> $out_file"
  # GOARM must be exported: it cannot appear inline after a conditional expansion.
  if [ -n "$goarm" ]; then
    GOARM=$(echo "$goarm" | sed 's/^v//')
    export GOARM
  else
    unset GOARM || true
  fi
  if ! CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
      go build -trimpath -ldflags "-s -w -X ${VERSION_VAR}=${VERSION}" \
      -o "$out_file" "$ENTRY"; then
    echo "build failed: $target" >&2
    exit 1
  fi
  # A single-target build also lands under the fixed name the workflows package
  # ($APP_NAME / $APP_NAME.exe). --all cannot use it: the targets share one --out.
  if [ "$BUILD_ALL" -eq 0 ]; then
    plain="$OUT/${APP_NAME}"
    if [ "$goos" = "windows" ]; then plain="$plain.exe"; fi
    cp "$out_file" "$plain"
  fi
}

TARGET=""
OUT=""
VERSION=""
WEB_DIST=""
BUILD_ALL=0

while [ $# -gt 0 ]; do
  case "$1" in
    --target) TARGET=${2:?--target needs a value}; shift 2 ;;
    --out) OUT=${2:?--out needs a value}; shift 2 ;;
    --version) VERSION=${2:?--version needs a value}; shift 2 ;;
    --web-dist) WEB_DIST=${2:?--web-dist needs a value}; shift 2 ;;
    --all) BUILD_ALL=1; shift ;;
    --list-targets) for target in $TARGETS; do echo "$target"; done; exit 0 ;;
    -h|--help) usage ;;
    *) echo "unknown argument: $1" >&2; usage ;;
  esac
done

cd "$(dirname "$0")/.."

if [ -z "$OUT" ]; then echo "missing --out" >&2; exit 1; fi
if [ -z "$VERSION" ]; then echo "missing --version" >&2; exit 1; fi
if [ "$BUILD_ALL" -eq 0 ] && [ -z "$TARGET" ]; then echo "missing --target or --all" >&2; exit 1; fi

web_backup=""
if [ -n "$WEB_DIST" ]; then
  if [ ! -d "$WEB_DIST" ]; then
    echo "--web-dist directory not found: $WEB_DIST" >&2
    exit 1
  fi
  # The committed placeholder is restored from this copy, so the working tree is
  # never left holding build output.
  web_backup=$(mktemp -d)
  cp -a "$WEB_DIR/." "$web_backup/"
  rm -rf "$WEB_DIR"
  mkdir -p "$WEB_DIR"
  cp -a "$WEB_DIST/." "$WEB_DIR/"
fi

restore_web() {
  if [ -n "$WEB_DIST" ] && [ -n "$web_backup" ]; then
    rm -rf "$WEB_DIR"
    mkdir -p "$WEB_DIR"
    cp -a "$web_backup/." "$WEB_DIR/"
    rm -rf "$web_backup"
  fi
}
# Restore the committed placeholder even when a build fails.
trap restore_web EXIT INT TERM

mkdir -p "$OUT"

if [ "$BUILD_ALL" -eq 1 ]; then
  for target in $TARGETS; do
    build_one "$target"
  done
else
  build_one "$TARGET"
fi

echo "all builds finished"
