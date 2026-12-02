# NOTES-W7 · 集成分支 ts-candidate

- 分支：`jusda-cd-d-qinhao/ts-candidate`，HEAD `bee704084d3fd1907808e6fa1e372d224e0e20ff`
- 基线：`4c5c658b`（冻结基线，与合并前 ts-candidate 完全一致）
- 工作区：`D:/software/Orca/taosync/ts-candidate`（未触碰 D:/Study/taosync、gar、gar-semcheck）
- 全部为 `git merge --no-ff`，每个切片一个合并提交，未 rebase、未改写任何分支、未推送、未打标签。

## 1. 合入的分支快照

| 顺序 | 分支 | 快照 SHA | 说明 |
|---|---|---|---|
| 1 | ts-go-core | `42789b2ddf78` | W1 骨干：config/SQLite/auth/HTTP/webfs/build-go.sh |
| 2 | ts-storage | `1d061d73ed67` | W4 storage/openlist/engine/cryptfmt |
| 3 | ts-go-api | `40c7bfd3479c` | W3 api 服务；补合并发统计用例 |
| 4 | ts-react-web | `33d3d5aa3e93` | W2 React web（Vue 源已删除） |
| 5 | ts-retire-build | `61c469e0b3ff` | W5 构建/发布 Go 化；补合 cmd/opensync-testrun |
| 6 | ts-release-tools | `c42d47e8dd07` | W6 快照；HEAD 与 ts-go-api 的 `c42d47e` 同一提交，无独立内容 |

合并提交：`3a39cd1`(W1) `d12f2db`(W4) `583c3a6`(W3) `6300d47`(W2) `e94de2f`(W5) + 增量 `2b2b2b9`(W3) `bee7040`(W5)。

W6 未单独产生合并提交：它的 HEAD 就是 W3 已合入的 `c42d47e`，`git merge` 报 "Already up to date"。
`cmd/opensync-release` 至今不存在（见 §5.1）。

## 2. 冲突清单与处置

| 冲突 | 处置 | 理由 |
|---|---|---|
| `go.mod`（W1/W4/W3 各一次 add/add） | 取并集：W1 的 `modernc.org/sqlite v1.63.0` + W4 的 6 个直连依赖 + W3 的 `go-qrcode`/`yaml.v3`；`go` 指令统一 `go 1.27` | 各切片都从同一基线独立建 `go.mod`，语义上互补无重叠。sqlite 取 W1 的 `v1.63.0`（W3 写 `v1.53.0`，W1 的更高且 W1 是驱动属主）；`go 1.27` 按任务书统一（W4 写 `1.26.0`、W3 写 `1.27.0`） |
| `go.sum` | 冲突全部丢弃，改由 `GOFLAGS=-mod=mod go mod tidy` 按并集后的 `go.mod` 重算 | `go.sum` 是派生文件，手工取并集可能留下版本不一致的哈希；tidy 是唯一可靠来源 |

无其它文本冲突。无需要人工裁决的语义冲突。

## 3. 为「能编译」补的两处集成修复

### 3.1 `internal/webfs/dist/index.html` 未入库（W1 缺陷）

W1 的 `webfs.go` 用 `//go:embed dist`，且 README 声明「提交了占位 `dist/index.html`，因此没有前端构建也能 `go build`」。
但根 `.gitignore` 的 `dist/` 规则（基线遗留）把该占位页一并忽略，占位文件只存在于 W1 的工作区，从未入库。
后果：任何干净检出（CLAUDE 侧 CI、Docker build、其他 worktree）`go build ./...` 直接失败
`pattern dist: no matching files found`。

修复（提交 `3535fe5`）：`.gitignore` 加 `!internal/webfs/dist/`，并提交占位 `index.html`。
影响范围仅此一处；`dist/` 对根目录其它用途（`build/`、`wheels/` 等）的忽略不变。

### 3.2 `build-go.sh` 产物名与 CI 契约不一致（W1 vs W5 语义冲突）

W5 的 `build.yml` 在 `build-linux`/`build-desktop` 每个矩阵单元里断言并打包固定名：

```sh
scripts/build-go.sh --target "$GO_TARGET" --out "build/$TARGET_PAIR" --version "$VERSION" --web-dist web/dist
test -f "build/$TARGET_PAIR/taosync"          # windows 分支是 taosync.exe
tar -C "build/$TARGET_PAIR" -czf "..." taosync
```

W1 的脚本只产出 `taosync-<version>-<os>-<arch>[-vN][.exe]`。两者都是各自切片里的「已落地」实现，
合到一棵树后每个矩阵单元都会在打包前 `test -f` 失败 —— 这是本次唯一一处真正的语义冲突。

处置（提交 `7340a5f`）：**保留 W5 的 CI 契约**（CI 是消费方，且 11 个目标的打包/命名都在 workflow 里），
在 `build-go.sh` 的单目标路径上额外 `cp` 一份固定名 `taosync`/`taosync.exe`。
`--all` 不产出固定名（多目标共用一个 `--out`，会互相覆盖），保持原有带版本号的名字。
选一侧的依据：workflow 侧改名要动 2 个 job × 2 个平台分支共 5 处断言 + 打包参数，
脚本侧只加 5 行且不动既有产物名，所以改脚本。

## 4. 必跑证据（全部真跑）

### 4.1 `go build / go vet / go test`

```
$ go build ./...        -> 无输出，退出 0
$ go vet ./...          -> 无输出，退出 0
$ go test ./... -count=1
ok   taosync/internal/apisession   0.146s
ok   taosync/internal/apisrv       9.198s
ok   taosync/internal/auth         2.270s
ok   taosync/internal/config       0.803s
ok   taosync/internal/cryptfmt     3.731s
ok   taosync/internal/engine       9.190s
ok   taosync/internal/httpapi     19.020s
ok   taosync/internal/openlist     0.588s
ok   taosync/internal/repository  11.876s
ok   taosync/internal/settings     2.623s
ok   taosync/internal/statscounter 4.104s
ok   taosync/internal/storage     22.136s
ok   taosync/internal/trustmanifest 0.760s
?    taosync/cmd/opensync        [no test files]
?    taosync/cmd/opensync-api    [no test files]
?    taosync/cmd/opensync-testrun [no test files]
?    taosync/internal/webfs     [no test files]
```

**13 个包 ok、0 失败、135 个顶层测试用例、wall 约 33s**（无缓存 `-count=1`）。
未删除、未跳过任何测试。

### 4.2 `scripts/build-go.sh --list-targets` / `--all`

```
$ scripts/build-go.sh --list-targets
windows/amd64  windows/arm64  darwin/amd64  darwin/arm64
linux/amd64    linux/arm64    linux/386     linux/s390x
linux/ppc64le  linux/arm/v6   linux/arm/v7          -> 11 行

$ scripts/build-go.sh --all --out <tmp> --version test     -> 退出 0
taosync-test-darwin-amd64      12331088
taosync-test-darwin-arm64      11671026
taosync-test-linux-386         11833504
taosync-test-linux-amd64       12267680
taosync-test-linux-arm-v6      12255392
taosync-test-linux-arm-v7      12124320
taosync-test-linux-arm64       11600032
taosync-test-linux-ppc64le     12124320
taosync-test-linux-s390x       12910752
taosync-test-windows-amd64.exe 12364800
taosync-test-windows-arm64.exe 11458048
```

11/11 产出。arm/v6、arm/v7、ppc64le 字节数相同但内容不同（md5 各异，ELF32/ARM vs ELF64/ppc64），
确认不是同一产物重复拷贝。

单目标 CI 契约复核：`--target linux/arm/v7 --out d` 产出 `d/taosync` 与 `d/taosync-9.9.9-linux-arm-v7`；
`--target windows/amd64` 产出 `d/taosync.exe` 与 `d/taosync-9.9.9-windows-amd64.exe`。

### 4.3 `web`：`npm ci` + `npm run build` + 嵌入

```
$ cd web && npm ci        -> added 149 packages, audited 150, 退出 0
$ cd web && npm run build -> tsc --noEmit && vite build
   vite v7.3.8, 140 modules transformed, ✓ built in 4.44s
   dist/index.html                       0.43 kB
   dist/assets/DigitalNumbers-*.ttf     20.98 kB
   dist/assets/index-*.css              19.54 kB
   dist/assets/login-bg-*.jpg         388.99 kB
   dist/assets/index-*.js              537.36 kB (gzip 169.46 kB)
   dist 共 17 个文件（含 public 下的 logo/alist.svg/notify）
$ cd web && npm test      -> 10 test files / 41 tests 全通过，2.08s
```

嵌入验证：`cp -r web/dist/* internal/webfs/dist/ && go build ./cmd/opensync` 得到 19,429,888 字节的二进制
（占位版 12,367,680 字节），随后 `/` 返回的是真实 React 页面而不是占位提示，见 4.4。
嵌入完成后工作区已恢复占位页，`git status` 干净。

### 4.4 两个二进制的冒烟（本机原生，非容器）

`cmd/opensync`，临时 data 目录 + `locales/`：

```
启动日志：  已使用手动设定的密码。/ 初始化数据库完成 / 启动成功：http://127.0.0.1:8023/

GET /                                  -> 200  Cache-Control: no-store  text/html  425 B
GET /index.html                        -> 200  Cache-Control: no-store  text/html  425 B
GET /assets/nope-deadbeef.js           -> 404  text/plain "404 page not found"（未回落 index.html）
GET /assets/index-B-QwMTQa.js          -> 200  text/javascript  537357 B（真实产物）
```

`cmd/opensync-api`，`--config` 指向临时目录，trust.api_key 已配置：

```
启动日志：TaoSync API service listening address=127.0.0.1:8030 ... pause_new_sessions=false
GET  /health                -> 200 {"status":"ok","service":"taosync-auth"}，含 no-store/CSP/X-Frame-Options: DENY
GET  /v1/trust/manifest     -> 405 Allow: POST（与冻结 Tornado 一致，该路由只有 POST）
POST /v1/trust/manifest 无 key          -> 401，且不创建 trust.db
POST /v1/trust/manifest 正确 key        -> 204
GET  /latest.json   -> version=v0.5.2，entries=[v0.5.2/linux-amd64]，downloads.sources 正常
GET  /auth.json     -> 1 个 entry
POST 同一份重放     -> 204（幂等）
GET  /auth-dev.json -> 早期推入的 v0.0.0-w7/-w7b 落在 dev 通道（带后缀即 DEV，符合设计）
```

### 4.5 旧库读入与升级

用 W1 的 `testdata/legacy-250608.db`（冻结 CPython 生成的旧库）作为 `data/taoSync.db` 启动主服务：

```
启动：初始化数据库完成 / 启动成功：http://127.0.0.1:8024/
POST /svr/noAuth/login {"userName":"admin","passwd":"Test-Passw0rd"} -> 200 {"code":200,"data":{"id":1,"userName":"admin"}}
GET  /svr/job/groups -> {"code":200,"data":{"groups":[{"id":1,"jobCount":1,"name":"Group A",...}],"totalCount":1}}
GET  /svr/notify     -> [{"id":1,"method":1,"enable":1,"params":"{\"key\":\"value\"}",...}]
GET  /svr/user       -> {"code":200,"data":{"id":1,"userName":"admin","createTime":1796014094}}
```

升级前后对比（同一文件，就地升级）：

| 项 | 升级前 | 升级后 |
|---|---|---|
| `job` 列数 | 26 | **29**（补 minFileSize / maxFileSize / sourceMode） |
| `job` 行数 | 1 | 1（`demo job` / `/src/` / `/dst/` 全部保留） |
| `job_task_item` | 1 | 1 |
| `job_group` | `(1,'Group A',0,...)` | 同 |
| `storage_mount` | 1 行 | 1 行（含 cacheDays / copyConcurrency 列） |
| `alist_list` | `taosync://internal engineType=taosync protected=1` | 同 |

即：读得进旧库、按原结构补列升级、业务行与序列化字段不丢，冻结密码摘要仍可登录。

## 5. 仍然没接上的接口（下一波切片的起点，本次不修）

### 5.1 发布工具 `cmd/opensync-release` 完全不存在

W5 把所有调用点换成了 `go run ./cmd/opensync-release ...` 并删掉了 `python3` 回退分支，
但该命令至今没有任何文件。受影响的 4 个调用点全部会在真实发布时立即失败：

| 调用点 | 位置 |
|---|---|
| `go run ./cmd/opensync-release dist "$VERSION" > dist/taoSync-checksums.txt` | `build.yml` create-release |
| `go run ./cmd/opensync-release r2 dist "$VERSION" --receipt ...` | `build.yml` publish-r2 |
| `go run ./cmd/opensync-release collect dist "$VERSION" "$RUNNER_TEMP/delta.json"` | `publish-auth.yml` |
| `go run ./cmd/opensync-release split ...` | `scripts/publish-trust.sh` |

这是**有意为之的中间态**（W5 的说明里写明「工具落地前这几步会失败，不是回归」），但阻断真实发布。

另：`release-checksums.py` 在产物里找的是 `taoSync`/`taoSync.exe`（大写 T），
而 `build-go.sh` 现在产出的固定名是 `taosync`（小写）。W6 落地 `dist` 子命令时须按
`build.yml` 里实际的 tar/zip 成员名对齐，否则校验清单为空。

### 5.2 HTTP 侧未实现的动作（`internal/httpapi/handler_notimpl.go`）

| 路由 | 现状 |
|---|---|
| `/svr/job`（全部方法） | `code=500` "尚未实现"：作业增删改、手动执行/暂停/继续/中止、任务列表与详情、文件重试 |
| `/svr/alist` | `code=500`：引擎管理、目录浏览、云盘操作 |
| `/svr/storage` | `code=500`：存储挂载管理 |
| `/svr/notify` 的新增/编辑/测试发送 | `code=500`（列表、启停、删除已实现） |
| `/svr/settings/update/*`（除 GET） | `code=500`；GET 返回 `supported=false` |
| `/svr/job/groups`、`/svr/job/links` 的写入 | `code=500`（读已实现） |

**结构性缺口**：W4 的 `internal/storage`、`internal/engine`、`internal/openlist` 三个包已经编译、
测试全绿（storage 22s、engine 9s、openlist 0.6s），但 **`internal/httpapi` 没有任何文件 import 它们**。
即：能力已在库里，HTTP 层还没接线，`/svr/alist` 与 `/svr/storage` 仍是 not-implemented 占位。
下一波切片的真正起点就在这里，不是「重写驱动」而是「接线 + 作业调度/同步执行体」。

### 5.3 其它已知差异（来自各切片 NOTES，未改动）

- `GET /svr/settings/update` 的 `target` 由字符串改为 `{os,arch}` 对象（W1 有意偏离，待更新器落地时对齐）
- 非授权类端点错误体是纯文本，冻结实现是 Tornado 默认 HTML 错误页（W3 有意偏离）

## 6. 为「能编译」临时放宽的东西

无。没有删除、跳过或注释任何测试，没有引入 `//nolint`、`-short` 跳过或条件编译开关。

唯一放宽的是**构建脚本的产物名**（§3.2），性质是补齐 CI 已声明的契约，非降级；两种名字都保留。

## 7. 未验证项（明确标记）

1. **Docker 镜像真实构建未跑**：本机 `docker` 指向远程引擎（`ssh://root@10.25.7.153`），
   拉不到 Docker Hub 镜像且容器端口不回连本机，按协调方指示不做容器冒烟。
   `Dockerfile`、`apiServer/Dockerfile`、`buildApiServer.yml` 的 context 改动均为静态审查。
2. **`-race` 未在本机跑**：Windows 沙箱无法启动 TSAN（W3 已记录该限制）。CI 的
   `scripts/run-backend-tests.sh --race` 在带 C 编译器的 Linux runner 上执行。
3. **真实发布链路未跑**：不推送、不打标签、不连 R2/Docker Hub，`cmd/opensync-release` 缺失使该链路本就不可能跑通。
4. **Python 冻结测试未跑通**：`python scripts/run-backend-tests.py test` 因缺 `apscheduler` 等依赖报
   `ModuleNotFoundError`（13 errors），属本机环境缺依赖，非候选树回归。这些实现按业主口径保留，
   候选链路已不引用（`grep python .github/workflows/` 为空）。
5. **Playwright e2e 未重跑**：W2 的 `web/e2e/` 与截图清单已合入，但本次未重新执行浏览器用例。
