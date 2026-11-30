# W1 骨干切片说明（Go 主服务：配置 / SQLite / 身份 / HTTP 合同 / 静态嵌入）

- 分支：`jusda-cd-d-qinhao/ts-go-core`，工作区 `D:/software/Orca/taosync/ts-go-core`
- 冻结基线：`4c5c658b61c03e0a76a3857a7c15c9467edb5333`

本文档记录 W1 的**合同对照表**、**实跑证据**、**未完成清单**与**与冻结实现的有意偏离**。
凡是本切片未实现的动作一律返回明确的 not-implemented 业务错误（`code=500`），不做静默假实现。

---

## 1. HTTP 合同对照表

来源：`main.make_app` 的路由、`controller/*.py` 的方法分支、`web/src/api/*.js` 的请求。

响应统一为 `{"code":<int>,"data":<any>,"msg":<string>}`（`commonService.result_map`）：
`code=200` 成功、`code=500` 业务异常、`code=401` 会话失效。`msg` 语言由请求头
`Accept-Language` 决定，按请求隔离（不写全局状态）。

### 1.1 两种 401（本切片最关键的区分）

| 场景 | HTTP 状态 | JSON |
|---|---|---|
| 无 `Authorization`，会话 Cookie 缺失或校验失败 | **200** | `{"code":401,"data":null,"msg":<sign_in / login_expired>}` |
| 带 `Authorization` 但密钥无效 | **401** | `{"code":401,"data":null,"msg":<api_key_invalid>}` |
| 业务异常（校验失败等） | 200 | `{"code":500,"data":null,"msg":<异常文本>}` |

- `login_expired` 仅在请求确实带了会话 Cookie 时使用，否则用 `sign_in`（冻结
  `handle_request` 的判断）。
- `/svr/noAuth/*` 免鉴权，但**只要带 `Authorization` 仍然要校验**，失败即 HTTP 401。

### 1.2 路由与动作

| 方法 | 路径 | 载荷字段 | 返回 data | 状态 |
|---|---|---|---|---|
| POST | /svr/noAuth/login | userName, passwd | {id,userName,createTime} | 已实现 |
| PUT | /svr/noAuth/login | userName, key, passwd? | 无 passwd 时返回随机密码；有则 null | 已实现 |
| DELETE | /svr/noAuth/login | — | null | 已实现 |
| GET | /svr/user | — | {id,userName,createTime} | 已实现 |
| PUT | /svr/user | userName 或 (passwd, oldPasswd) | 改名返回新用户对象 | 已实现 |
| GET | /svr/settings | — | 5 个可编辑项 | 已实现 |
| PUT | /svr/settings | settings{...} | 合并后的可编辑项 | 已实现 |
| GET | /svr/settings/https | — | {enabled,configured,autoStart,port,httpPort} | 已实现 |
| PUT | /svr/settings/https | enabled, certificate?, privateKey?, port? | 同上 | 已实现 |
| DELETE | /svr/settings/https | — | 同上 | 已实现 |
| GET | /svr/settings/api-key | scope=general/execute | {enabled} | 已实现 |
| PUT | /svr/settings/api-key | action=enable/reset/disable, scope | {enabled} (+key 仅签发时) | 已实现 |
| GET | /svr/settings/update | — | info 载荷 | 已实现（supported=false，见 4） |
| GET | /svr/settings/update/check | — | — | 未实现 |
| GET | /svr/settings/update/releases | — | — | 未实现 |
| GET/POST | /svr/settings/update/online | — | — | 未实现 |
| POST | /svr/settings/update/online/install | — | — | 已退役（Android） |
| GET | /svr/settings/update/online/package | — | — | 未实现 |
| POST | /svr/settings/update/upload | multipart | — | 未实现 |
| GET/POST | /svr/language | language（POST） | "zh_CN"/"en" | 已实现 |
| GET | /svr/alist | alistId+path / 无 | — | 未实现 |
| POST/PUT/DELETE | /svr/alist | 见 jobController.Alist | — | 未实现 |
| GET | /svr/storage | engineId / action / types | — | 未实现 |
| POST/PUT/DELETE | /svr/storage | 见 jobController.Storage | — | 未实现 |
| GET | /svr/job | id/current/taskId/分页 | — | 未实现 |
| POST/PUT/DELETE | /svr/job | 见 jobController.Job | — | 未实现 |
| GET | /svr/job/groups | includeJobs | {groups,totalCount,ungroupedCount,jobs?} | 已实现 |
| POST/PUT/DELETE | /svr/job/groups | 见 jobGroups | — | 未实现 |
| GET | /svr/job/links | 无 id → 总览 | {jobs,rules} | 已实现 |
| GET | /svr/job/links?id=&page= | 历史 | — | 未实现 |
| POST/PUT/DELETE | /svr/job/links | 见 jobLinks | — | 未实现 |
| GET | /svr/notify | — | notify 行列表 | 已实现 |
| PUT | /svr/notify | notifyId+enable | null | 已实现 |
| PUT | /svr/notify | notify 对象（编辑） | — | 未实现 |
| DELETE | /svr/notify | notifyId | null | 已实现 |
| POST | /svr/notify | notify（新增或测试） | — | 未实现 |
| GET | / 与 /index.html | — | index.html | 已实现，`Cache-Control: no-store` |
| GET | 静态资源 | — | 文件 | 已实现：带摘要长缓存，缺失 404 |
| GET | 其它 SPA 路径 | — | index.html | 已实现 |

分页语义（`sqlBase.fetchall_to_page`）：`pageNum` 与 `pageSize` 同时存在时返回
`{dataList,count}`，`offset=(pageNum-1)*pageSize`；否则返回数组。

### 1.3 身份

- Cookie 名：HTTP `tao_sync`，HTTPS `__Host-tao_sync`（`BaseHandler.session_cookie_name`）。
- 签名算法：Tornado v2 signed value，
  `2|<len>:0|<len>:ts|<len>:name|<len>:base64(json)>|<hmac-sha256>`，
  密钥为 `data/secret.key` 内容（`cookie_secret=server['passwdStr']`）。有效期取 `expires`（默认 2 天）。
- Cookie 载荷 `{id,userName,sv}`，`sv = hmac_sha256(secret, "id:userName:passwd")[:32]`。
  校验时要求 id、userName、sv 三者都与库中当前行一致，因此**改密后旧 Cookie 立即失效**。
- 鉴权优先级：有 `Authorization` 先按 API 密钥解析，失败即失败（不回落 Cookie）；否则用 Cookie。
- API 密钥：general（`api_key`，前缀 `t-`，兼容历史无前缀）、execute（`execution_api_key`，前缀 `tx-`）。
  execute 密钥**仅**可用于 `PUT /svr/job` 且载荷恰为 `{pause:null, id}`（`Job.authenticated_user`）。
- 登录失败计数：按来源 IP（登录）/ 用户（改密）记录，300 秒窗口内超过 3 次锁定。

### 1.4 配置

优先级 defaults → `TAO_*` → `data/config.ini [tao]`。关键映射：

| 配置项 | 环境变量 | ini 名 |
|---|---|---|
| port | TAO_PORT | port |
| expires | TAO_EXPIRES | expires |
| timeout | **TAO_TASK_TIMEOUT** | **task_timeout**（否则 timeout） |
| source_full_scan_days | TAO_SOURCE_FULL_SCAN_DAYS / **TAO_SOURCE_FULL_SCAN_HOURS** | source_full_scan_days（否则 **source_full_scan_hours**） |
| anonymous_stats | TAO_ANONYMOUS_STATS | anonymous_stats |
| aliyun_auth_server | TAO_ALIYUN_AUTH_SERVER | aliyun_auth_server |
| 密码 | **TAO_PASSWORD** > TAO_PASSWD | `[tao] password` |

- 非法数值/布尔、空字符串文本项一律回退到上一层取值并记日志（与 `readValue` 一致）。
- `source_full_scan_hours`（环境与 ini 两处）都按 `/24` 换算为天。
- 设置落盘：读现有 ini（保留未知 section、未知键、原 `password` 行）→ 写临时文件 → fsync →
  `os.Rename` 原子替换。写入时会删掉 `source_full_scan_hours`，并同步已存在的 `task_timeout`。

### 1.5 持久化

- 表结构、索引、触发器、历史升级步骤全部逐条照抄 `common/sqlInit.py`，**首版不新增任何表/列/索引**。
- 迁移在单个事务内完成；每一步都带「表存在 / 列不存在」守卫，因此中断后可直接重跑。
- 空目录走首次启动；`user_list` 存在但为空时按冻结逻辑恢复（无业务数据则重建，有则拒绝并报错）。
- 数据库 `sqlVersion` 大于本构建的 `CU_VERSION=260718` 时**拒绝写入**并明确报错。
- 连接使用 `modernc.org/sqlite`（纯 Go），`busy_timeout(30000)` + `journal_mode(WAL)`，与冻结的
  `sqlite3.connect(timeout=30)` 对应。

---

## 2. 构建与运行证据

### 2.1 构建入口

`scripts/build-go.sh`（CI 与 Dockerfile 已按此契约引用）：

```
scripts/build-go.sh --target <goos/goarch[/goarm]> --out <dir> --version <ver> [--web-dist <dir>]
scripts/build-go.sh --all --out <dir> --version <ver> [--web-dist <dir>]
scripts/build-go.sh --list-targets
```

- 全部使用 `CGO_ENABLED=0`、`-trimpath`、`-ldflags "-s -w -X main.Version=<ver>"`，失败原样输出
  go build 错误并以非 0 退出。
- `--web-dist` 会把该目录拷到 `internal/webfs/dist`，构建结束后（含失败）恢复提交的占位文件。
- 产物命名沿用冻结 workflow 习惯：`<app>-<version>-<os>-<arch>[-v<N>][.exe]`，
  例如 `taosync-1.0.0-linux-arm64`、`taosync-1.0.0-linux-arm-v7`、`taosync-1.0.0-windows-amd64.exe`。

### 2.2 交叉编译（`scripts/build-go.sh --all --out /tmp/w1dist --version 0.0.0-w1`）

11/11 成功，全部 `CGO_ENABLED=0`（字节数，含占位前端）：

```
windows/amd64  12363264   windows/arm64 11456512
darwin/amd64   12331088   darwin/arm64  11671026
linux/amd64    12267680   linux/arm64   11600032
linux/386      11833504   linux/s390x   12910752
linux/ppc64le  12124320   linux/arm/v6  12255392
linux/arm/v7   12124320
```

### 2.3 运行证据（windows/amd64 原生，真跑）

```
go build -o /tmp/run1/taosync.exe ./cmd/taosync
TAO_PASSWORD=Smoke-Pass-1 /tmp/run1/taosync.exe --data data
```

启动日志：

```
已使用手动设定的密码。
初始化数据库完成
启动成功：http://127.0.0.1:8023/
```

HTTP 实测（服务在 8023 监听）：

| 请求 | 结果 |
|---|---|
| `GET /` | `HTTP/1.1 200`，`Cache-Control: no-store` |
| 错误密码 `POST /svr/noAuth/login` | `HTTP 200`，`{"code":500,"msg":"Wrong password"}` |
| 正确密码 | `HTTP 200`，`{"code":200,"data":{"id":1,"userName":"admin"}}` + 会话 Cookie |
| `GET /svr/user` 无 Cookie | `HTTP 200`，`{"code":401,"msg":"Please sign in"}` |
| `GET /svr/user` 有 Cookie | `HTTP 200`，`{"code":200,...}` |
| `GET /svr/user` 无效 Authorization | **`HTTP 401`**，`{"code":401,"msg":"API key is invalid or disabled"}` |
| `GET /assets/app-abc12345.js` | **`HTTP 404`**（不回落 index.html） |
| `GET /home/task` | `HTTP 200`（SPA 回落） |
| `PUT /svr/settings` | `HTTP 200`，`config.ini` 立即出现 `timeout = 123` / `anonymous_stats = False` |

进程重启后 `GET /svr/settings` 仍返回 `timeout=123`、`anonymous_stats=false`（配置持久化正确）。

### 2.4 旧库（冻结 CPython 生成）读写

`testdata/gen_legacy_db.py` 直接 import 冻结的 `common/sqlInit.py` 生成样本，未手写 DDL：

- `testdata/legacy-260718.db`：冻结首启库
- `testdata/legacy-250608.db` / `legacy-240905.db`：回滚到旧形状的库
- `testdata/legacy-*-frozen-upgraded.db`：上述旧库**经冻结版本自身升级**后的参照库

Go 侧读取 `legacy-250608.db` 的实跑结果：

```
启动日志：初始化数据库完成 / 启动成功
POST /svr/noAuth/login (admin / Test-Passw0rd)  -> HTTP 200 code=200   # 冻结密码摘要可用
GET  /svr/job/groups -> {"groups":[{"id":1,"name":"Group A","jobCount":1,...}]}
GET  /svr/notify     -> [{"id":1,"method":1,"params":"{\"key\":\"value\"}",...}]
CPython 复核：journal_mode=wal, sqlVersion=260718, jobs=1, items=1, groups=1,
             alist_list taosync://internal engineType=taosync protected=1,
             storage_mount cacheDays=30 copyConcurrency=5, job 列数=29
```

即：Go 能读冻结旧库、按原结构写回（升级到 260718），业务行与序列化字段全部保留。

### 2.5 两进程抢写锁

探针 `testdata/lockprobe`（同 `_pragma=busy_timeout(N)`），holder 持写事务 3 秒：

```
case A  waiter busy_timeout=5000: waited_ms=1890  write succeeded
case B  waiter busy_timeout=0:    waited_ms=1     database is locked (5) (SQLITE_BUSY)，退出码 2
```

`busy_timeout` 生效等待，`busy_timeout=0` 立即返回 `SQLITE_BUSY`，与冻结 `timeout=30` 的语义一致。

---

## 3. 测试

```
go build ./...            # 通过
go vet ./...              # 通过
go test ./internal/... -count=1
  ok  taosync/internal/auth
  ok  taosync/internal/config
  ok  taosync/internal/httpapi
  ok  taosync/internal/repository
```

覆盖要点：

- `internal/config`：默认值、环境变量、ini、非法值回退、`task_timeout`/`source_full_scan_hours` 换算、
  三种密码来源优先级、未知键保留、原子替换、`secret.key` 只创建一次。
- `internal/repository`：Go 首启库与冻结库的 `sqlite_master` + `PRAGMA table_info` 全量比对；
  两个旧版本升级后与「冻结版本自己升级过」的参照库比对；业务行保留；拒绝更新结构；
  迁移可重跑；首启生成密码只出现一次；空 `user_list` 恢复与拒绝破坏。
- `internal/auth`：PBKDF2/MD5 摘要、`sv` 语义、密钥形态、限流窗口；**冻结 Tornado 签发的 Cookie 在 Go 侧通过**，
  **Go 签发的 Cookie 在冻结 Tornado 侧通过**（`testdata/gen_cookie.py` 实测输出 `FROZEN-OK http/https`）。
- `internal/httpapi`：路由与动作、两种 401、管理员密钥/执行密钥可用动作、改密失效、
  `Accept-Language` 按请求隔离（含并发）、设置读写、只读端点、未实现路径明确报错、静态缓存与 404。

---

## 4. 未完成清单（缺口）

所有未实现路径都返回 `code=500` + 「尚未实现」消息，绝不返回成功。

1. `/svr/job`（全部方法）：作业增删改、手动执行/暂停/继续/中止、任务列表与详情、文件重试
   —— 属调度与同步切片（W2/W4）。分组/链接的**写入**同样未实现。
2. `/svr/alist`、`/svr/storage`：引擎与存储挂载管理、目录浏览、云盘操作 —— W3。
3. `/svr/notify` 的新增、编辑、测试发送 —— 通知提供方属 W4（列表、启停、删除已实现）。
4. `/svr/settings/update/*` 中除 `GET /svr/settings/update` 外的全部动作，以及程序上传与自动重启。
   `GET /svr/settings/update` 返回 `supported=false`、`onlineSupported=false`、`mode=unsupported`，
   避免前端发起本构建无法完成的更新。
5. `POST /svr/settings/update/online/install`：Android 专用，按 v0.2 退役，返回「不支持更新」。
6. 日志文件（`data/log/sys_*.log`）、日志保留清理、匿名统计上报、桌面壳页面 —— 未纳入本切片。

---

## 5. 与冻结实现的有意偏离

1. **`data/config.ini` 不做插值**：冻结代码用默认 `BasicInterpolation` 的 ConfigParser 读取，
   值里出现裸 `%` 会让它**整份放弃配置**（只打一行日志）。Go 侧一律按字面读取。
   理由：静默丢弃全部配置是缺陷而非合同；其余行为（大小写、`=`/`:`、续行、注释）保持一致。
2. **配置优先级**：冻结代码 `password = os.getenv('TAO_PASSWORD')` 无论是否设置都会覆盖已有值，
   与任务书「先默认值、再 TAO_*、后 config.ini」不符。Go 侧按任务书实现：
   `TAO_PASSWORD` > `TAO_PASSWD` > `[tao] password` > 默认 `RANDOM`。其余键仍是「ini 覆盖环境变量」。
3. **`user_list` 不再进程内缓存**：冻结 `userMapper` 缓存用户行，Go 每次读库。行为等价
   （同一库同一行），并避免「改名后缓存与 Cookie 重签」耦合。
4. **登录失败计数随进程重启清空**：冻结实现同样是内存字典，行为一致；重启后计数归零。
5. **not-implemented 文案不写进 `locales/*.yaml`**：该键是本切片新增，`locales/` 属冻结基线资产，
   文案内置在 `internal/settings`，中英各一条。W2 之后统一整理文案时可迁回 YAML。
6. **`GET /svr/settings/update` 的 `target` 由字符串改为对象**：冻结实现返回
   `platform_target()`（如 `linux-amd64`），本切片返回 `{"os":...,"arch":...}`，W4 落地更新器时
   按真实载荷对齐。当前 `supported=false`，前端不会据此启动更新。

---

## 6. 依赖清单（go.mod）

```
module taosync
go 1.27
require modernc.org/sqlite v1.63.0
indirect: github.com/dustin/go-humanize v1.1.0, github.com/google/uuid v1.6.0,
          github.com/mattn/go-isatty v0.0.24, github.com/ncruces/go-strftime v1.1.0,
          github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec,
          golang.org/x/sys v0.49.0, modernc.org/libc v1.80.1,
          modernc.org/mathutil v1.7.1, modernc.org/memory v1.12.1
```

驱动版本固定为 `modernc.org/sqlite v1.63.0`（纯 Go，无 cgo）。
