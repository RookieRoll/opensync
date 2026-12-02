set -u
B=http://127.0.0.1:18097
W=$(mktemp -d)
go build -o "$W/taosync.exe" ./cmd/opensync || exit 1
mkdir -p "$W/data"; cp -r locales "$W/" 2>/dev/null
cd "$W" || exit 1
TAO_PORT=18097 TAO_PASSWORD=Test-Passw0rd ./taosync.exe --data "$W/data" > "$W/s.log" 2>&1 & SRV=$!
for i in $(seq 1 60); do curl -s -o /dev/null "$B/" && break; sleep 1; done
C="curl -s -b $W/c -c $W/c"
echo "## POST /svr/noAuth/login {userName,passwd}"
$C -X POST "$B/svr/noAuth/login" -H 'Content-Type: application/json' -d '{"userName":"admin","passwd":"Test-Passw0rd"}'; echo
echo "## GET /svr/user"
$C "$B/svr/user"; echo
echo "## GET /svr/settings"
$C "$B/svr/settings"; echo
echo "## GET /svr/job?pageNum=1&pageSize=20 (frontend job list)"
$C "$B/svr/job?pageNum=1&pageSize=20"; echo
echo "## GET /svr/job/groups"
$C "$B/svr/job/groups"; echo
echo "## GET /svr/storage?engineId=1"
$C "$B/svr/storage?engineId=1"; echo
echo "## GET /svr/storage?types=1"
$C "$B/svr/storage?types=1"; echo
echo "## GET /svr/alist"
$C "$B/svr/alist"; echo
echo "## GET /svr/notify"
$C "$B/svr/notify"; echo
echo "## GET /svr/settings/update"
$C "$B/svr/settings/update"; echo
echo "## GET /svr/settings/update/online"
$C "$B/svr/settings/update/online"; echo
echo "## POST /svr/settings/update/online WITHOUT header"
$C -X POST "$B/svr/settings/update/online" -H 'Content-Type: application/json' -d '{}' -w ' HTTP=%{http_code}'; echo
echo "## POST /svr/settings/update/online WITH header (unsupported build)"
$C -X POST "$B/svr/settings/update/online" -H 'Content-Type: application/json' -H 'X-TaoSync-Update: 1' -d '{}' -w ' HTTP=%{http_code}'; echo
kill $SRV 2>/dev/null
echo "## server log tail"; tail -2 "$W/s.log"