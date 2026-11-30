#!/usr/bin/env bash
# candidate-evidence.sh - assemble the release-candidate evidence package.
#
# Produces what the review and acceptance gates need (arch v0.2, "开发依赖与唯一
# 发布门槛" item 4): per-artifact name + bytes + SHA-256, the frontend dist listing
# and a whole-dist digest, the before/after digest of the embedded binary, test
# tallies that fail the run when anything fails, and four entry-point smokes.
#
#   scripts/candidate-evidence.sh [options]
#
#   --version <ver>        version stamped into the binaries (default: version.txt line 1)
#   --out-dir <dir>        evidence directory (default: candidate-evidence/<utc>-<sha7>)
#   --compare <run.json>   also append a reproducibility comparison against that run
#   --compare-only <a> <b> print the comparison of two run.json files and exit
#   --skip-web             reuse an existing web/dist instead of npm ci + build
#   --skip-smoke           skip the entry-point smokes
#   -h | --help            this text
#
# The source tree is never modified: the embedded build uses "go build -overlay",
# so the committed internal/webfs/dist placeholder stays untouched. The script
# re-checks "git status" at the end and fails if a tracked file changed.
#
# Docker is NOT verified here - excluded by owner decision; the run records that
# explicitly and never silently omits it.
#
# Exit status: 0 when every check passed, 1 when any check failed.
set -uo pipefail

REPO_ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$REPO_ROOT" || exit 1

VERSION=""
OUT_DIR=""
COMPARE_WITH=""
SKIP_WEB=0
SKIP_SMOKE=0

usage() { sed -n '2,25p' "$0" | sed 's/^# \{0,1\}//'; }

while [ $# -gt 0 ]; do
  case "$1" in
    --version) VERSION=${2:?--version needs a value}; shift 2 ;;
    --out-dir) OUT_DIR=${2:?--out-dir needs a value}; shift 2 ;;
    --compare) COMPARE_WITH=${2:?--compare needs a value}; shift 2 ;;
    --compare-only)
      shift
      [ $# -ge 2 ] || { echo "--compare-only needs two run.json paths" >&2; exit 2; }
      exec node -e '
const fs=require("fs");
function load(p){const d=JSON.parse(fs.readFileSync(p,"utf8"));const m=new Map();
  for(const a of d.artifacts||[]) m.set(a.kind+":"+a.target,a);
  const dist=new Map();
  for(const e of (d.webDist&&d.webDist.entries)||[]) dist.set(e.path,e);
  return {d,m,dist};}
const A=load(process.argv[1]), B=load(process.argv[2]);
const keys=[...new Set([...A.m.keys(),...B.m.keys()])].sort();
let diff=0, same=0;
console.log("| Artifact | Run A sha256 | Run B sha256 | Same |");
console.log("|---|---|---|---|");
for(const k of keys){const a=A.m.get(k), b=B.m.get(k);
  const ha=a?a.sha256:"missing", hb=b?b.sha256:"missing";
  const eq=ha===hb; eq?same++:diff++;
  console.log(`| ${k} | \`${ha.slice(0,16)}\` | \`${hb.slice(0,16)}\` | ${eq?"yes":"**no**"} |`);}
const da=A.d.webDist?A.d.webDist.digest:"missing", db=B.d.webDist?B.d.webDist.digest:"missing";
const deq=da===db; deq?same++:diff++;
console.log(`| web-dist (whole digest) | \`${da.slice(0,16)}\` | \`${db.slice(0,16)}\` | ${deq?"yes":"**no**"} |`);
console.log("");
console.log(`${same} digest(s) identical, ${diff} different.`);
console.log("");
console.log("Scope: this compares two runs of the same commit. Go builds embed no timestamps here");
console.log("(deterministic -trimpath, no VCS stamping in the script), so identical output on the same");
console.log("machine and toolchain is expected - it does NOT prove cross-machine reproducibility.");
' "$1" "$2" ;;
    --skip-web) SKIP_WEB=1; shift ;;
    --skip-smoke) SKIP_SMOKE=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done

# ---------------------------------------------------------------- utilities
SHA_BIN=""
if command -v sha256sum >/dev/null 2>&1; then SHA_BIN=sha256sum
elif command -v shasum >/dev/null 2>&1; then SHA_BIN="shasum -a 256"
fi
[ -n "$SHA_BIN" ] || { echo "FAIL: no sha256sum/shasum available" >&2; exit 2; }

sha256_of() { $SHA_BIN "$1" | cut -c1-64; }
bytes_of()  { wc -c < "$1" | tr -d ' '; }

# jstr escapes a value for a JSON string body.
jstr() {
  printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' | tr -d '\r' \
    | awk 'BEGIN{ORS=""} {if (NR>1) printf "\\n"; printf "%s", $0}'
}

FAILURES=()
note_fail() { FAILURES+=("$1"); printf 'FAIL  %s\n' "$1" >&2; }
step() { printf '\n=== %s\n' "$1"; }

# ---------------------------------------------------------------- run layout
GIT_SHA=$(git rev-parse HEAD)
GIT_SHA7=$(printf '%s' "$GIT_SHA" | cut -c1-7)
GIT_BRANCH=$(git rev-parse --abbrev-ref HEAD)
RUN_UTC=$(date -u +%Y-%m-%dT%H:%M:%SZ)
RUN_STAMP=$(date -u +%Y%m%dT%H%M%SZ)

[ -n "$VERSION" ] || VERSION=$(head -n 1 version.txt | tr -d '\r')
[ -n "$VERSION" ] || VERSION=dev
[ -n "$OUT_DIR" ] || OUT_DIR="candidate-evidence/${RUN_STAMP}-${GIT_SHA7}"

case "$OUT_DIR" in /*|[A-Za-z]:*) ABS_OUT=$OUT_DIR ;; *) ABS_OUT="$REPO_ROOT/$OUT_DIR" ;; esac
mkdir -p "$ABS_OUT" || { echo "FAIL: cannot create $ABS_OUT" >&2; exit 2; }

WORK=$(mktemp -d "${TMPDIR:-/tmp}/candidate-evidence.XXXXXX") || { echo "FAIL: mktemp" >&2; exit 2; }
START_DIRTY=$(git status --porcelain --untracked-files=no | wc -l | tr -d ' ')

PIDS=()
kill_pid() {
  local p=$1
  [ -n "$p" ] || return 0
  taskkill /F /T /PID "$p" >/dev/null 2>&1 || true
  kill -9 "$p" 2>/dev/null || true
}
cleanup() { local p; for p in ${PIDS[@]+${PIDS[@]}}; do kill_pid "$p"; done; rm -rf "$WORK" 2>/dev/null || true; }
trap cleanup EXIT INT TERM

ART_TSV="$WORK/artifacts.tsv"; : > "$ART_TSV"    # kind target path bytes sha256
DIST_TSV="$WORK/distfiles.tsv"; : > "$DIST_TSV"  # relpath bytes sha256
SMOKE_TSV="$WORK/smoke.tsv"; : > "$SMOKE_TSV"    # entry check expected actual result note
TEST_TSV="$WORK/tests.tsv"; : > "$TEST_TSV"      # suite pkgok pkgfail cases failed skipped secs result

record_artifact() { printf '%s\t%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$4" "$5" >> "$ART_TSV"; }
record_smoke()    { printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$4" "$5" "$6" >> "$SMOKE_TSV"; }

rel() { case "$1" in "$REPO_ROOT"/*) printf '%s' "${1#$REPO_ROOT/}" ;; *) printf '%s' "$1" ;; esac; }
winpath() { cygpath -m "$1" 2>/dev/null || printf '%s' "$1"; }

exe() { case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) printf '%s.exe' "$1" ;; *) printf '%s' "$1" ;; esac; }

http_code()   { curl -s -o /dev/null -w '%{http_code}' --max-time 15 "$1" 2>/dev/null || echo 000; }
http_header() { curl -s -D - -o /dev/null --max-time 15 "$1" 2>/dev/null | tr -d '\r'; }
http_body()   { curl -s --max-time 15 "$1" 2>/dev/null || true; }
cache_control() { http_header "$1" | grep -i '^cache-control:' | sed -e 's/^[Cc]ache-[Cc]ontrol:[[:space:]]*//' | tr -d ' \r'; }

free_port() {
  local base=${1:-18000} p
  for p in $(seq "$base" $((base + 400))); do
    if ! ( exec 3<>/dev/tcp/127.0.0.1/"$p" ) 2>/dev/null; then printf '%s' "$p"; return 0; fi
  done
  return 1
}

wait_http() {
  local url=$1 n=${2:-60} i=0
  while [ "$i" -lt "$n" ]; do
    [ "$(http_code "$url")" != 000 ] && return 0
    sleep 0.5; i=$((i + 1))
  done
  return 1
}

start_bg() { # dir cmd... -> echoes pid
  local dir=$1; shift
  ( cd "$dir" && "$@" > "$WORK/bg.log" 2>&1 & echo $! )
}

step "candidate ${GIT_SHA} (${GIT_BRANCH}), version ${VERSION}"
printf 'evidence dir: %s\n' "$ABS_OUT"

# ------------------------------------------------------------------- 1. build
step "build matrix: scripts/build-go.sh --all"
BIN_DIR="$WORK/bin"
mkdir -p "$BIN_DIR"
if sh scripts/build-go.sh --all --out "$(winpath "$BIN_DIR")" --version "$VERSION" > "$WORK/build-all.log" 2>&1; then
  while IFS= read -r f; do
    [ -f "$f" ] || continue
    base=$(basename "$f")
    target=$(printf '%s' "$base" | sed -e "s/^taosync-${VERSION}-//" -e 's/\.exe$//')
    record_artifact main "$target" "$(rel "$f")" "$(bytes_of "$f")" "$(sha256_of "$f")"
  done <<< "$(find "$BIN_DIR" -maxdepth 1 -type f | LC_ALL=C sort)"
  echo "build ok: $(grep -c . "$ART_TSV" || echo 0) main artifacts"
else
  note_fail "build-go.sh --all failed (see build-all.log)"
  cp "$WORK/build-all.log" "$ABS_OUT/" 2>/dev/null || true
fi
TARGET_COUNT=$(grep -c . "$ART_TSV" 2>/dev/null || echo 0)
[ "$TARGET_COUNT" -eq 11 ] || note_fail "build matrix produced ${TARGET_COUNT} targets, expected 11"

step "apiServer artifacts (linux/amd64, windows/amd64, darwin/arm64)"
for t in linux/amd64 windows/amd64 darwin/arm64; do
  goos=${t%%/*}; goarch=${t##*/}
  out="$BIN_DIR/taosync-api-$goos-$goarch"
  [ "$goos" = windows ] && out="$out.exe"
  if CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go build -trimpath -ldflags '-s -w' \
       -o "$(winpath "$out")" ./cmd/taosync-api > "$WORK/api-$goos-$goarch.log" 2>&1; then
    record_artifact api "$goos/$goarch" "$(rel "$out")" "$(bytes_of "$out")" "$(sha256_of "$out")"
  else
    note_fail "cmd/taosync-api build failed for $t"
    cp "$WORK/api-$goos-$goarch.log" "$ABS_OUT/" 2>/dev/null || true
  fi
done

# ---------------------------------------------------------------- 2. frontend
step "frontend: npm ci + npm run build"
DIST="$REPO_ROOT/web/dist"
DIST_DIGEST=""; DIST_FILES=0; DIST_BYTES=0
if [ "$SKIP_WEB" -eq 1 ] && [ -d "$DIST" ]; then
  echo "reusing existing web/dist (--skip-web)"
else
  npm_ci_ok=0
  for attempt in 1 2; do
    if ( cd web && npm ci ) > "$WORK/npm-ci.log" 2>&1; then npm_ci_ok=1; break; fi
    echo "npm ci attempt $attempt failed" >&2
  done
  if [ "$npm_ci_ok" -eq 1 ]; then
    if ( cd web && npm run build ) > "$WORK/npm-build.log" 2>&1; then
      echo "npm run build ok"
    else
      note_fail "npm run build failed (see npm-build.log)"
      cp "$WORK/npm-build.log" "$ABS_OUT/" 2>/dev/null || true
    fi
  else
    note_fail "npm ci failed after retry (see npm-ci.log)"
    cp "$WORK/npm-ci.log" "$ABS_OUT/" 2>/dev/null || true
  fi
fi
if [ -d "$DIST" ]; then
  while IFS= read -r f; do
    [ -f "$f" ] || continue
    relp=${f#"$DIST"/}
    printf '%s\t%s\t%s\n' "$relp" "$(bytes_of "$f")" "$(sha256_of "$f")" >> "$DIST_TSV"
  done <<< "$(find "$DIST" -type f | LC_ALL=C sort)"
  DIST_FILES=$(grep -c . "$DIST_TSV" || echo 0)
  DIST_BYTES=$(awk -F'\t' '{s+=$2} END{print s+0}' "$DIST_TSV")
  # Whole-dist digest: hash the sorted "<sha256>  <path>" lines.
  DIST_DIGEST=$(LC_ALL=C sort "$DIST_TSV" | awk -F'\t' '{printf "%s  %s\n", $3, $1}' | $SHA_BIN | cut -c1-64)
  record_artifact web-dist "whole-dist" "web/dist" "$DIST_BYTES" "$DIST_DIGEST"
  cp "$DIST_TSV" "$ABS_OUT/dist-files.tsv" 2>/dev/null || true
  echo "dist: ${DIST_FILES} files, ${DIST_BYTES} bytes, digest ${DIST_DIGEST}"
else
  note_fail "web/dist not produced; the embedded build cannot run"
fi

# ------------------------------------------------------------- 3. embedding
step "embedding: cmd/taosync before/after web/dist via -overlay"
PLAIN_BIN=$(exe "$BIN_DIR/taosync-plain")
EMBED_BIN=$(exe "$BIN_DIR/taosync-embedded")
PLAIN_OK=0; EMBED_OK=0

if go build -trimpath -ldflags "-s -w -X main.Version=${VERSION}" -o "$(winpath "$PLAIN_BIN")" ./cmd/taosync \
     > "$WORK/build-plain.log" 2>&1; then
  PLAIN_OK=1
  record_artifact main-placeholder "host" "$(rel "$PLAIN_BIN")" "$(bytes_of "$PLAIN_BIN")" "$(sha256_of "$PLAIN_BIN")"
else
  note_fail "placeholder build failed (see build-plain.log)"
  cp "$WORK/build-plain.log" "$ABS_OUT/" 2>/dev/null || true
fi

if [ -d "$DIST" ]; then
  OV="$WORK/overlay"; mkdir -p "$OV"
  rm -rf "$WORK/webfs-copy"
  mkdir -p "$WORK/webfs-copy"
  cp -a internal/webfs/dist/. "$WORK/webfs-copy"/ 2>/dev/null || true
  cp -a "$DIST"/. "$WORK/webfs-copy"/ 2>/dev/null || true
  REPLACE=""
  while IFS= read -r f; do
    [ -f "$f" ] || continue
    relp=${f#"$WORK/webfs-copy"/}
    entry="\"internal/webfs/dist/$(jstr "$relp")\":\"$(winpath "$f")\""
    if [ -z "$REPLACE" ]; then REPLACE="$entry"; else REPLACE="$REPLACE,$entry"; fi
  done <<< "$(find "$WORK/webfs-copy" -type f | LC_ALL=C sort)"
  printf '{"Replace":{%s}}\n' "$REPLACE" > "$OV/overlay.json"
  if go build -overlay "$(winpath "$OV/overlay.json")" \
       -trimpath -ldflags "-s -w -X main.Version=${VERSION}" -o "$(winpath "$EMBED_BIN")" ./cmd/taosync \
       > "$WORK/build-embed.log" 2>&1; then
    EMBED_OK=1
    record_artifact main-embedded "host" "$(rel "$EMBED_BIN")" "$(bytes_of "$EMBED_BIN")" "$(sha256_of "$EMBED_BIN")"
    echo "embedded: $(bytes_of "$EMBED_BIN") bytes sha256 $(sha256_of "$EMBED_BIN")"
    [ "$PLAIN_OK" -eq 1 ] && echo "placeholder: $(bytes_of "$PLAIN_BIN") bytes sha256 $(sha256_of "$PLAIN_BIN")"
  else
    note_fail "embedded build failed (see build-embed.log)"
    cp "$WORK/build-embed.log" "$ABS_OUT/" 2>/dev/null || true
  fi
fi

# ------------------------------------------------------------------- 4. tests
step "tests: go test ./... -count=1"
go test ./... -count=1 -json > "$WORK/gotest.json" 2> "$WORK/gotest.err"
GO_EXIT=$?
read -r GO_PKG_OK GO_PKG_FAIL GO_CASES GO_FAILED GO_SKIPPED GO_SECS <<EOF
$(awk '
  /"Action":"(pass|fail)"/ && !/"Test":"/ {
    if ($0 ~ /"Action":"pass"/) pok++; else pfail++;
  }
  /"Action":"(pass|fail|skip)"/ && /"Test":"/ {
    match($0, /"Test":"[^"]*"/);
    t = substr($0, RSTART + 8, RLENGTH - 9);
    if (index(t, "/") == 0) {
      if ($0 ~ /"Action":"pass"/) cases++;
      else if ($0 ~ /"Action":"fail"/) { cases++; cfail++; }
      else skipped++;
    }
  }
  /"Elapsed":/ && !/"Test":"/ {
    match($0, /"Elapsed":[0-9.]+/);
    split(substr($0, RSTART, RLENGTH), p, ":");
    secs += p[2];
  }
  END { printf "%d %d %d %d %d %d\n", pok + 0, pfail + 0, cases + 0, cfail + 0, skipped + 0, secs + 0 }
' "$WORK/gotest.json")
EOF
printf 'go\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$GO_PKG_OK" "$GO_PKG_FAIL" "$GO_CASES" "$GO_FAILED" "$GO_SKIPPED" "$GO_SECS" \
  "$([ "$GO_EXIT" -eq 0 ] && echo pass || echo fail)" >> "$TEST_TSV"
echo "go test: ${GO_PKG_OK} pkg ok, ${GO_PKG_FAIL} pkg fail, ${GO_CASES} cases, ${GO_FAILED} failed, ${GO_SKIPPED} skipped, ${GO_SECS}s (exit ${GO_EXIT})"
if [ "$GO_EXIT" -ne 0 ]; then
  note_fail "go test ./... exited ${GO_EXIT} (${GO_FAILED} failing top-level cases)"
  cp "$WORK/gotest.json" "$ABS_OUT/" 2>/dev/null || true
  [ -s "$WORK/gotest.err" ] && head -40 "$WORK/gotest.err" >&2
fi

step "tests: npm test (vitest json reporter)"
if [ -d web/node_modules ]; then
  ( cd web && npx vitest run --reporter=json --outputFile="$(winpath "$WORK/vitest.json")" ) \
    > "$WORK/npm-test.log" 2>&1
  NPM_EXIT=$?
  if [ -f "$WORK/vitest.json" ]; then
    read -r VT_TOTAL VT_PASS VT_FAIL VT_SUITES <<EOF
$(node -e 'try{const d=require(process.argv[1]);console.log([d.numTotalTests||0,d.numPassedTests||0,d.numFailedTests||0,d.numTotalTestSuites||0].join(" "));}catch(e){console.log("0 0 0 0")}' "$(winpath "$WORK/vitest.json")")
EOF
    printf 'npm\t%s\t0\t%s\t%s\t0\t0\t%s\n' "$VT_SUITES" "$VT_TOTAL" "$VT_FAIL" \
      "$([ "$NPM_EXIT" -eq 0 ] && echo pass || echo fail)" >> "$TEST_TSV"
    echo "npm test: ${VT_SUITES} files, ${VT_TOTAL} cases, ${VT_PASS} passed, ${VT_FAIL} failed (exit ${NPM_EXIT})"
  else
    printf 'npm\t0\t0\t0\t0\t0\t0\tfail\n' >> "$TEST_TSV"
    note_fail "npm test produced no JSON report (see npm-test.log)"
    cp "$WORK/npm-test.log" "$ABS_OUT/" 2>/dev/null || true
  fi
  [ "$NPM_EXIT" -ne 0 ] && note_fail "npm test exited ${NPM_EXIT}"
else
  printf 'npm\t0\t0\t0\t0\t0\t0\tskipped\n' >> "$TEST_TSV"
  echo "npm test skipped: web/node_modules absent"
fi

# ----------------------------------------------------------------- 5. smokes
HOST_GOOS=$(go env GOOS 2>/dev/null); HOST_GOARCH=$(go env GOARCH 2>/dev/null)
API_BIN=$(exe "$BIN_DIR/taosync-api-${HOST_GOOS}-${HOST_GOARCH}")

# --- web + desktop: one start of the embedded host product covers both entries.
if [ "$SKIP_SMOKE" -eq 1 ]; then
  step "smokes skipped (--skip-smoke)"
  for e in web desktop apiServer; do
    record_smoke "$e" "all" "n/a" "not run" skipped "--skip-smoke"
  done
elif [ "$EMBED_OK" -eq 1 ] && [ -f "$EMBED_BIN" ]; then
  step "smoke: web + desktop (embedded product, ${HOST_GOOS}/${HOST_GOARCH})"
  S1="$WORK/smoke-main"; mkdir -p "$S1/data"; cp -r locales "$S1/locales" 2>/dev/null || true
  PORT1=$(free_port 18100) || PORT1=18100
  PID1=$(start_bg "$S1" env TAO_PORT="$PORT1" TAO_PASSWORD=Candidate-Pass-1 "$EMBED_BIN" --data data)
  PIDS+=("$PID1")
  if wait_http "http://127.0.0.1:$PORT1/" 60; then
    BASE="http://127.0.0.1:$PORT1"
    C=$(http_code "$BASE/"); H=$(cache_control "$BASE/")
    record_smoke web "GET /" "200 + no-store" "${C} + ${H:-none}" "$([ "$C" = 200 ] && [ "$H" = no-store ] && echo pass || echo fail)" "embedded dist"
    { [ "$C" = 200 ] && [ "$H" = no-store ]; } || note_fail "web: GET / was ${C} cache-control '${H:-none}'"

    CI=$(http_code "$BASE/index.html"); HI=$(cache_control "$BASE/index.html")
    record_smoke web "GET /index.html" "200 + no-store" "${CI} + ${HI:-none}" "$([ "$CI" = 200 ] && [ "$HI" = no-store ] && echo pass || echo fail)" ""
    { [ "$CI" = 200 ] && [ "$HI" = no-store ]; } || note_fail "web: GET /index.html was ${CI} cache-control '${HI:-none}'"

    ASSET=$(find "$DIST/assets" -maxdepth 1 -name '*.js' -printf '%f\n' 2>/dev/null | head -1 || true)
    if [ -n "$ASSET" ]; then
      CA=$(http_code "$BASE/assets/$ASSET")
      record_smoke web "GET /assets/$ASSET" "200" "$CA" "$([ "$CA" = 200 ] && echo pass || echo fail)" "real dist asset"
      [ "$CA" = 200 ] || note_fail "web: real asset /assets/${ASSET} was ${CA}"
    fi

    CM=$(http_code "$BASE/assets/missing-candidate-probe.js")
    record_smoke web "GET /assets/missing-candidate-probe.js" "404, no SPA fallback" "$CM" "$([ "$CM" = 404 ] && echo pass || echo fail)" ""
    [ "$CM" = 404 ] || note_fail "web: missing asset returned ${CM}, expected 404"

    curl -s -o "$WORK/login.json" -H 'Content-Type: application/json' \
      -d '{"userName":"admin","passwd":"Candidate-Pass-1"}' "$BASE/svr/noAuth/login" 2>/dev/null || true
    LOGIN_CODE=$(sed -n 's/.*"code":\([0-9]*\).*/\1/p' "$WORK/login.json" 2>/dev/null | head -1)
    record_smoke desktop "GET / (product boots)" "200" "$C" "$([ "$C" = 200 ] && echo pass || echo fail)" "${HOST_GOOS}/${HOST_GOARCH} product"
    record_smoke desktop "POST /svr/noAuth/login" "code 200" "code ${LOGIN_CODE:-none}" "$([ "${LOGIN_CODE:-0}" = 200 ] && echo pass || echo fail)" "admin / temp password"
    [ "${LOGIN_CODE:-0}" = 200 ] || note_fail "desktop: login returned code ${LOGIN_CODE:-none}"
    echo "boot log: $(tr '\n' ' | ' < "$WORK/bg.log" 2>/dev/null | cut -c1-200)"
  else
    for e in web desktop; do
      record_smoke "$e" "all" "200" "no response in 30s" fail "main service did not start"
    done
    note_fail "main service did not answer on port ${PORT1} (see main-server.log)"
    cp "$WORK/bg.log" "$ABS_OUT/main-server.log" 2>/dev/null || true
  fi
  kill_pid "$PID1"

  # --- apiServer
  step "smoke: apiServer (/health, /v1/stats, latest.json)"
  if [ -f "$API_BIN" ]; then
    S2="$WORK/smoke-api"; mkdir -p "$S2"
    PORT2=$(free_port 18300) || PORT2=18300
    cat > "$S2/config.yaml" <<YAML
server:
  host: 127.0.0.1
  port: ${PORT2}
  public_base_url: http://127.0.0.1:${PORT2}
  signing_secret: candidate-evidence-signing-secret-32-chars
  session_ttl: 300
  max_sessions_per_ip: 10
  trust_proxy_headers: false
trust:
  api_key: 'candidate-evidence-api-key-0123456789'
aliyun:
  client_id: candidate-app-id
  client_secret: candidate-app-secret
YAML
    PID2=$(start_bg "$S2" "$API_BIN" --config config.yaml)
    PIDS+=("$PID2")
    if wait_http "http://127.0.0.1:$PORT2/health" 60; then
      AB="http://127.0.0.1:$PORT2"
      CH=$(http_code "$AB/health"); BH=$(http_body "$AB/health")
      record_smoke apiServer "GET /health" "200 status=ok" "${CH} ${BH}" "$([ "$CH" = 200 ] && printf '%s' "$BH" | grep -q '"status":"ok"' && echo pass || echo fail)" ""
      { [ "$CH" = 200 ] && printf '%s' "$BH" | grep -q '"status":"ok"'; } || note_fail "apiServer: /health was ${CH} '${BH}'"

      CS=$(http_code "$AB/v1/stats"); BS=$(http_body "$AB/v1/stats")
      record_smoke apiServer "GET /v1/stats" "200 JSON totals" "${CS} $(printf '%s' "$BS" | cut -c1-60)" "$([ "$CS" = 200 ] && printf '%s' "$BS" | grep -q 'files' && echo pass || echo fail)" ""
      { [ "$CS" = 200 ] && printf '%s' "$BS" | grep -q 'files'; } || note_fail "apiServer: /v1/stats was ${CS} '${BS}'"

      CLAT=$(http_code "$AB/latest.json")
      record_smoke apiServer "GET /latest.json" "200 manifest JSON" "$CLAT" "$([ "$CLAT" = 200 ] && echo pass || echo fail)" "empty registry on a fresh data dir"
      [ "$CLAT" = 200 ] || note_fail "apiServer: /latest.json was ${CLAT}"
    else
      record_smoke apiServer "GET /health" "200" "no response in 30s" fail "apiServer did not start"
      note_fail "apiServer did not answer on port ${PORT2} (see api-server.log)"
      cp "$WORK/bg.log" "$ABS_OUT/api-server.log" 2>/dev/null || true
    fi
    kill_pid "$PID2"
  else
    record_smoke apiServer "all" "n/a" "binary missing" fail "apiServer artifact not built"
    note_fail "apiServer smoke skipped: ${API_BIN} missing"
  fi
else
  step "smokes skipped: no embedded binary (build failed)"
  for e in web desktop apiServer; do
    record_smoke "$e" "all" "n/a" "embedded binary missing" fail "embed step failed"
  done
fi
# Docker is excluded by owner decision - recorded, never silently omitted.
record_smoke docker "docker build / container" "n/a" "not run" excluded "排除，见业主决定：远程 docker 引擎、容器端口本机不可达"

# ---------------------------------------------------- 6. tree is unchanged
step "source tree integrity check"
END_DIRTY=$(git status --porcelain --untracked-files=no | wc -l | tr -d ' ')
TRACKED_CLEAN=$([ "$START_DIRTY" = "$END_DIRTY" ] && echo true || echo false)
if [ "$TRACKED_CLEAN" != true ]; then
  note_fail "tracked files changed during the run (dirty count ${START_DIRTY} -> ${END_DIRTY})"
  git status --porcelain --untracked-files=no >&2
fi

# ------------------------------------------------------------- 7. render
GO_VER=$(go version 2>/dev/null | awk '{print $3}')
NODE_VER=$(node -v 2>/dev/null)
NPM_VER=$(npm -v 2>/dev/null)
HOST_OS=$(uname -srm 2>/dev/null)
HOST_N=$(nproc 2>/dev/null || echo 0)
HOST_NAME=$(hostname 2>/dev/null)
SELF=$(sha256_of scripts/candidate-evidence.sh 2>/dev/null | cut -c1-16)

PASS_SMOKE=$(awk -F'\t' '$5=="pass"' "$SMOKE_TSV" | grep -c . || echo 0)
TOTAL_SMOKE=$(awk -F'\t' '$5!="excluded"' "$SMOKE_TSV" | grep -c . || echo 0)

RUN_JSON="$ABS_OUT/candidate-evidence.json"
{
  printf '{\n'
  printf '  "schema": "taosync-candidate-evidence/1",\n'
  printf '  "generatedAt": "%s",\n' "$(jstr "$RUN_UTC")"
  printf '  "candidate": {"sha": "%s", "branch": "%s", "version": "%s", "trackedFilesDirty": %s, "trackedFilesDirtyCount": %s},\n' \
    "$GIT_SHA" "$(jstr "$GIT_BRANCH")" "$(jstr "$VERSION")" \
    "$([ "$START_DIRTY" -gt 0 ] && echo true || echo false)" "$START_DIRTY"
  printf '  "host": {"os": "%s", "name": "%s", "cpus": %s},\n' \
    "$(jstr "$HOST_OS")" "$(jstr "$HOST_NAME")" "$(printf '%s' "$HOST_N" | grep -E '^[0-9]+$' || echo 0)"
  printf '  "toolchain": {"go": "%s", "node": "%s", "npm": "%s"},\n' \
    "$(jstr "$GO_VER")" "$(jstr "$NODE_VER")" "$(jstr "$NPM_VER")"
  printf '  "evidenceScript": {"path": "scripts/candidate-evidence.sh", "sha256Prefix16": "%s"},\n' "$SELF"
  printf '  "artifacts": [\n'
  awk -F'\t' 'BEGIN{n=0} {if (n++) printf ",\n"; printf "    {\"kind\":\"%s\",\"target\":\"%s\",\"path\":\"%s\",\"bytes\":%s,\"sha256\":\"%s\"}", $1,$2,$3,$4,$5} END{if(n) printf "\n"}' "$ART_TSV"
  printf '  ],\n'
  printf '  "webDist": {\n    "files": %s,\n    "bytes": %s,\n    "digest": "%s",\n    "entries": [\n' "$DIST_FILES" "$DIST_BYTES" "$DIST_DIGEST"
  awk -F'\t' 'BEGIN{n=0} {if (n++) printf ",\n"; printf "      {\"path\":\"%s\",\"bytes\":%s,\"sha256\":\"%s\"}", $1,$2,$3} END{if(n) printf "\n"}' "$DIST_TSV"
  printf '    ]\n  },\n'
  printf '  "tests": [\n'
  awk -F'\t' 'BEGIN{n=0} {if (n++) printf ",\n"; printf "    {\"suite\":\"%s\",\"packagesOk\":%s,\"packagesFailed\":%s,\"cases\":%s,\"failed\":%s,\"skipped\":%s,\"elapsedSeconds\":%s,\"result\":\"%s\"}", $1,$2,$3,$4,$5,$6,$7,$8} END{if(n) printf "\n"}' "$TEST_TSV"
  printf '  ],\n'
  printf '  "smokes": [\n'
  awk -F'\t' 'BEGIN{n=0} {if (n++) printf ",\n"; printf "    {\"entry\":\"%s\",\"check\":\"%s\",\"expected\":\"%s\",\"actual\":\"%s\",\"result\":\"%s\",\"note\":\"%s\"}", $1,$2,$3,$4,$5,$6} END{if(n) printf "\n"}' "$SMOKE_TSV"
  printf '  ],\n'
  printf '  "verification": {\n'
  printf '    "buildMatrixTargets": %s,\n' "$TARGET_COUNT"
  printf '    "smokesPassed": %s,\n' "$PASS_SMOKE"
  printf '    "smokesChecked": %s,\n' "$TOTAL_SMOKE"
  printf '    "trackedFilesUnchanged": %s,\n' "$TRACKED_CLEAN"
  printf '    "docker": "excluded-by-owner-decision",\n'
  printf '    "failures": ['
  if [ "${#FAILURES[@]}" -gt 0 ]; then
    first=1
    for f in "${FAILURES[@]}"; do
      [ "$first" -eq 1 ] || printf ', '
      printf '"%s"' "$(jstr "$f")"
      first=0
    done
  fi
  printf ']\n  }\n}\n'
} > "$RUN_JSON"

cp "$RUN_JSON" "$REPO_ROOT/candidate-evidence.json" 2>/dev/null || true

# Markdown for humans.
MD="$ABS_OUT/candidate-manifest.md"
{
  printf '# Candidate evidence: `%s`\n\n' "$GIT_SHA7"
  printf 'Generated %s by `scripts/candidate-evidence.sh` (script sha256 `%s...`).\n\n' "$RUN_UTC" "$SELF"
  printf -- '- Branch: `%s`\n' "$GIT_BRANCH"
  printf -- '- Candidate SHA: `%s`\n' "$GIT_SHA"
  printf -- '- Version stamped into binaries: `%s`\n' "$VERSION"
  printf -- '- Tracked files dirty at start: %s\n' "$([ "$START_DIRTY" -gt 0 ] && echo "yes (${START_DIRTY})" || echo 'no')"
  printf -- '- Source tree unchanged by this run: %s\n' "$TRACKED_CLEAN"
  printf -- '- Host: %s, %s CPUs, %s\n' "$(jstr "$HOST_OS")" "$HOST_N" "$(jstr "$HOST_NAME")"
  printf -- '- Toolchain: %s, node %s, npm %s\n\n' "$GO_VER" "$NODE_VER" "$NPM_VER"

  printf '## Build artifacts\n\n| Kind | Target | Bytes | SHA-256 |\n|---|---|---:|---|\n'
  awk -F'\t' '{printf "| %s | `%s` | %s | `%s` |\n", $1, $2, $4, substr($5,1,16)"..."}' "$ART_TSV"

  printf '\n## Frontend dist\n\n%s files, %s bytes.\n\nWhole-dist digest: `%s`\n\n' "$DIST_FILES" "$DIST_BYTES" "$DIST_DIGEST"
  printf 'The digest is the SHA-256 of the sorted per-file `<sha256>  <path>` lines, so changing any single file changes it.\n\n'

  printf '## Tests\n\n| Suite | Packages ok | Packages failed | Cases | Failed | Skipped | Seconds | Result |\n|---|---:|---:|---:|---:|---:|---:|---|\n'
  awk -F'\t' '{printf "| %s | %s | %s | %s | %s | %s | %s | %s |\n", $1,$2,$3,$4,$5,$6,$7,$8}' "$TEST_TSV"

  printf '\n## Entry-point smokes\n\n| Entry | Check | Expected | Actual | Result | Note |\n|---|---|---|---|---|---|\n'
  awk -F'\t' '{printf "| %s | %s | %s | %s | %s | %s |\n", $1,$2,$3,$4,$5,$6}' "$SMOKE_TSV"

  printf '\n## Results\n\n'
  if [ "${#FAILURES[@]}" -eq 0 ]; then
    printf 'All checks passed.\n'
  else
    printf '%d failure(s):\n\n' "${#FAILURES[@]}"
    for f in "${FAILURES[@]}"; do printf -- '- %s\n' "$f"; done
  fi

  printf '\n## Excluded: Docker\n\nDocker image build and the container smoke are **excluded by owner decision** - 排除，见业主决定.\n'
  printf 'The configured daemon is a remote engine and container ports are not reachable from this host,\n'
  printf 'so neither `docker build` nor a container smoke is meaningful here. They must be verified on a\n'
  printf 'runner with a local daemon before release; this manifest does not stand in for that check.\n\n'

  printf '## Reproducibility\n\n'
  printf 'Two things are easy to conflate, so they are separated here:\n\n'
  printf '1. **Same machine, same toolchain, same commit - reproducible.** Two runs of this script on the\n'
  printf '   same commit produce byte-identical binaries: the build pins `-trimpath`, the version comes from\n'
  printf '   `-ldflags` rather than the VCS, and no source file carries a timestamp. `--compare <run.json>`\n'
  printf '   appends the per-artifact digest comparison for exactly this check.\n'
  printf '2. **Different machine or toolchain - NOT guaranteed.** The Go linker embeds toolchain-dependent\n'
  printf '   build IDs and the `go` directive only fixes the language version, not the patch release. A\n'
  printf '   digest match across machines is a bonus, not a promise; treat a mismatch as expected and compare\n'
  printf '   behaviour (tests, smokes) instead. The npm/vite half additionally embeds content hashes that\n'
  printf '   are stable per lockfile but not across `npm` major versions.\n\n'
  printf 'This manifest therefore claims only category 1. Cross-machine reproducibility is unproven.\n'
} > "$MD"

if [ -n "$COMPARE_WITH" ] && [ -f "$COMPARE_WITH" ]; then
  {
    printf '\n## Reproducibility check against `%s`\n\n' "$(basename "$COMPARE_WITH")"
    "$0" --compare-only "$COMPARE_WITH" "$RUN_JSON"
  } >> "$MD" 2>/dev/null || printf '\n_Comparison helper failed; compare the two JSON files directly._\n' >> "$MD"
fi

cp "$MD" "$REPO_ROOT/doc/candidate-manifest.md" 2>/dev/null || true

printf '\nevidence: %s\nmanifest: %s\n' "$RUN_JSON" "$MD"
if [ "${#FAILURES[@]}" -ne 0 ]; then
  printf '\n%d failure(s):\n' "${#FAILURES[@]}" >&2
  for f in "${FAILURES[@]}"; do printf '  - %s\n' "$f" >&2; done
  exit 1
fi
exit 0
