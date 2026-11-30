#!/usr/bin/env bash
# smoke-main-flow.sh - the end-to-end main flow on an isolated temporary tree.
#
#   scripts/smoke-main-flow.sh [--keep]
#
# Builds cmd/taosync, starts it against a throwaway data directory, then walks the
# path a real user takes:
#
#   login -> create local mounts -> create a sync job -> trigger it
#         -> assert the file really landed in the target with identical content
#         -> read the task history and assert the task succeeded
#
# Nothing outside the two temp trees is touched: the service data, the program and
# the mount roots are all created fresh, and mount roots deliberately live outside
# the program tree because storage.DefaultBoundary refuses mounts inside it.
#
# Exit status is 0 only when every step passed; a failure prints the step it stopped
# at, the server response and the server log. JSON is parsed with node, which this
# repository already requires to build web/.
set -uo pipefail

REPO_ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$REPO_ROOT" || exit 1

KEEP=0
if [ "$#" -gt 0 ] && [ "$1" = "--keep" ]; then KEEP=1; fi

# One temp root, resolved once, so every mktemp below shares it.
BASE_TMP=${TMPDIR:-/tmp}
WORK=$(mktemp -d "$BASE_TMP/smoke-main-flow.XXXXXX") || exit 1
# Mount roots live outside the program tree on purpose (see the header note).
FILES=$(mktemp -d "$BASE_TMP/smoke-main-files.XXXXXX") || exit 1
PID=""
step=0

cleanup() {
  if [ -n "$PID" ]; then
    taskkill /F /T /PID "$PID" >/dev/null 2>&1 || kill -9 "$PID" 2>/dev/null
  fi
  if [ "$KEEP" -eq 1 ]; then
    printf '\nwork dir kept: %s (mount roots: %s)\n' "$WORK" "$FILES"
    return
  fi
  rm -rf "$WORK" 2>/dev/null
  rm -rf "$FILES" 2>/dev/null
}
trap cleanup EXIT INT TERM

fail() {
  printf '\nFAIL at step %d: %s\n' "$step" "$1" >&2
  if [ -n "${2:-}" ]; then printf '  response: %s\n' "$2" >&2; fi
  if [ -f "$WORK/server.log" ]; then
    printf '  server log:\n' >&2
    sed -n '1,40p' "$WORK/server.log" >&2
  fi
  exit 1
}
pass() { printf '  ok  %s\n' "$1"; }

# field <expr> evaluates the expression against the JSON read from stdin.
field() {
  node -e 'let raw="";process.stdin.on("data",d=>raw+=d).on("end",()=>{try{const v=JSON.parse(raw);const out=eval(process.argv[1]);process.stdout.write(out===undefined||out===null?"":String(out))}catch(e){process.stdout.write("")}})' "$1"
}

PORT=""
for candidate in $(seq 18400 18700); do
  ( exec 3<>/dev/tcp/127.0.0.1/"$candidate" ) 2>/dev/null || { PORT=$candidate; break; }
done
[ -n "$PORT" ] || { echo "no free port available" >&2; exit 1; }
BASE="http://127.0.0.1:$PORT"
# curl is a native binary here, so it needs a Windows path, not the MSYS one.
COOKIE=$(cygpath -m "$WORK/cookies.txt" 2>/dev/null || echo "$WORK/cookies.txt")
PASSWORD="Smoke-Main-Flow-1"

step=1
printf 'step 1  build cmd/taosync\n'
BIN="$WORK/taosync"
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) BIN="$BIN.exe" ;; esac
if ! go build -o "$(cygpath -m "$BIN" 2>/dev/null || echo "$BIN")" ./cmd/taosync > "$WORK/build.log" 2>&1; then
  printf '\nFAIL at step 1: build failed\n' >&2
  cat "$WORK/build.log" >&2
  exit 1
fi
pass "built $(basename "$BIN")"

step=2
printf 'step 2  start the service on port %s with an isolated data dir\n' "$PORT"
mkdir -p "$WORK/data" "$FILES/src" "$FILES/dst" "$WORK/locales"
cp -a locales/. "$WORK/locales/" 2>/dev/null
printf 'hello from the main flow\n' > "$FILES/src/report.txt"
( cd "$WORK" && TAO_PORT="$PORT" TAO_PASSWORD="$PASSWORD" "$BIN" --data data > "$WORK/server.log" 2>&1 & echo $! > "$WORK/pid" )
PID=$(cat "$WORK/pid" 2>/dev/null)
ready=0
for _ in $(seq 1 60); do
  if [ "$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$BASE/" 2>/dev/null)" = "200" ]; then ready=1; break; fi
  sleep 0.5
done
[ "$ready" = 1 ] || fail "service did not answer on $BASE"
pass "service answered on $BASE"

step=3
printf 'step 3  login\n'
LOGIN=$(curl -s -c "$COOKIE" -H 'Content-Type: application/json' -d "{\"userName\":\"admin\",\"passwd\":\"$PASSWORD\"}" "$BASE/svr/noAuth/login")
[ "$(printf '%s' "$LOGIN" | field 'v.code')" = "200" ] || fail "login did not return code 200" "$LOGIN"
pass "logged in as $(printf '%s' "$LOGIN" | field 'v.data.userName')"

step=4
printf 'step 4  create local mounts src and dst\n'
SRC_ROOT=$(cygpath -m "$FILES/src" 2>/dev/null || echo "$FILES/src")
DST_ROOT=$(cygpath -m "$FILES/dst" 2>/dev/null || echo "$FILES/dst")
MOUNT_SRC=$(curl -s -b "$COOKIE" -H 'Content-Type: application/json' -d "{\"engineId\":1,\"name\":\"src\",\"driverType\":\"local\",\"config\":{\"root_path\":\"$SRC_ROOT\"}}" "$BASE/svr/storage")
[ "$(printf '%s' "$MOUNT_SRC" | field 'v.code')" = "200" ] || fail "could not create the source mount" "$MOUNT_SRC"
pass "source mount created"
MOUNT_DST=$(curl -s -b "$COOKIE" -H 'Content-Type: application/json' -d "{\"engineId\":1,\"name\":\"dst\",\"driverType\":\"local\",\"config\":{\"root_path\":\"$DST_ROOT\"}}" "$BASE/svr/storage")
[ "$(printf '%s' "$MOUNT_DST" | field 'v.code')" = "200" ] || fail "could not create the target mount" "$MOUNT_DST"
pass "target mount created"

step=5
printf 'step 5  create the sync job\n'
JOB_BODY='{"srcPath":"/src/","dstPath":"/dst/","alistId":1,"method":1,"interval":60,"isCron":0,"enable":1,"remark":"main flow","sourceMode":0}'
JOB=$(curl -s -b "$COOKIE" -H 'Content-Type: application/json' -d "$JOB_BODY" "$BASE/svr/job")
[ "$(printf '%s' "$JOB" | field 'v.code')" = "200" ] || fail "could not create the job" "$JOB"
JOB_ID=$(printf '%s' "$JOB" | field 'v.data.id')
[ -n "$JOB_ID" ] || fail "job response carried no id" "$JOB"
pass "job id=$JOB_ID"

step=6
printf 'step 6  trigger the job (the run really copies files)\n'
RUN=$(curl -s -b "$COOKIE" -H 'Content-Type: application/json' -X PUT -d "{\"id\":$JOB_ID}" "$BASE/svr/job")
[ "$(printf '%s' "$RUN" | field 'v.code')" = "200" ] || fail "trigger did not return code 200" "$RUN"
[ "$(printf '%s' "$RUN" | field 'v.data.started')" = "1" ] || fail "the run was not started" "$RUN"
pass "run started"

step=7
printf 'step 7  assert the file landed in the target with identical content\n'
[ -f "$FILES/dst/report.txt" ] || fail "target file missing: $FILES/dst/report.txt"
SOURCE_SUM=$(cksum < "$FILES/src/report.txt")
TARGET_SUM=$(cksum < "$FILES/dst/report.txt")
[ "$SOURCE_SUM" = "$TARGET_SUM" ] || fail "target content differs from the source"
pass "target file present and byte-identical ($(wc -c < "$FILES/dst/report.txt" | tr -d ' ') bytes)"

step=8
printf 'step 8  read the task history\n'
TASKS=$(curl -s -b "$COOKIE" "$BASE/svr/job?id=$JOB_ID")
[ "$(printf '%s' "$TASKS" | field 'v.code')" = "200" ] || fail "task history did not return code 200" "$TASKS"
TASK_STATUS=$(printf '%s' "$TASKS" | field 'v.data[0].status')
TASK_ID=$(printf '%s' "$TASKS" | field 'v.data[0].id')
[ -n "$TASK_STATUS" ] || fail "task history is empty" "$TASKS"
[ "$TASK_STATUS" = "2" ] || fail "task status = $TASK_STATUS, want 2 (success)" "$TASKS"
pass "task id=$TASK_ID status=2 (success)"

step=9
printf 'step 9  read the task item detail\n'
DETAIL=$(curl -s -b "$COOKIE" "$BASE/svr/job?taskId=$TASK_ID")
[ "$(printf '%s' "$DETAIL" | field 'v.code')" = "200" ] || fail "task detail did not return code 200" "$DETAIL"
ITEM_COUNT=$(printf '%s' "$DETAIL" | field '(Array.isArray(v.data)?v.data.length:0)')
[ "${ITEM_COUNT:-0}" -gt 0 ] || fail "task detail listed no items" "$DETAIL"
FILE_ITEM=$(printf '%s' "$DETAIL" | field 'JSON.stringify((v.data||[]).find(i=>i.fileName==="report.txt")||{})')
[ "$FILE_ITEM" != "{}" ] || fail "no item record for report.txt" "$DETAIL"
ITEM_STATUS=$(printf '%s' "$DETAIL" | field '(v.data||[]).find(i=>i.fileName==="report.txt").status')
ITEM_SIZE=$(printf '%s' "$DETAIL" | field '(v.data||[]).find(i=>i.fileName==="report.txt").fileSize')
[ "$ITEM_STATUS" = "2" ] || fail "item status = $ITEM_STATUS, want 2 (success)" "$DETAIL"
pass "task detail: ${ITEM_COUNT} item(s), report.txt status=2 fileSize=${ITEM_SIZE:-?}"

printf '\nmain flow passed: login -> mount -> job -> run -> file copied -> task success\n'
exit 0
