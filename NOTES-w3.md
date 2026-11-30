# W3 — 独立 Go API 服务 cmd/taosync-api

本切片把冻结的 `apiServer/`（Python + Tornado）完整换成 `cmd/taosync-api`，并把信任清单解析抽成
`internal/trustmanifest`，供后续发布工具切片直接 import（不含 HTTP、不含 SQLite 依赖）。

- 分支：`jusda-cd-d-qinhao/ts-go-api`（基线提交 `4c5c658b61c03e0a76a3857a7c15c9467edb5333`）
- 工作区：`D:/software/Orca/taosync/ts-go-api`
- 只改动：`cmd/taosync-api/**`、`internal/trustmanifest|statscounter|apisession|apisrv/**`、
  `testdata/apiserver/**`、`go.mod`、`go.sum`、本文件。

## 1. 端点对照表

| 冻结实现 | 路由 / 方法 | Go 实现 | 覆盖测试 |
|---|---|---|---|
| `trust.TrustIndex` | `GET /`、`GET /index.html` | `apisrv.(*Server).trustIndex` | `TestTrustPushAuthorisationAndManifests` |
| `tornado.web.StaticFileHandler` | `GET /logo.ico` | `apisrv.(*Server).logo`（`go:embed static/logo.ico`） | 同上 |
| `trust.PublicManifest(kind=stable)` | `GET /auth.json` | `apisrv.(*Server).manifest("stable")` | `TestTrustPushAuthorisationAndManifests`、`TestLegacyRegistryAndStatisticsFixtures` |
| `trust.PublicManifest(kind=dev)` | `GET /auth-dev.json` | `manifest("dev")` | 同上 |
| `trust.PublicManifest(kind=latest)` | `GET /latest.json` | `manifest("latest")` | 同上 |
| `trust.TrustPush` | `POST /v1/trust/manifest` | `trustPush` | `TestTrustPushAuthorisationAndManifests`、`TestLegacyRegistryAndStatisticsFixtures` |
| `sync_stats.StatsHandler.get` | `GET /v1/stats` | `statsGet` | `TestStatsEndpointValidation`、`TestLegacyRegistryAndStatisticsFixtures` |
| `sync_stats.StatsHandler.post` | `POST /v1/stats` | `statsPost` | `TestStatsEndpointValidation` |
| `app.HealthHandler` | `GET /health` | `health` | `TestHealthAndSessionFlow` |
| `app.SessionCreateHandler` | `POST /v1/aliyun/sessions` | `sessionCreate` | `TestHealthAndSessionFlow`、`TestPauseSwitchKeepsExistingSessionsDraining`、`TestPerIPLimitAndExpiry` |
| `app.SessionStatusHandler` | `GET /v1/aliyun/sessions/{id}` | `sessionStatus` | `TestHealthAndSessionFlow`、`TestPerIPLimitAndExpiry` |
| `app.SessionClaimHandler` | `POST /v1/aliyun/sessions/{id}/claim` | `sessionClaim` | `TestHealthAndSessionFlow`、`TestCallbackFlowPagesAndFailures`、`TestPauseSwitchKeepsExistingSessionsDraining` |
| `app.CallbackHandler` | `GET /v1/aliyun/callback` | `callback` | `TestCallbackFlowPagesAndFailures` |
| `app.RefreshHandler` | `POST /v1/aliyun/token/refresh` | `refresh` | `TestRefreshEndpoint` |

方法与响应形状逐项对齐冻结 `app.py`：`201` 建会话（`session_id/poll_token/status/authorization_url/qr_code/expires_in/poll_interval/mode`）、
`202 {"status":"pending"}` 未完成领取、`200` 领取含 `client_id` 与 token 五项、`429` 单 IP 上限、`403` 轮询令牌/poll token 不符、
`404` 会话不存在或已领取、`400` 回调用错、`502` 刷新上游失败、`204` 信任推送 / 统计上报、`401/415/400/413` 推送与统计的鉴权与体积限制。
未注册方法（例如 `GET /v1/trust/manifest`）由 Go 路由返回 `405`，与 Tornado 一致。

## 2. 监听与配置

- 自行监听：`cmd/taosync-api --config data/config.yaml`（默认 `data/config.yaml`），默认端口 `8030`。
- 沿用 `server/trust/aliyun` 三段配置与全部校验（`public_base_url` 仅允许 HTTPS 或 loopback HTTP，`signing_secret` ≥ 32 字符，
  `trust.api_key` 32–256 个可打印 ASCII 且不含空格，空值等于禁用推送）。
- `data/trust.db` 与 `data/sync-stats.db` 由配置文件所在目录派生（`Path(config).resolve().with_name(...)` 的等价行为），
  两个服务各自持有自己的数据目录；容器里即 `/app/data`。
- 代理头只在 `server.trust_proxy_headers: true` 时生效（`X-Real-Ip`，否则 `X-Forwarded-For` 最后一段），与 Tornado `xheaders` 相同。
- 新增开关 `server.pause_new_sessions`（冻结配置里没有）：打开后 `POST /v1/aliyun/sessions` 返回 `503`，
  已发出的会话仍可查询、回调、领取，用于切换时排空。代码注释在 `ServerConfig.PauseNewSessions` 与 `sessionCreate`，
  测试 `TestPauseSwitchKeepsExistingSessionsDraining`。

## 3. 持久化兼容

- `internal/apisrv/registry.go` 直接读写旧 `trust.db` 结构（`builds`、`metadata`），事务内先 `CREATE TABLE IF NOT EXISTS`，
  缺 `published_at` 列时 `ALTER TABLE` 补齐；`ON CONFLICT ... WHERE builds.published_at IS NULL` 保留首次发布日期；
  重复推送幂等；`download_sources` / `version_sources` 元数据被合并使用。
- 三个 manifest 都在提交事务前渲染并做体积检查，任何一份超限则整次推送回滚，绝不落一半列表（对齐冻结注释）。
- `internal/statscounter` 的 `totals` 列保持 TEXT，读取/累加用 `math/big`，超过 64 位的十进制累计值不溢出、不丢精度；
  落盘失败重试 3 次（100ms 间隔），失败时基线不前移，下一轮继续尝试。
- 旧库样本由冻结 Python 生成（`testdata/apiserver/generate_legacy.py`，用 `apiServer/trust_manifest.py` 产出 manifest 字节，
  用 `apiServer/trust.py` 的建表/插入语句建库；沙箱没有 tornado，故未 import `trust.py` 本身，脚本头有说明）：
  `testdata/apiserver/legacy-trust.db`（无 `published_at` 列的旧库 + 自定义下载源 + 版本源）与
  `testdata/apiserver/legacy-sync-stats.db`（`files=123456789012345678901234567890`、`bytes=98765432109876543210987654321098765`）。
  测试会复制到临时目录再读写，不改动受控样本；生成脚本、表结构与字段、有意设置的边界值、重生成命令与两次生成的 sha256
  见 `testdata/apiserver/README.md`。

## 4. 授权会话

`internal/apisession` 会话驻内存：默认 TTL 300 秒、每 IP 最多 10 个（由配置夹在 60–1800 秒、≥1）；
每会话一把锁 + 一把上游轮询锁，领取在锁内取走 token 并置 `claimed`，并发下“一人一次领取”
（`TestConcurrentClaimsYieldExactlyOneToken` 用 32 个 goroutine 验证只有 1 个成功）；
过期读取返回 404、令牌不符 403、重复领取 404、错误态领取 400 并回传错误文案，与冻结行为一致。

## 5. 自测（真跑）

```
$ go build ./...            # BUILD_OK
$ go vet ./...              # VET_OK
$ go test ./internal/trustmanifest/... ./internal/statscounter/... ./internal/apisession/... ./internal/apisrv/... -count=1 -race
# runtime/cgo: cgo: C compiler "gcc" not found: exec: "gcc": executable file not found in %PATH%
# 本机 Windows 没有 C 编译器，-race 需要 cgo，无法运行（见“偏离 9”）。
$ go test ./internal/trustmanifest/... ./internal/statscounter/... ./internal/apisession/... ./internal/apisrv/... -count=1
ok  	taosync/internal/trustmanifest	0.070s
ok  	taosync/internal/statscounter	0.472s
ok  	taosync/internal/apisession	0.063s
ok  	taosync/internal/apisrv	0.794s
```

`CGO_ENABLED=0` 交叉编译（发布矩阵要求，无 cgo）：

```
linux/amd64  OK  18578389 bytes
linux/arm64  OK  17609726 bytes
linux/armv7  OK  17858195 bytes
windows/amd64 OK 18641920 bytes
darwin/arm64 OK 17776898 bytes
```

真实启动 + curl（临时数据目录，放入上面两个旧库，`--config` 指向该目录）：

```yaml
server:
  host: 127.0.0.1
  port: 8099
  public_base_url: http://127.0.0.1:8099
  signing_secret: smoke-test-signing-secret-32-chars
  session_ttl: 300
  max_sessions_per_ip: 10
  trust_proxy_headers: false
trust:
  api_key: ''
aliyun:
  client_id: smoke-app-id
  client_secret: smoke-app-secret
```

```
$ curl -s -i http://127.0.0.1:8099/health
HTTP/1.1 200 OK
{"status":"ok","service":"taosync-auth"}

$ curl -s -i http://127.0.0.1:8099/v1/trust/manifest
HTTP/1.1 405 Method Not Allowed          # 该路由只有 POST，与 Tornado 相同

$ curl -s -i http://127.0.0.1:8099/v1/stats
HTTP/1.1 200 OK
{"files":"123456789012345678901234567890","bytes":"98765432109876543210987654321098765"}

$ curl -s -X POST -H 'Content-Type: application/json' -d '{"files":2,"bytes":30}' -o /dev/null \
       -w "%{http_code}" http://127.0.0.1:8099/v1/stats        # 204
$ curl -s http://127.0.0.1:8099/v1/stats
{"files":"123456789012345678901234567892","bytes":"98765432109876543210987654321098795"}

$ curl -s http://127.0.0.1:8099/latest.json | head -20
{
  "schema": 1,
  "version": "v0.5.2",
  "entries": [ { "version": "v0.5.2", "arch": "linux-amd64", "sha256": "bbbb...64" },
               { "version": "v0.5.2", "arch": "windows-amd64", "sha256": "cccc...64" } ],
  "publishedAt": {},
  "downloads": { "sources": { "stable": [ github, r2, mirror ], "dev": [ r2 ] }, ... }
}

$ curl -s -o /dev/null -w "%{http_code}" http://127.0.0.1:8099/        # 200 (index.html)
$ curl -s -o /dev/null -w "%{http_code}" http://127.0.0.1:8099/logo.ico  # 200
```

第二组：把 `trust.api_key` 配上，向旧库推送一个新版本。

```
POST /v1/trust/manifest  无 key        -> 401（且不创建 trust.db）
POST /v1/trust/manifest  正确 key      -> 204
POST /v1/trust/manifest  重放同一份    -> 204（幂等）
GET  /latest.json                      -> version v0.6.0，publishedAt 写入成功（旧库已补列）
GET  /auth.json                        -> 4 个 entry（3 stable 旧 + 1 新）
```

## 6. 依赖（go.mod）

```
module taosync
go 1.27.0
require github.com/skip2/go-qrcode v0.0.0-20200617195104-da1b6568686e   // QR data URL
require gopkg.in/yaml.v3 v3.0.1                                          // 读取 data/config.yaml
require modernc.org/sqlite v1.53.0                                      // 纯 Go SQLite（旧库兼容，无 cgo）
// 间接：modernc.org/libc v1.80.1、modernc.org/mathutil v1.7.1、modernc.org/memory v1.12.1、
//       golang.org/x/sys v0.49.0、github.com/google/uuid v1.6.0 等（见 go.sum）
```

`go 1.27.0` 与本机工具链一致（`go version` = go1.27.4），依赖版本全部钉死、不做浮动；
`go mod edit -go=1.27.0` 之后 `go.sum` 字节不变，`-mod=readonly` 的 build / vet 通过。

## 7. 未完成 / 偏离（均为有意保留，状态码与主流程一致）

1. **没有未实现的端点**：上表 15 条路由模式（含 `GET/POST /v1/stats`）全部实现，不存在静默返回 200 假数据的占位。
2. 非授权类端点（`/v1/trust/manifest`、`/v1/stats`）的错误体是纯文本，冻结实现返回的是 Tornado 默认 HTML 错误页
   （`Content-Type: text/html; charset=UTF-8`，正文形如 `<html><title>400: Bad Request</title><body>400: Bad Request</body></html>`；
   注意 `app.py` 里的 `BaseHandler.write_error` 只覆盖授权类 handler，trust/stats 走的是 Tornado 默认实现）。
   状态码、`Cache-Control`、`Access-Control-Allow-Origin` 等头部与冻结一致，冻结的两个测试文件也只断言状态码；
   选纯文本是为了不复制一份会与上游漂移的 HTML 模板，且没有任何客户端解析该正文。授权类端点仍返回 `{"code":..,"message":..}` JSON。
3. 授权类端点的异常路径（例如建会话时 QR 渲染失败）返回 JSON 500，Tornado 返回 HTML 500 + traceback；状态码一致。
4. 建会话时的上游 QR 请求在请求 goroutine 内同步完成（Tornado 用 `run_in_executor` 线程池）；Go 每个请求自带 goroutine，
   “慢上游不阻塞其他请求”的语义不变，但没有显式线程池上限。
5. `refresh_token` 的 8192 上限按字节计（Python 按字符计）；仅影响 8192 字节附近的多字节 token。
6. `/logo.ico` 固定 `image/x-icon`；Tornado 按扩展名猜测（部分平台会给 `image/vnd.microsoft.icon`）。
7. QR 图用 `skip2/go-qrcode` 替代 `qrcode` + Pillow。对比结论（实测，授权 URL
   `https://www.aliyundrive.com/o/oauth/authorize?sid=sid-value`）：冻结实现 `qrcode.make()` 输出 410×410 的 1-bit PNG
   （33 模块 × box_size 10 + border 4×2，837 B，纠错级 `ERROR_CORRECT_M`）；Go 端 `qrcode.Encode(url, qrcode.Medium, 480)`
   输出 480×480 PNG（763 B，纠错级同样为 M）。同一个 zxing-cpp 解码器把两张图都还原成完全相同的授权 URL，
   即码制、纠错级、载荷一致，仅像素尺寸/模块缩放不同（客户端按自适应尺寸渲染）。
   `internal/apisrv/qrcode_test.go` 断言 data URL 前缀、PNG 可解码且为 480×480。
8. `-race` 未能在本机执行：需要 cgo 与 gcc，本机没有 C 工具链。产品本身 `CGO_ENABLED=0` 可编译（含 linux/armv7，已实测）；
   并发断言用 `TestConcurrentClaimsYieldExactlyOneToken` 与 `-count=1` 常规运行保证，CI 有 gcc 时请补跑 `-race`。
9. `go.mod` 的 go directive 已对齐本机工具链（`go 1.27.0`）；依赖本身的下限仍是 1.26
   （`modernc.org/libc v1.80.1` 要求 go ≥ 1.26），版本一律不浮动。若发布/CI 工具链低于 1.26，
   集成阶段需要把 `modernc.org/sqlite` 及其 libc 降到匹配版本。
10. 本次未改 `Dockerfile` / `dockerfiles/**` / `.github/**`（不在本切片范围）：容器改成运行 `cmd/taosync-api`、
    暴露 `8030`、数据目录 `/app/data` 由发布切片处理。

## 8. 库复用说明（`internal/trustmanifest`）

发布工具需要的函数一一对应冻结 `trust_manifest.py`，且不含 HTTP/SQLite 依赖：

`IsLabel`、`IsStableVersion`、`ParseVersion`、`CompareVersions`、`IsNewerVersion`、`StableVersionKey`、`NaturalVersionKey`、
`RenderDownloadURL`、`NormalizeDownloadSource(s)`、`NormalizeVersionSources`、`LoadDownloadSources`、`ArtifactFilename`、
`GroupChannelBuilds`、`BuildDownloadsCatalog`、`NormalizeDownloadsCatalog`、`SplitBuilds`、`ParseBuilds`、`ParseManifest`、
`ParseDownloadSources`、`ParseVersionSources`、`ParseLatest(Details)`、`EncodeManifest`，以及常量
`MaxManifestBytes`、`StableDownloadRetention`、`DevDownloadRetention`、`MaxDownloadSources`、`MaxVersionSources`、
`LegacyStableFallbackSources`、`Channels`。
