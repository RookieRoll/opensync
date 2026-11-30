# 旧库样本（testdata/apiserver）

这里放的是**冻结 Python 实现**（提交 `4c5c658b61c03e0a76a3857a7c15c9467edb5333`）生成的旧数据库，
用来证明 Go 端的 `internal/apisrv`（信任清单）与 `internal/statscounter`（匿名统计）能直接读旧库。

Go 测试会把它们**复制到临时目录**再读写（`copyFixture`），受控样本本身不会被测试改动。

## 1. 生成脚本

`generate_legacy.py`，Python 3.12 + 标准库 `sqlite3`，无第三方依赖：

- 用冻结的 `apiServer/trust_manifest.py` 生成推送用 manifest 字节
  （`encode_manifest(rows, download_sources=..., version_sources=...)`），再按 `apiServer/trust.py` `snapshot()`
  里**逐字相同**的 DDL 建库、`parse_builds()` 拆行插入；
- 故意**不建 `published_at` 列**，覆盖最老的一版 trust.db；
- 用 `apiServer/sync_stats.py` `SyncTotals.__init__` 的 DDL 建 `sync-stats.db`，
  并用冻结实现的 `int(text)` 读回校验（超出 2^64 也不丢精度）。

为什么不 import `apiServer/trust.py` / `sync_stats.py`：两者在模块顶层 `import tornado`，
脚本运行环境没有 tornado。建表语句与插入语句照抄冻结源码（见下），生成结果见第 3 节的 sha256。

冻结源码对应片段，便于逐行 diff：

```python
# apiServer/trust.py  snapshot()
db.execute('CREATE TABLE IF NOT EXISTS builds (version TEXT, arch TEXT, sha256 TEXT, '
           'UNIQUE(version, arch, sha256))')
db.execute('CREATE TABLE IF NOT EXISTS metadata (key TEXT PRIMARY KEY, value TEXT)')
db.execute('INSERT INTO builds (version, arch, sha256, published_at) VALUES (?, ?, ?, ?) '
           'ON CONFLICT(version, arch, sha256) DO UPDATE SET published_at=excluded.published_at '
           'WHERE builds.published_at IS NULL', parsed_rows)
db.execute('INSERT INTO metadata (key, value) VALUES (?, ?) '
           'ON CONFLICT(key) DO UPDATE SET value=excluded.value',
           ('download_sources', json.dumps(incoming_sources, ensure_ascii=False)))
db.execute('INSERT INTO metadata (key, value) VALUES (?, ?) '
           'ON CONFLICT(key) DO UPDATE SET value=excluded.value',
           ('version_sources', json.dumps(incoming_version_sources, ensure_ascii=False)))

# apiServer/sync_stats.py  SyncTotals.__init__()
db.execute('CREATE TABLE IF NOT EXISTS totals (id INTEGER PRIMARY KEY CHECK(id=1), '
           'files TEXT NOT NULL, bytes TEXT NOT NULL)')
db.execute("INSERT OR IGNORE INTO totals VALUES (1, '0', '0')")
```

样本用的是这一版的**三列** `builds`（老库没有 `published_at`），
所以插入语句是 `INSERT INTO builds (version, arch, sha256) VALUES (?, ?, ?)`。

## 2. 表结构与字段

### legacy-trust.db

| 表 | 列 / 约束 | 说明 |
|---|---|---|
| `builds` | `version TEXT`, `arch TEXT`, `sha256 TEXT`, `UNIQUE(version, arch, sha256)` | 发布记录；**没有 `published_at`**，Go 端首次写入时用 `ALTER TABLE` 补列 |
| `metadata` | `key TEXT PRIMARY KEY`, `value TEXT` | `download_sources` / `version_sources` 的 JSON |

`builds` 内容（按 rowid 插入顺序，sha256 用重复字符构造：仍是 64 位小写十六进制，便于人工核对）：

| version | arch | sha256 |
|---|---|---|
| `v0.5.1` | `linux-amd64` | `aaaa…`（a×64） |
| `v0.5.2` | `linux-amd64` | `bbbb…`（b×64） |
| `v0.5.2` | `windows-amd64` | `cccc…`（c×64） |
| `v0.5.3-dev-build1` | `linux-amd64` | `dddd…`（d×64） |
| `v0.5.3-beta.1` | `linux-amd64` | `eeee…`（e×64） |

`metadata` 两行：

- `download_sources`：stable = `github` / `r2` / `mirror`（`mirror` 带 `zh-CN`、`en` 标签，标题分别是 `备用镜像`、`Backup Mirror`）；
  dev = `r2`（`…/taosync-release/dev/{version}/{filename}`）。
- `version_sources`：`{"v0.5.1": ["github"], "v0.5.2": ["github", "r2", "mirror"],
  "v0.5.3-dev-build1": ["r2"], "v0.5.3-beta.1": []}`。

### legacy-sync-stats.db

| 表 | 列 / 约束 | 说明 |
|---|---|---|
| `totals` | `id INTEGER PRIMARY KEY CHECK(id=1)`, `files TEXT NOT NULL`, `bytes TEXT NOT NULL` | 单行累计值，十进制文本 |

| id | files | bytes |
|---|---|---|
| 1 | `123456789012345678901234567890` | `98765432109876543210987654321098765` |

## 3. 有意设置的边界值

1. **缺 `published_at` 列**：验证 Go 端读取最老 schema 后 `ALTER TABLE` 升级，且
   `ON CONFLICT … WHERE builds.published_at IS NULL` 保留首次发布日期（`TestLegacyRegistryAndStatisticsFixtures`
   推送后再读 `/latest.json`）。
2. **累计值超过 2^64**：`files ≈ 1.23e29`、`bytes ≈ 9.88e34`，都远大于 `2^64-1 ≈ 1.8e19`，且位数不同，
   验证 TEXT 列 + `math/big` 的读取、`GET /v1/stats` 返回十进制字符串、以及继续累加不丢精度。
3. **空 `version_sources` 数组**（`v0.5.3-beta.1`）：验证“未确认上传到任何镜像的版本不进下载目录”。
4. **`v0.5.1` 只记录 `github`**：验证记录的来源优先于默认来源（默认 stable 是 `github` + `r2`）。
5. **`v0.5.2` 有两个 arch**：验证产物命名 `taoSync-v0.5.2-linux-amd64.tar.gz` /
   `taoSync-v0.5.2-windows-amd64.zip`。
6. **stable 与 dev 混合**：验证 `/auth.json`（stable）、`/auth-dev.json`（dev）、`/latest.json`（最新 stable + 下载目录）的分流。

## 4. 重生成与校验

```sh
python testdata/apiserver/generate_legacy.py
sha256sum testdata/apiserver/legacy-*.db
```

实测连续生成两次字节一致（`git status` 无 diff）：

```
0a57294ebda9e8cd4eb5d716a5b82f1887115e4a9de41bf5797d92a660b1f1bc  legacy-trust.db
0e4cab185d7d0634f50bbd0fe410eab444328bb55fac026f4581a63842c00010  legacy-sync-stats.db
```

SQLite 文件不写时间戳，脚本固定了插入顺序与全部内容，因此**同一 sqlite3 版本下可复现**；
若换 sqlite3 主版本，页面组织可能变化导致 sha256 不同，但表内容与查询结果不变。

## 5. 与 .gitignore 的关系

仓库根 `.gitignore` 忽略 `*.db`；本目录的 `.gitignore` 用 `!*.db` 把这两个样本重新纳入版本库。

## 6. 使用方

- `internal/apisrv/trust_test.go` → `TestLegacyRegistryAndStatisticsFixtures`
  （复制样本后读 `/auth.json`、`/latest.json`、`/v1/stats`，再向旧库推送以验证补列与来源替换）。
- `internal/apisrv/server_test.go` 的 `copyFixture` 负责复制到临时目录。
- `internal/statscounter/totals_test.go` 不依赖这两个文件（自建临时库，覆盖落盘失败重试）。
