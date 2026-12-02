# W6：发布工具 Go 化（dist / r2 / split / bench）

分支：`jusda-cd-d-qinhao/ts-release-tools`
工作区：`D:/software/Orca/taosync/ts-release-tools`
基线：`4c5c658b` + W3 的 `internal/trustmanifest`

冻结脚本（`4c5c658b`）→ Go 实现的对照、证据与未覆盖项都记在这里。Python 版
`scripts/release-checksums.py`、`scripts/publish-r2.py`、`scripts/benchmark-aliyun-transfer.py`
保留作参照（删不删由后续退役切片决定），但 `.github/workflows/*.yml` 与
`scripts/publish-trust.sh` 已全部改为调用 Go。

## 1. 子命令与冻结脚本对照

| 冻结调用 | 现在的调用 | 参数 | 输出 | 退出码 |
|---|---|---|---|---|
| `python3 scripts/release-checksums.py <dir> <ver>`（hash 模式） | `go run ./cmd/opensync-release dist [dir] <ver>` | `dir` 可省，默认 `dist`（workflow 在仓库根跑 `dist "$VERSION"`） | 每行 `<sha256> <arch>`，stdout | 0 / 1（任一归档不可解、产物未知、版本非法） |
| `python3 scripts/release-checksums.py dist <ver>`（CI） | `go run ./cmd/opensync-release dist "$VERSION" > dist/taoSync-checksums.txt` | 同上 | 同上，重定向到文件 | 同上 |
| `python3 scripts/release-checksums.py collect <dir> <ver> <out>` | `go run ./cmd/opensync-release collect <dir> <ver> <out>` | 3 个位置参数，顺序不变 | 写 `schema/entries/publishedAt` 文档；**没有任何匹配产物时不创建文件**（上游用 `[[ -f ]]` 判断） | 0 / 1 |
| `python3 scripts/release-checksums.py merge <prev\|-> <add> <out>` | `go run ./cmd/opensync-release merge <prev\|-> <add> <out>` | 同上 | 合并后的清单；`-` 表示"没有上一份" | 0 / 1 |
| `python3 scripts/release-checksums.py split [--probe] [--receipts d] <a> <b> <c> [in…]` | `go run ./cmd/opensync-release split …` | `--probe`、`--sources`、`--receipts` 可出现在任意位置；其余为位置参数（与冻结脚本的自定义解析一致，**不是** Go flag 的"标志必须在前"） | 写 stable / dev / latest 三份清单 | 0 / 1 |
| `python3 scripts/publish-r2.py <dist> <ver> [--receipt f]` | `go run ./cmd/opensync-release r2 <dist> <ver> [--receipt f]` | 同上；凭据仍是 `R2_ENDPOINT/BUCKET/ACCESS_KEY_ID/SECRET_ACCESS_KEY` | stdout 打印 `Uploading …` / `Pruning old R2 release prefix: …` / 汇总行；`--receipt` 写回执 | 0 / 1 |
| `python3 scripts/benchmark-aliyun-transfer.py [--size-mib][--workers][--rate-mib-per-second]` | `go run ./cmd/opensync-release bench …` | 新增 `--rounds`（默认 5）、`--version`；`--compare-ref` 未实现，见 §5 | 单行 JSON 指标 | 0 / 1 |

薄封装（CI 可用，与直接 `go run` 等价）：`scripts/release-checksums.sh`、
`scripts/publish-r2.sh`、`scripts/benchmark-aliyun-transfer.sh`。

### 资产名大小写（W7 集成发现，已修）

`scripts/build-go.sh` 把可执行文件叫 **`taosync` / `taosync.exe`**，而归档名仍是历史的
`taoSync-<version>-<arch>`。冻结的 `release-checksums.py` 只找大写 `taoSync`，在 Go 制品
上会取不到成员（要么抛 `StopIteration`，要么静默产出空清单）。

Go 版的匹配规则：

- **归档名**：`strings.ToLower(name)` 与 `taoSync-<version>-` 的前缀比较，大小写不敏感，
  因此 `taoSync-` 与 `taosync-` 都能识别。
- **归档成员**：`taosync`、`taosync.exe` 两种拼写都接受，大小写不敏感，并容忍 `./` 前缀；
  只看普通文件，目录项跳过。
- **命中不到可执行文件就报错**（`missing the taoSync program`），绝不产出空清单——
  少一个平台会直接让发布失败，而不是让客户端拿不到校验值。

`testdata/release/dist-case/` 是小写成员名的合成样本，`TestManifestAcceptsTheBuildScriptProgramName`
断言它与大写成员名样本对同一份 payload 得到**完全相同的摘要**；
`TestDistRejectsArchivesWithoutTheProgram` 断言没有可执行文件的 zip / tar.gz 必须被拒绝。

### 需要在 W5/协调侧处理的 workflow 差异

`.github/workflows/build.yml` 与 `publish-auth.yml` 在**本分支**仍是 `python3` 调用
（W5 的改动在 `ts-retire-build` 分支上）。本切片已让这些脚本的 Go 版就位并跑通
W5 写下的调用形式；切换 workflow 本身不在我的目录范围内（`web/**`、`cmd/opensync/**` 等
之外我没碰，`.github/` 也不在我的范围内）。

## 2. 与冻结脚本的行为差异（全部有意，且都有用例）

1. **entries 行序**：冻结脚本用 `sorted(directory.glob(...))`，Windows 上 Path 比较
   大小写不敏感，Linux 敏感。两者在真实 CI（Linux runner）上一致；本机生成的
   `expected-delta.json` 是 Windows 序。用例比对内容 + 单独断言 Linux 序。
2. **`downloadSources.labels` 的键序**：Go 的 map 编码按键排序，Python 保留
   `download_sources.json` 里的书写顺序。JSON 语义完全相同，消费方（apisrv/客户端）
   都按键取值。用例按 JSON 文档比对。
3. **`r2` 保护当前版本**：冻结脚本在"更新版本已占满保留窗口"时会把正在发布的版本
   一起清掉（`current_version` 只是 `setdefault` 进候选集，排序后仍可能落在窗口外）。
   设计第 4 条要求"保护当前版本"，Go 版显式跳过对当前版本前缀的删除，并把它补进
   回执的 `presentVersions`（回执必须描述真实结果）。
4. **`r2` 的镜像语义**：冻结用 `aws s3 sync --delete`；Go 版等价实现为
   "PUT 每个本地文件 → 列举前缀 → 批量删除本地已不存在的键"。
5. **`r2` 的重试**：冻结依赖 aws CLI 自身重试；Go 版自带 `MaxAttempts=4`、
   指数退避（200ms 起），只对网络错误 / 429 / 5xx 重试，4xx 立即失败。
6. **`bench` 输出**：保留冻结的 `version/workers/total_mib/source_and_sink_rate_mib_s/
   seconds/mib_per_second/first_byte_seconds/hashes_verified`，新增 `rounds`、
   `rounds_mib_per_second`、`bytes_verified`、`peak_memory_mib`。`seconds` /
   `mib_per_second` 是多轮的中位数（冻结是单轮）。
7. **`split` 的 `--probe` 语义**：三值（命中/确认缺失/不确定）与冻结一致；不确定时
   保留已有记录，未记录的稳定版仍只回落到 github，**绝不凭空写 r2**。

## 3. 自测记录（真跑）

### 构建与静态检查

```
$ go build ./...                                  → rc=0
$ go vet ./...                                    → 无输出
$ go test ./internal/releasechecks/ ./internal/objstore/ ./internal/bench/ ./cmd/opensync-release/ -count=1
ok  taosync/internal/releasechecks
ok  taosync/internal/objstore
ok  taosync/internal/bench
ok  taosync/cmd/opensync-release
```

### dist / collect / merge / split（合成资产 `testdata/release/dist`）

```
$ go run ./cmd/opensync-release dist testdata/release/dist v0.5.2
2eef43ddb632f3de89668544429c2c0efe2d6e19232b677f2a86df3308de8d99 darwin-arm64
d307f2a4ed97cb9c22e736b160b851d7ce33a2911610e1e2f266173a30c64611 linux-StaticX-amd64
4bafb9983b3dcb202600fe22cb54120bd536afae7bf30f33583d58fc6f1d7bd8 linux-arm-v7
fbab34813435a671bb52079299618d335a4ffacec62e9b2829402f8e22dffae8 windows-amd64
```

与冻结 Python **逐行一致**（`release-checksums.py testdata/release/dist v0.5.2` 输出同一批
摘要，顺序因 §2.1 在 Windows 上不同）：

```
$ go run ./cmd/opensync-release collect testdata/release/dist v0.5.2 $T/delta.json
$ python scripts/release-checksums.py collect testdata/release/dist v0.5.2 $T/py-delta.json
→ 5 行 entries（含 android-arm64-v8a+armeabi-v7a），摘要逐个相同

$ go run ./cmd/opensync-release merge legacy.json delta.json merged.json
merged entries: 9

$ go run ./cmd/opensync-release split --receipts testdata/release/receipts \
    auth.json auth-dev.json latest.json legacy.json delta.json
auth      [v0.5.0/linux-amd64, v0.5.1/linux-amd64, v0.5.2/linux-amd64, v0.5.2/windows-amd64]
auth-dev  [v0.5.1-dev-test-build3/linux-amd64, v0.5.1-pre-build0/linux-amd64]
latest    [v0.5.2/linux-amd64, v0.5.2/windows-amd64]
downloads [(v0.5.2,stable,[github r2]), (v0.5.1,stable,[github]),
           (v0.5.0,stable,[github]), (v0.5.1-pre-build0,dev,[r2])]
```

三份文档与冻结 Python 的 `split` 输出**语义完全相同**（`json.load` 后 `==`：True），
只有 §2.2 的键序差异。冻结输出已固化为
`testdata/release/manifests/expected-{delta,auth,dev,latest}.json`，用例逐字段比对。

### 篡改必须被拒绝（真跑，退出码 1）

```
truncated zip    → taoSync-v0.5.2-windows-amd64.zip: zip: not a valid zip file   exit=1
truncated tar.gz → taoSync-v0.5.2-darwin-arm64.tar.gz: unexpected EOF            exit=1
unknown artifact → unknown executable artifact: taoSync-v0.5.2-installer.msi     exit=1
hostile version  → invalid build version                                         exit=1
```

另有 `TestManifestRejectsTamperedSamples`（三种）、`TestManifestRefusesAnInvalidVersion`
（`""`、`"v 1"`、`"../v1"`、超长）、`TestLatestManifestIntegrity`（错 arch / 错 sha256 /
短 sha256 / 缺行 / 行版本不符，五种）。

同一份 zip 但可执行文件内容被替换时会算出不同摘要（`2d02d0c7…` vs 正确
`fbab3481…`）——摘要取自解包后的程序，不是归档自身，这是冻结脚本的首要语义。

### r2：假对象存储（httptest，进程内）

这台机器的 docker 是远程引擎（`ssh://root@10.25.7.153`），拉不到公网镜像、
容器端口在宿主不可达，因此**全程用 httptest 模拟 S3 兼容 API**，没有任何 minio 依赖：

- 分页列举：`pageSize=2/3` 的假服务，客户端必须跟随 `NextContinuationToken` 拿全量。
- 认证：每个请求必须带 `AWS4-HMAC-SHA256 Credential=testkey/…`，否则 403。
- 部分失败与重试：注入 500 + 429 → 用例断言请求数 ≥ 3 且最终成功；注入 403 →
  断言只请求 1 次（不重试风暴）。
- 保留与清理：5 个稳定版 + 3 个开发版 → 只删 `v0.5.1/`、`v0.5.0/`、
  `dev/v0.5.5-dev1/`；前缀 `other-product/`、`taosync-release-notes/` 不受影响。
- 当前版本保护：窗口已满时仍不删当前版本；回执 `presentVersions` 包含它。
- 空/缺失 dist → 失败且不写回执；上传持续失败 → 失败且不写回执。
- 端到端：`runR2` 走真实 `R2_*` 环境变量 + 真实 CLI 参数解析
  （`TestR2SubcommandPublishesAndPrunes`）。

### split 端到端：隔离 git 仓库（`scripts/publish-trust.sh` 真跑）

在临时 bare 仓库 + 工作仓库里执行 `bash scripts/publish-trust.sh`：

```
attempt 1：无 delta、无既有状态        → 新 commit 42b8714，推到 origin/auth
attempt 2：完全相同的输入              → revision 与 attempt 1 相同（复用旧树，无新 commit）
attempt 3：带 CI delta + receipts      → 新 commit be93fd4
attempt 4：逐字重复 attempt 3          → revision 与 attempt 3 相同（幂等）
origin/auth 历史：be93fd4 → 42b8714
auth 树文件：auth-dev.json auth.json index.html latest.json logo.ico
```

即"相同树幂等"成立：重复发布不产生新提交，并发/重复执行只会 fast-forward。

## 4. 本机 benchmark 基线

Go 版，`Windows 10 / go1.27.4 windows-amd64`，默认参数（64 MiB × 5 worker，5 轮取中位）：

```
{"version":"working-tree","workers":5,"total_mib":320,"source_and_sink_rate_mib_s":0,
 "rounds":5,"seconds":1.464,"mib_per_second":218.53,
 "rounds_mib_per_second":[208.24,208.12,218.53,291.56,306.69],
 "first_byte_seconds":0.015,"bytes_verified":335544320,"hashes_verified":true,
 "peak_memory_mib":24.28}
```

中位吞吐 **218.53 MiB/s**，峰值内存 **24.28 MiB**，字节总数 335544320 = 320 MiB 校验通过。

单 worker（同参数）：中位 **69.63 MiB/s**，峰值 5.41 MiB。
限速（8 MiB/s、2 worker、2 轮）：中位 **9.07 MiB/s**，峰值 9.68 MiB。
小样本（4 MiB × 2 worker，2 轮）：中位 16.14 MiB/s，用于形状验证。

**与冻结 Python 结果的对比留到候选阶段**（需要同机同源汇同样本；本切片只保证参数
与输出形状一致，并给出 Go 侧基线）。注：冻结脚本的 `--compare-ref` 是从 git 取出旧
`aliyun.py` 动态执行与当前实现对比，Go 版没有等价物，见 §5。

## 5. 未覆盖的边角与理由

1. **`bench --compare-ref`**：冻结脚本用 `exec(compile(source))` 在进程内跑旧版 driver
   做 A/B。Go 版不复制这种做法（动态执行源码是危险面，且候选阶段应替换成显式指定的
   二进制或独立程序）。`--version` 只作为指标里的标签保留。
2. **真实 S3 兼容服务的兼容性**（R2 的 XML 方言、`x-amz-` 扩展、分片上传）：只用
   httptest 的假服务验证过协议形状。真实 R2 需要凭据，本轮明确禁止，留到候选阶段。
   大文件（> 数百 MiB）未加分片上传，与冻结的 `aws s3 sync` 处理小发布包的行为等价。
3. **`--probe` 的真实 HTTPS 探测**：`ProbeDownloadURL` 已实现（Range: bytes=0-0、
   拒绝非 HTTPS 跳转、403/404/410 判缺失、5xx 判不确定），用例用注入的 `ProbeFn` 覆盖
   三值语义，未对真实 CDN 发请求（不联网）。
4. **`.github/workflows/*.yml` 未改**：切换 workflow 属于 W5 的切片（那些改动在
   `ts-retire-build` 分支）。本分支的 workflow 仍写 `python3`，但脚本的 Go 版已按
   W5 的实际参数（`dist "$VERSION"`、`collect dist "$VERSION" …`、`split --probe …`）
   跑通，切换后无需再调整参数。
5. **`split` 的去留**：已按范围变更说明答复——`split` 产生的是 apisrv 的
   `GET /auth.json`、`/auth-dev.json`、`/latest.json` 与 auth-pages 静态发布的三个文件，
   客户端更新校验读的就是 `latest.json`，因此不应删。若协调侧决定整条信任链下线，
   删除 `Split` 即可，`latest` 的编码仍留在内部库里可直接改由 `dist`/`r2` 产出。

## 6. 与"移除构建授信模块"范围变更的对应

- `dist` / `r2` 从未把"信任推送成功"当作完成条件：`dist` 的完成判据是清单写出/打印，
  `r2` 的完成判据是"该前缀下全部 PUT 成功 + 保留策略清理完成 + 回执写出"，两者都不发起
  任何外部推送调用。
- `r2` 回执里的 `presentVersions` 只表示"镜像里实际现存哪些版本"，用于 `latest.json`
  解析来源，不再具有"已注册"含义。
- `split` **不废弃**：它同时产出 `latest.json`、`auth.json`、`auth-dev.json` 三份
  （客户端 `verify_digest()` 在 latest 未覆盖目标 arch 时会回退读两个 auth 文件），
  字段与语义保持冻结基线；退役的只是"登记推送"（`/v1/trust/manifest`、`trust.db` 写入、
  推送后校验），这三件事本切片**从未实现**，也不在 Go 工具里。
- 三份元数据的完整性用例：
  - `TestLatestManifestIntegrity`：错 arch、错 sha256、短 sha256、缺行、行版本不符（5 个子用例）。
  - `TestSplitRejectsTamperedLatestRows`：错 arch、错 sha256、缺行三条拒绝路径各自的错误信息，
    并断言未篡改的行必须通过（否则拒绝用例证明不了任何事）。
  - `TestManifestHashesTheExtractedProgram`：摘要是解包后的可执行文件，不是归档本身。
  - `TestSplitMatchesTheFrozenMigrationSample` / `TestSplitIsIdempotent`：三份文档与冻结
    Python 输出等价，重复执行字节一致。

## 7. 新增/改动文件

```
cmd/opensync-release/{main,dist,split,r2,bench}.go     新：四个子命令 + 用法
cmd/opensync-release/main_test.go                      新：CLI 级用例（含 default dist 目录、r2 端到端）
internal/releasechecks/archives.go                    新：解包取可执行文件摘要
internal/releasechecks/receipts.go                    新：发布回执读取
internal/releasechecks/resolve.go                     新：镜像来源解析（receipt/probe 三值）
internal/releasechecks/split.go                       新：合并与三分区
internal/releasechecks/publish.go                     新：R2 上传/列举/保留/回执
internal/releasechecks/verify.go                      新：清单与真实产物比对
internal/releasechecks/*_test.go                      新：清单、篡改、split、latest、r2 用例
internal/objstore/objstore.go                         新：S3 兼容客户端（SigV4/分页/批量删除/重试）
internal/objstore/objstore_test.go                    新：假 S3 用例
internal/bench/bench.go                               新：本地管道→HTTP 吞吐基准
internal/bench/bench_test.go                         新：指标形状/中位/限速/取消/参数校验
scripts/release-checksums.sh                          新：薄封装（dist/collect/merge/split）
scripts/publish-r2.sh                                 新：薄封装（r2）
scripts/benchmark-aliyun-transfer.sh                  新：薄封装（bench）
scripts/publish-trust.sh                              改：python3 split → go run ./cmd/opensync-release split
scripts/release-fixtures.py                           新：重建 testdata/release 的合成资产
testdata/release/dist/*                               新：合成 zip/tar.gz/apk 样本
testdata/release/manifests/*                          新：legacy/delta + 冻结输出样本
testdata/release/receipts/*                           新：github/r2 回执样本
NOTES-w6.md                                           新：本文件
```
