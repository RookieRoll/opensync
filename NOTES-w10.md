# W10 · 移除构建授信（trust manifest）模块

分支 `jusda-cd-d-qinhao/ts-drop-trust`，基线 `bee7040`。目标：退役构建授信登记与查询及其
专属发布链路，同时不改变客户端的下载与更新校验语义。

## 1. 结论先行

冻结实现里的 `apiServer/trust_manifest.py` 其实是两件事，本轮把它们彻底分开：

- **保留（改名为 `internal/releasemeta`）**：版本排序、下载源目录、清单编解码、
  `latest.json` 下载目录构建、保留规则（3 个稳定版 / 2 个开发版）。语义逐字未改。
- **退役**：`POST/GET /v1/trust/manifest`、`trust.db` 在线读写、`scripts/publish-trust.sh` 的
  登记推送、`publish-auth.yml` 里的 Bearer 推送作业、授信列表页 `apiServer/index.html`
  的服务端版本。

三份静态元数据 `latest.json` / `auth.json` / `auth-dev.json` **继续发布**，地址不变。这不是
可选项：冻结的 `service/system/programUpdate.py` `verify_digest()` 在 `latest.json` 未命中时
会依次回退读 `auth.json`、`auth-dev.json`，删掉它们会把本该 `update_not_trusted` 的场景变成
`update_trust_unavailable`。见第 6 节的实测。

## 2. 改动路径

| 分组 | 路径 | 变化 |
|---|---|---|
| 库拆分 | `internal/trustmanifest/**` → `internal/releasemeta/**` | 整体改名，无兼容层；包文档改为“发布元数据” |
| 库拆分 | `internal/apisrv/{handlers_public,registry}.go` | 引用改 `releasemeta` |
| 端点退役 | `internal/apisrv/registry.go`、`internal/apisrv/static/index.html` | 删除 |
| 端点退役 | `internal/apisrv/assets.go`（新增） | 启动时只读加载三份元数据 |
| 端点退役 | `internal/apisrv/server.go` | 去掉 `POST /v1/trust/manifest`，`New` 增加 metadata 参数 |
| 端点退役 | `internal/apisrv/handlers_public.go` | 删 `trustPush`，`trustIndex` → 极简 `index`；`manifest` 改读文件 |
| 端点退役 | `internal/apisrv/config.go` | 删 `trust.api_key` / `TrustDatabase`，新增 `ReleaseMetadataPath` |
| 端点退役 | `cmd/opensync-api/main.go` | 启动时加载元数据，日志字段改为 `release_metadata` |
| 端点退役 | `internal/apisrv/{metadata_test,stats_test}.go`（新增，`trust_test.go` 删除） | 端点 404、元数据原样返回、旧库不被打开、统计校验 |
| 发布链 | `scripts/publish-trust.sh` → `scripts/publish-release-meta.sh` | 只组三份元数据的树；快进/冲突重试/树幂等语义保留 |
| 发布链 | `.github/workflows/publish-auth.yml` | 删 `mirror-auth`（Bearer 推送 + 状态校验）与 `apiServer/index.html` 触发路径 |
| 发布链 | `.github/workflows/auth-pages.yml` | 只部署三份元数据 |
| 文档文案 | `doc/api-server.md`（新增）、`doc/deployment.md` | 端点表、元数据来源、旧 `trust.db` 处置 |
| 文案 | `web/src/locales/*.yaml`、`locales/*.yaml` | “授信清单/trusted build registry/trust source” 改为“官方发布清单/官方来源” |

## 3. `grep -ri trust` 前后对比

对比口径：`git grep -ci trust`（命中文件数）与逐条 `git grep -i trust`。

**基线 `bee7040`：38 个文件、236 处；当前 HEAD：31 个文件。** 消失的 7 个文件：

| 文件（基线） | 处置 |
|---|---|
| `internal/trustmanifest/{manifest,sources,versions,trustmanifest_test}.go` | 改名为 `internal/releasemeta/`，包内不再有 trust 字样 |
| `internal/apisrv/{registry,trust_test}.go` | 删除（推送/查询实现与用例） |
| `internal/apisrv/static/index.html` | 删除（授信列表页） |
| `web/src/locales/en.yaml` | 改名为 `web/src/locales/zh-CN.yaml` + `en.yaml` 文案 |

剩余的 31 处逐条说明（全部“合理保留”，无漏网）：

| 文件 | 保留理由 |
|---|---|
| `internal/apisrv/{config,config_test,server}.go`（`trust_proxy_headers`） | 与授信毫无关系的既有配置项：是否信任代理头 |
| `internal/apisrv/assets.go`、`metadata_test.go`、`doc/api-server.md`、`doc/deployment.md`、`scripts/publish-release-meta.sh` | 迁移说明与“旧 `trust.db` 保留不删、不再读写”的处置记录，以及端点 404 断言 |
| `internal/httpapi/util.go`、`internal/storage/sftp.go` | 英文单词 `trust`（信任代理、TOFU），与模块无关 |
| `apiServer/**`（`app.py`/`trust.py`/`trust_manifest.py`/`test_trust.py`/`index.html`/`config.example.yaml`/`README.md`） | 冻结 Python 参照，本轮按要求保留不改 |
| `apiServer/test_app.py`、`testdata/apiserver/{README.md,generate_legacy.py}`、`tests/test_program_update.py` | 冻结样本与基线测试，仍按旧 `trust.db` 生成/校验样本 |
| `scripts/{publish-r2,release-checksums}.py`、`controller/updateController.py`、`service/system/programUpdate.py` | Python 侧仍 `import apiServer.trust_manifest`（冻结参照）；`TRUST_ORIGINS` 是客户端更新源常量，语义不变 |
| `locales/{en,zh_CN}.yaml` | 错误码 `update_trust_unavailable`/`update_not_trusted` 是对外契约，只改了文案 |
| `NOTES-w3.md`、`NOTES-w5.md` | 历史工作报告，不改写 |
| `README_EN.md`、`doc/changelog/v0.5.{1,2}.md` | 已发布的功能说明（“trusted build registry” 指客户端校验来源），属历史文档 |

## 4. 端点与能力实测

启动命令（本地，`.w10-tmp/run/config.yaml`，元数据目录 `release-metadata/`，统计库用旧样本
`testdata/apiserver/legacy-sync-stats.db`）：

```
POST /v1/trust/manifest -> 404
GET  /v1/trust/manifest -> 404
GET  /health -> 200
GET  /v1/stats -> {"files":"123456789012345678901234567890","bytes":"98765432109876543210987654321098765"} 200
GET  /latest.json -> 200
GET  /auth.json -> 200
GET  /auth-dev.json -> 200
GET  / -> 200
GET  /logo.ico -> 200
```

阿里云授权：二维码模式（`POST /v1/aliyun/sessions` → 201 → 轮询 `authorized` → 领取
`access_token/refresh_token/refresh_proof` → 二次领取 404 → `token/refresh` 200，上游确实收到
`grant_type=refresh_token`）；回调模式（二维码创建失败时 `mode=callback` → `/v1/aliyun/callback`
200 → 状态 `authorized` → 领取成功 → 二次领取 404）。

### 首次启动：空数据目录（不阻塞部署）

`data/release-metadata/` 不存在时进程照常起来，逐文件记 warning：

```
level=WARN msg="Release metadata not published yet; serving an empty manifest" file=auth.json directory=.../release-metadata
level=WARN msg="Release metadata not published yet; serving an empty manifest" file=auth-dev.json directory=.../release-metadata
level=WARN msg="Release metadata not published yet; serving an empty manifest" file=latest.json directory=.../release-metadata
level=INFO msg="TaoSync API service listening" address=127.0.0.1:8031 release_metadata=.../release-metadata ...
```

同一实例上 `/auth.json`、`/auth-dev.json`、`/latest.json`、`/health`、`/v1/stats` 全部 200，
三份清单都是冻结语义的空结构（`"entries": []` / `"versions": []`，仍带默认 `downloadSources`）。

文件存在但内容损坏时**启动失败**（实测）：

```
ERROR taosync-api stopped error="auth.json is not a valid release manifest: invalid manifest"   exit=1
```

对应用例：`TestEmptyMetadataDirectoryStartsWithEmptyManifests`、
`TestMalformedMetadataFailsLoudly`（`internal/apisrv/metadata_test.go`）。

## 5. 旧 `trust.db`

服务启动并跑完上述全部请求后，样本文件 sha256 前后一致：

```
0A57294EBDA9E8CD4EB5D716A5B82F1887115E4A9DE41BF5797D92A660B1F1BC  trust.db（运行前后相同，mtime 未变）
```

代码侧复核：`git grep -n 'trust.db\|trust_database'` 只剩本文件说明与 `testdata/` 样本生成脚本。
**样本未删除，仅停用**；生产环境同样的文件保留在原处供回退，可手工归档。

## 6. 下载/更新语义回归

用生成的三份元数据驱动冻结的 `service/system/programUpdate.py` `verify_digest()`（只替换
`TRUST_ORIGINS` 与 `platform_target`，判定逻辑未改）：

```
served sha for linux-amd64: 0bf8819361476dd9645ba6c9d7eabcdb04de0cb9ae391ff15f4ee52035ad0d4b
correct digest                             -> accept
digest only in auth.json                   -> accept
digest only in auth-dev.json               -> accept
wrong architecture                         -> update_arch_mismatch
wrong digest                               -> update_not_trusted
wrong expected version                     -> update_version_mismatch
all sources unreachable                    -> update_trust_unavailable
```

两处回退是真跑出来的：`digest only in auth.json` 用只出现在 `auth.json` 的 `darwin-arm64` 行，
`digest only in auth-dev.json` 用 dev 行的 `5ab88246…`（脚本先断言它不在 latest/auth 的 sha
集合里）。三条失败路径（错 arch / 错 sha / 缺行）分别落到 `update_arch_mismatch` /
`update_not_trusted` / `update_trust_unavailable`，与冻结语义一致，且连跑三次结果相同。

结论：客户端校验仍然只依赖三份静态元数据，没有任何一条校验只能从退役的推送端点取得。

## 7. 发布链实测

- `bash -n scripts/publish-release-meta.sh` 通过；`python -c "yaml.safe_load(...)"` 可解析两个
  workflow，`publish-auth.yml` 只剩 `publish-metadata` / `deploy-metadata` 两个作业，步骤里已无
  任何 `curl ... /v1/trust/manifest`。
- 临时裸仓库模拟：生成三份文件→首跑提交 `auth` 分支（`auth.json/auth-dev.json/latest.json` 三件，
  无 `index.html`/`logo.ico`）→ 再跑一次树相同、复用同一提交（幂等）→ 另一发布者并发提交后，
  脚本重新以该提交为父提交并成功推送（父链正确）。
- `git grep -n 'publish-trust'` 只剩 `NOTES-w5.md` 的历史记录，无脚本/工作流引用。

## 8. 主观取舍

1. **元数据从数据库改为文件**：为了不再需要 `trust.db`，服务改成启动时读
   `data/release-metadata/`，彻底去掉写路径与 SQLite 依赖面。该目录**可选**：缺失时不是启动
   失败，而是按冻结语义对外提供空清单（`entries: []` / `versions: []`）+ 启动日志 warning，
   这样全新部署或还没拷元数据的实例照常起来；只有文件存在但 JSON/字段非法才拒绝启动，避免
   把真实故障当空清单。
2. **`New()` 多了 metadata 参数**：没有塞进 `Config`，因为它是启动时加载的内容而不是配置。
   测试传入 nil 时 `/latest.json` 等返回 500，不会误 404。
3. **首页保留但清空语义**：`/` 与 `/index.html` 保留为极简说明页（列出三份元数据链接），
   避免 `auth-pages` 之外还有页面渲染旧清单；页面不再有任何列表逻辑。
4. **`logo.ico` 仍由二进制内嵌**：`auth` 分支不再发它，但 `GET /logo.ico` 保留，标题页图标不 404。
5. **文案去 trust 化**：只改语义相关的两条（`registry`、`update_trust_unavailable` 文案），
   错误码本身（`update_trust_unavailable` 等）不动——它是对外契约，已发布客户端按码判断。

## 9. 复现命令

都可以从已入库的内容重跑；第 2、3 步需要一个放好三份元数据的服务实例。

```sh
# 1. 库与端点（已入库的用例即覆盖 404、元数据原样返回、旧库不被打开）
go build ./... && go vet ./...
go test ./internal/releasemeta ./internal/apisrv
bash scripts/run-backend-tests.sh          # 全量 17 个包，CI 同一入口

# 2. 起一个本地实例：把 auth 分支的三份文件放进 data/release-metadata/ 再启动
go build -o /tmp/taosync-api ./cmd/opensync-api
/tmp/taosync-api -config data/config.yaml
curl -s -o /dev/null -w '%{http_code}\n' -X POST -H 'Content-Type: application/json' \
  --data '{"entries":[]}' http://127.0.0.1:8030/v1/trust/manifest   # 404
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8030/v1/trust/manifest  # 404
curl -s http://127.0.0.1:8030/v1/stats                              # 旧 sync-stats.db 的累计值
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8030/latest.json

# 3. 客户端判定顺序（冻结 service/system/programUpdate.py，需把 origin 指向上面的实例）
python - <<'PY'
import asyncio, sys
sys.path.insert(0, '.')
from service.system import programUpdate as update
update.TRUST_ORIGINS = ('http://127.0.0.1:8030',)
update.platform_target = lambda: 'linux-amd64'
try:
    asyncio.run(update.verify_digest('<served sha256>'))
    print('accept')
except Exception as exc:
    print(type(exc).__name__, exc)
PY

# 4. 发布链（静态）
bash -n scripts/publish-release-meta.sh
python -c "import yaml; [yaml.safe_load(open(p, encoding='utf-8')) for p in ['.github/workflows/publish-auth.yml','.github/workflows/auth-pages.yml']]"
git grep -n 'v1/trust/manifest\|TRUST_API_KEY\|publish-trust' -- .github scripts   # 空
```

发布链的临时裸仓库演练（合成资产 → 生成三份文件 → 首跑/复跑/并发冲突后推送）用一次性脚本完成，
未入库；其结论就是第 7 节列出的三件事，脚本逻辑与 `scripts/publish-release-meta.sh` 本身无关
（演练里只把它当被测对象，用 stub 顶替 `cmd/opensync-release split`）。

## 10. 未完成 / 转交

- ~~`cmd/opensync-release split` 三输出待改单输出~~：**已定不改**。业主确认三份元数据都必须发布
  （客户端在 `latest.json` 未覆盖目标 arch 时会回退读 `auth.json` / `auth-dev.json`），
  `scripts/publish-release-meta.sh` 现有的三输出调用与 `mktree` 三件内容就是最终形态。
- `publish-r2.py`、`release-checksums.py`、`controller/updateController.py`、
  `service/system/programUpdate.py` 仍 `import apiServer.trust_manifest`（冻结参照保留，本轮不动）。
  它们属于 Python 侧基线，Go 端 `internal/releasemeta` 与它们语义一致。
- `apiServer/index.html`、`apiServer/test_trust.py`、`apiServer/trust.py` 属冻结 Python 源，
  按要求保留作参照。
- `web/` 仅改了两个 locale 文件（授权范围内）。
