set -u
B=http://127.0.0.1:18098
W=$(mktemp -d)
go build -o "$W/taosync.exe" ./cmd/opensync || exit 1
mkdir -p "$W/data"; cp -r locales "$W/" 2>/dev/null
cp testdata/legacy-250608.db "$W/data/taoSync.db"
cd "$W" || exit 1
echo "### legacy rows before"
echo "select 'openlist', count(*) from openlist_list; select 'mount', count(*) from storage_mount; select 'notify', count(*) from notify;" | true
TAO_PORT=18098 TAO_PASSWORD=Test-Passw0rd ./taosync.exe --data "$W/data" > "$W/s.log" 2>&1 & SRV=$!
for i in $(seq 1 60); do curl -s -o /dev/null "$B/" && break; sleep 1; done
C="curl -s -b $W/c -c $W/c"
$C -X POST "$B/svr/noAuth/login" -H 'Content-Type: application/json' -d '{"userName":"admin","passwd":"Test-Passw0rd"}' >/dev/null
echo "### engines after upgrade"
$C "$B/svr/openlist"; echo
echo "### notify rows after upgrade"
$C "$B/svr/notify"; echo
echo "### add notify + mount on the upgraded database"
$C -X POST "$B/svr/notify" -H 'Content-Type: application/json' -d '{"notify":{"enable":1,"method":2,"params":"{\"url\":\"http://127.0.0.1:1/x\"}"}}'; echo
$C "$B/svr/storage?engineId=1"; echo
kill $SRV 2>/dev/null
echo "### server log"; tail -3 "$W/s.log"