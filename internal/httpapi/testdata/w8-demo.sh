#!/usr/bin/env bash
set -u
B=http://127.0.0.1:18099
W=$(mktemp -d)
go build -o "$W/taosync.exe" ./cmd/opensync || exit 1
go run ./internal/httpapi/testdata/peers "$W/peers.txt" & PEER=$!
for i in $(seq 1 60); do [ -f "$W/peers.txt" ] && break; sleep 1; done
OPENLIST=$(sed -n 's/^openlist=//p' "$W/peers.txt")
NOTIFY=$(sed -n 's/^notify=//p' "$W/peers.txt")
mkdir -p "$W/data"
cp -r locales "$W/" 2>/dev/null
cd "$W" || exit 1
TAO_PORT=18099 TAO_PASSWORD=Test-Passw0rd ./taosync.exe --data "$W/data" > "$W/server.log" 2>&1 &
SRV=$!
for i in $(seq 1 60); do curl -s -o /dev/null "$B/" && break; sleep 1; done
C="curl -s -b $W/c -c $W/c"
echo "### login"
$C -X POST "$B/svr/noAuth/login" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d '{"userName":"admin","passwd":"Test-Passw0rd"}'; echo
echo "### alist list (built-in only)"
$C "$B/svr/alist"; echo
echo "### alist add (validates the token through the peer's /api/me)"
$C -X POST "$B/svr/alist" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d "{\"url\":\"$OPENLIST\",\"token\":\"t0ken\",\"remark\":\"peer\"}"; echo
echo "### alist list again"
$C "$B/svr/alist"; echo
echo "### alist add against a dead address (failure path)"
$C -X POST "$B/svr/alist" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d '{"url":"http://127.0.0.1:1","token":"x"}'; echo
echo "### alist browse"
$C "$B/svr/alist?alistId=2&path=/"; echo
echo "### alist update (address change without token)"
$C -X PUT "$B/svr/alist" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d '{"id":2,"url":"http://127.0.0.1:2","remark":"peer"}'; echo
echo "### alist update (rename)"
$C -X PUT "$B/svr/alist" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d "{\"id\":2,\"url\":\"$OPENLIST\",\"remark\":\"peer-2\"}"; echo
echo "### alist delete built-in (protected)"
$C -X DELETE "$B/svr/alist" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d '{"id":1}'; echo
echo "### storage types"
$C "$B/svr/storage?types=1"; echo
echo "### storage unknown action"
$C "$B/svr/storage?action=nope" -H 'Accept-Language: en'; echo
echo "### storage add local mount"
mkdir -p "$W/../w8mnt-$RANDOM"
MNT=$(cd "$W/../w8mnt-"* && (pwd -W 2>/dev/null || pwd))
$C -X POST "$B/svr/storage" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d "{\"engineId\":1,\"name\":\"local-root\",\"driverType\":\"local\",\"config\":{\"root_path\":\"$MNT\"}}"; echo
echo "### storage list"
$C "$B/svr/storage?engineId=1"; echo
echo "### storage update concurrency"
$C -X PUT "$B/svr/storage" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d '{"id":1,"copyConcurrency":9}'; echo
echo "### storage update concurrency out of range"
$C -X PUT "$B/svr/storage" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d '{"id":1,"copyConcurrency":0}'; echo
echo "### storage localBrowse"
$C "$B/svr/storage?action=localBrowse&path=$MNT"; echo
echo "### notify add"
PARAMS="{\"url\":\"$NOTIFY/hook\",\"method\":\"POST\",\"contentType\":\"application/json\",\"needContent\":true,\"titleName\":\"title\",\"contentName\":\"content\"}"
$C -X POST "$B/svr/notify" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d "{\"notify\":{\"enable\":1,\"method\":0,\"params\":$(printf '%s' "$PARAMS" | sed 's/"/\\"/g' | sed 's/^/"/;s/$/"/'),\"remark\":\"peer\"}}"; echo
echo "### notify list"
$C "$B/svr/notify"; echo
echo "### notify test send"
$C -X POST "$B/svr/notify" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d "{\"notify\":{\"method\":0,\"params\":$(printf '%s' "$PARAMS" | sed 's/"/\\"/g' | sed 's/^/"/;s/$/"/')}}"; echo
echo "### notify edit with an out-of-range onlyFailed"
$C -X POST "$B/svr/notify" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d "{\"notify\":{\"enable\":1,\"method\":0,\"params\":$(printf '%s' "$PARAMS" | sed 's/"/\\"/g' | sed 's/^/"/;s/$/"/'),\"onlyFailed\":5}}"; echo
echo "### update info"
$C "$B/svr/settings/update"; echo
echo "### update check (no trust origin reachable, so checked=false)"
$C "$B/svr/settings/update/check"; echo
echo "### update releases (503 when no trust origin answers)"
$C -w ' HTTP=%{http_code}' "$B/svr/settings/update/releases"; echo
echo "### update upload without the update headers"
$C -X POST "$B/svr/settings/update/upload" -H 'Content-Type: application/json' -H 'X-TaoSync-Update: 1' -d '{}' -w ' HTTP=%{http_code}'; echo
echo "### storage delete"
$C -X DELETE "$B/svr/storage" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d '{"id":1}'; echo
echo "### alist delete peer"
$C -X DELETE "$B/svr/alist" -H 'Content-Type: application/json' -H 'Accept-Language: en' -d '{"id":2}'; echo
echo "### peer log"
cat "$W/peers.txt"
kill $SRV $PEER 2>/dev/null
echo "### server log tail"
tail -5 "$W/server.log"
