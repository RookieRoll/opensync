# W1 骨干 + 作业域/调度器 说明（Go 主服务）

- 分支：`jusda-cd-d-qinhao/ts-go-core`，工作区 `D:/software/Orca/taosync/ts-go-core`
- 冻结基线：`4c5c658b61c03e0a76a3857a7c15c9467edb5333`

本文档记录**合同对照表**、**实跑证据**、**未完成清单**与**与冻结实现的有意偏离**。
凡是本切片未实现的动作一律返回明确的 not-implemented 业务错误（`code=500`），不做静默假实现。

---

## 0. 切片边界

| 领域 | 归属 | 状态 |
|---|---|---|
| 配置、SQLite、身份、HTTP 骨架、静态嵌入 | 骨干切片（本文 1~6 节） | 完成 |
| 作业域 + 调度器（`controller/jobController.py`、`jobService/jobGroups/jobLinks/taskService/fileRetry`、`jobMapper/jobGroupMapper/jobLinkMapper`） | 本切片（第 7 节） | 完成，除同步执行体外 |
| `jobClient` 同步执行体（比对/目录缓存/指纹/过滤器/空源保护） | 后续切片，接口已冻结（7.7） | 桩，明确报错 |
| alist / storage / notify / 更新控制器 | 后续切片 | 桩，明确报错 |

---

## 1. HTTP 合同对照表（骨干）

来源：`main.make_app` 的路由、`controller/*.py` 的方法分支、`web/src/api/*.js` 的请求。

响应统一为 `{"code":<int>,"data":<any>,"msg":<string>}`（`commonService.result_map`）：
`code=200` 成功、`code=500` 业务异常、`code=401` 会话失效。`msg` 语言由请求头
`Accept-Language` 决定，按请求隔离（不写全局状态）。

### 1.1 两种 401（最关键的区分）

| 场景 | HTTP 状态 | JSON |
|---|---|---|
| 无 `Authorization`，会话 Cookie 缺失或校验失败 | **200** | `{"code":401,"data":null,"msg":<sign_in / login_expired>}` |
| 带 `Authorization` 但密钥无效 | **401** | `{"code":401,"data":null,"msg":<api_key_invalid>}` |
| 业务异常（校验失败等） | 200 | `{"code":500,"data":null,"msg":<异常文本>}` |

- `login_expired` 仅在请求确实带了会话 Cookie 时使用，否则用 `sign_in`。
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
| GET | /svr/settings/update | — | info 载荷 | 已实现（supported=false） |
| GET | /svr/settings/update/check | — | — | 未实现 |
| GET | /svr/settings/update/releases | — | — | 未实现 |
| GET/POST | /svr/settings/update/online | — | — | 未实现 |
| POST | /svr/settings/update/online/install | — | — | 已退役（Android） |
| GET | /svr/settings/update/online/package | — | — | 未实现 |
| POST | /svr/settings/update/upload | multipart | — | 未实现 |
| GET/POST | /svr/language | language（POST） | "zh_CN"/"en" | 已实现 |
| GET | /svr/alist | — | — | 未实现（W3） |
| POST/PUT/DELETE | /svr/alist | — | — | 未实现（W3） |
| GET | /svr/storage | — | — | 未实现（W3） |
| POST/PUT/DELETE | /svr/storage | — | — | 未实现（W3） |
| GET | /svr/notify | — | notify 行列表 | 已实现 |
| PUT | /svr/notify | notifyId+enable | null | 已实现 |
| PUT | /svr/notify | notify 对象（编辑） | — | 未实现（W4） |
| DELETE | /svr/notify | notifyId | null | 已实现 |
| POST | /svr/notify | notify（新增或测试） | — | 未实现（W4） |
| GET | / 与 /index.html | — | index.html | 已实现，`Cache-Control: no-store` |
| GET | 静态资源 | — | 文件 | 带摘要长缓存，缺失 404 |
| GET | 其它 SPA 路径 | — | index.html | 已实现 |

`/svr/job`、`/svr/job/groups`、`/svr/job/links` 见第 7 节。

### 1.3 身份

- Cookie 名：HTTP `tao_sync`，HTTPS `__Host-tao_sync`。
- 签名算法：Tornado v2 signed value，
  `2|<len>:0|<len>:ts|<len>:name|<len>:base64(json)>|<hmac-sha256>`，密钥为 `data/secret.key` 内容。
  有效期取 `expires`（默认 2 天）。
- Cookie 载荷 `{id,userName,sv}`，`sv = hmac_sha256(secret, "id:userName:passwd")[:32]`；
  校验要求 id、userName、sv 三者与库中当前行一致，因此**改密后旧 Cookie 立即失效**。
- 鉴权优先级：有 `Authorization` 先按 API 密钥解析，失败即失败（不回落 Cookie）；否则用 Cookie。
- API 密钥：general（`api_key`，前缀 `t-`，兼容历史无前缀）、execute（`execution_api_key`，前缀 `tx-`）；
  execute 密钥**仅**可用于 `PUT /svr/job` 且载荷恰为 `{pause:null, id}`。
- 登录失败计数：按来源 IP（登录）/ 用户（改密）记录，300 秒窗口内超过 3 次锁定。

### 1.4 配置

优先级 defaults → `TAO_*` → `data/config.ini [tao]`。

| 配置项 | 环境变量 | ini 名 |
|---|---|---|
| port | TAO_PORT | port |
| expires | TAO_EXPIRES | expires |
| timeout | **TAO_TASK_TIMEOUT** | **task_timeout**（否则 timeout） |
| source_full_scan_days | TAO_SOURCE_FULL_SCAN_DAYS / **TAO_SOURCE_FULL_SCAN_HOURS** | source_full_scan_days（否则 **source_full_scan_hours**） |
| anonymous_stats | TAO_ANONYMOUS_STATS | anonymous_stats |
| aliyun_auth_server | TAO_ALIYUN_AUTH_SERVER | aliyun_auth_server |
| 密码 | **TAO_PASSWORD** > TAO_PASSWD | `[tao] password` |

非法数值/布尔、空字符串文本项回退到上一层取值并记日志；`source_full_scan_hours` 按 `/24` 换算。
设置落盘：保留未知 section/键与原 `password` 行 → 临时文件 → fsync → `os.Rename`。

### 1.5 持久化

表结构、索引、触发器、历史升级步骤逐条照抄 `common/sqlInit.py`，**不新增任何表/列/索引**。
迁移单事务、每步带「表存在/列不存在」守卫（可重跑）、拒绝更新结构、复刻空 `user_list` 恢复。
连接 `modernc.org/sqlite`（纯 Go），`busy_timeout(30000)` + `journal_mode(WAL)`。

---

## 2. 构建与运行证据

### 2.1 构建入口

`scripts/build-go.sh`（CI 与 Dockerfile 已按此契约引用）：

```
scripts/build-go.sh --target <goos/goarch[/goarm]> --out <dir> --version <ver> [--web-dist <dir>]
scripts/build-go.sh --all --out <dir> --version <ver> [--web-dist <dir>]
scripts/build-go.sh --list-targets
```

`CGO_ENABLED=0`、`-trimpath`、`-ldflags "-s -w -X main.Version=<ver>"`；失败原样输出并非 0 退出；
`--web-dist` 构建期内覆盖 `internal/webfs/dist`，结束后（含失败）恢复占位文件。
产物命名：`<app>-<version>-<os>-<arch>[-v<N>][.exe]`。

### 2.2 交叉编译（11/11 成功，字节数含占位前端）

```
windows/amd64  12363264   windows/arm64 11456512
darwin/amd64   12331088   darwin/arm64  11671026
linux/amd64    12267680   linux/arm64   11600032
linux/386      11833504   linux/s390x   12910752
linux/ppc64le  12124320   linux/arm/v6  12255392
linux/arm/v7   12124320
```

### 2.3 运行证据（windows/amd64 原生）

```
GET /                          -> HTTP 200, Cache-Control: no-store
POST /svr/noAuth/login 错密码  -> HTTP 200, {"code":500,"msg":"Wrong password"}
POST /svr/noAuth/login 正确    -> HTTP 200, {"code":200,"data":{"id":1,"userName":"admin"}}
GET /svr/user 无 Cookie        -> HTTP 200, {"code":401,"msg":"Please sign in"}
GET /svr/user 无效 Authorization -> HTTP 401, {"code":401,"msg":"API key is invalid or disabled"}
GET /assets/app-abc12345.js    -> HTTP 404（不回落 index.html）
GET /home/task                 -> HTTP 200（SPA 回落）
PUT /svr/settings              -> HTTP 200，config.ini 立即出现 timeout = 123
重启后 GET /svr/settings       -> 仍为 timeout=123、anonymous_stats=false
```

### 2.4 旧库（冻结 CPython 生成）读写

`testdata/gen_legacy_db.py` 直接 import 冻结 `common/sqlInit.py` 生成样本。Go 读取 `legacy-250608.db`：

```
启动日志：初始化数据库完成 / 启动成功
POST /svr/noAuth/login (admin / Test-Passw0rd) -> HTTP 200 code=200
GET  /svr/job/groups -> {"groups":[{"id":1,"name":"Group A","jobCount":1,...}]}
CPython 复核：journal_mode=wal, sqlVersion=260718, jobs=1, items=1, groups=1,
             storage_mount cacheDays=30 copyConcurrency=5, job 列数=29
```

### 2.5 两进程抢写锁

```
case A  waiter busy_timeout=5000: waited_ms=1890  write succeeded
case B  waiter busy_timeout=0:    waited_ms=1     database is locked (5) (SQLITE_BUSY)
```

---

## 7. 作业域与调度器（本切片）

### 7.1 分层与依赖方向

```
HTTP (internal/httpapi)  ->  jobs (用例)  ->  repository (SQL)
                                  ^                  |
                                  |                  v
                             scheduler (定时/配额/任务生命周期)
```

- 依赖单向：`scheduler` 依赖 `jobs` 的类型（`Ticket`/`Result`/`Item`/`Outcome`/`Scheduled`），
  `jobs` 只依赖 `scheduler` 暴露的 `Scheduler` 接口，**不存在循环依赖**。
- 作业层持有取消上下文（每任务 `context.Context`）与并发配额，不绑定 HTTP 请求生命周期：
  手动执行用 `context.WithoutCancel(r.Context())` 派生独立上下文，请求结束后任务继续。
- **一次文件传输/网络等待绝不占用数据库写事务**：任务行的创建与终态提交是两个短事务，
  运行期间不持有事务；运行体只能通过 `Ticket.Report`（每文件一个小事务）落库。

### 7.2 `/svr/job` 合同对照表（逐条对应 `controller/jobController.py`）

| 方法 | 载荷 | 分支条件 | 返回 data | 缺省值 / 语义 |
|---|---|---|---|---|
| GET | `id` + `current` | 有 id 且有 current | 运行中任务的实时视图，无运行中则 `null` | `status` 可选 |
| GET | `id` (+`pageSize`,`pageNum`) | 有 id | 任务历史；带分页时 `{dataList,count}` | 按 `createTime desc`；计数器与 `fileStats` 回填 |
| GET | `taskId` (+`status`,`type`,`rapidUpload`,`pageSize`,`pageNum`) | 有 taskId | 任务明细 items | 过滤条件仅在字段存在时生效 |
| GET | `pageSize`,`pageNum`,`groupId` | 无 id/taskId | 作业列表；带分页时 `{dataList,count}` | `groupId` 取 `ungrouped`/数字/缺省全部 |
| POST | 字段集（见 7.4） | 无 `id` | 新建的作业行 | `enable`=1、`method`=0、`isCron`=0、`sourceMode`=0 |
| POST | 同上 + `id` | 有 `id` | 更新后的作业行 | 运行中拒绝（`job_running_cannot_edit`） |
| PUT | `action=retryFile`,`taskId`,`itemId` | action 分支优先 | `{id,count,notImplemented}` | 见 7.6 |
| PUT | `action=retryAll`,`taskId` | 同上 | 同上 | 见 7.6 |
| PUT | 无 `pause` 字段 | `pause` 缺失 | `{started,total}` | `id`→单作业；`groupId`→分组；都无→全部启用作业 |
| PUT | `pause=true` + `abort` | — | null | 中止运行中任务 |
| PUT | `pause=true` | — | null | `id`→单作业（仅手动作业拒绝）；`groupId`/无 id→批量 |
| PUT | `pause=false` | — | null | `id`→单作业；`groupId`/无 id→批量 |
| DELETE | `id` | — | null | 连带删除快照、任务与明细 |
| DELETE | `taskId` | — | null | 只删该任务的明细 |

分页语义（`sqlBase.fetchall_to_page`）：`pageNum` 与 `pageSize` 同时存在时
`offset=(pageNum-1)*pageSize` 且返回 `{dataList,count}`；否则返回数组。**空结果一律 `[]`，不是 `null`。**

`PUT` 的分支顺序与冻结代码一致：`action` → `pause is None` → `pause is True` → 其余（启用）。

### 7.3 `/svr/job/groups` 与 `/svr/job/links`

| 方法 | 路径 | 载荷 | 返回 |
|---|---|---|---|
| GET | /svr/job/groups | `includeJobs`（`1`/`true`） | `{groups,totalCount,ungroupedCount,(jobs)}` |
| POST | /svr/job/groups | `name` | `{id,name,sortOrder,createTime,jobCount:0}` |
| PUT | /svr/job/groups | 无 action → `rename`(`id`,`name`)；`assignJobs`(`groupId`,`jobIds`)；`setGroupJobs`(`id`,`jobIds`) | 分组行 / `{groupId,jobIds}` / `{groupId,added,removed}` |
| DELETE | /svr/job/groups | `id` | `{id,ungroupedJobs}` |
| GET | /svr/job/links | 无 | `{jobs,rules}` |
| GET | /svr/job/links | `id`,`page`（缺省 1） | `{count,rows}`，每页 20 条，`runTime desc,id desc` |
| POST | /svr/job/links | `source`,`targets[]`,`condition`(`finished`/`success`),`minutes` | 新链接 id |
| PUT | /svr/job/links | 同上 + `id` | 链接 id |
| DELETE | /svr/job/links | `action`=`clearAllLogs` / `clearLogs`(`id`) / `remove`(`id`) | null |

### 7.4 作业字段与校验

字段集：`srcPath`,`dstPath`（英文冒号分隔多个目标）,`alistId`,`method`,`sourceMode`,`interval`,`isCron`,
`year`,`month`,`day`,`week`,`day_of_week`,`hour`,`minute`,`second`,`start_date`,`end_date`,`exclude`,
`minFileSize`,`maxFileSize`,`groupId`,`remark`,`enable`,`useCacheT`,`scanIntervalT`,`useCacheS`,`scanIntervalS`。

校验（与 `jobService.cleanJobInput` 对齐）：

1. `isCron == 2`（仅手动）且 `enable != 1` → 强制 `enable = 1`（严格等于，字符串 `"2"` 不触发）。
2. 所有字符串 trim，空白转 `NULL`；`exclude` 按英文冒号切分后逐段 trim 再拼回。
3. `minFileSize`/`maxFileSize`：接受整数或纯数字字符串，拒绝布尔/负数/小数/超过 `MAX_SQLITE_INTEGER`。
4. `sourceMode`：只接受 0/1（布尔与 `"0"`/`"1"`）；`groupId` 必须为正整数或空。
5. 路径重叠：`srcPath` 与任一目标（以及目标之间）不得重叠；虚拟路径按 POSIX 归一化并 casefold。
6. `minFileSize > maxFileSize` → `file_size_range_invalid`。
7. 唯一约束 `(srcPath,dstPath,alistId)` → `same_exists`。
8. `groupId` 不存在 → `job_group_not_found`（`begin immediate` 事务内复查）。

启动时若触发器无法建立（`isCron=0` 无 `interval` → `interval_lost`；`isCron=1` 全空 → `cron_lost`），
新增作业会被**删除并报错**，与冻结 `jobClient.__init__` 的清理一致。

### 7.5 调度与并发语义

| 概念 | 冻结实现 | 本实现 |
|---|---|---|
| 单作业并发 | 每作业一把 `runLock`（`tryAcquireRun`） | `Registry.Admit` 每作业一个 `running` 标志 |
| 全局并发 | APScheduler 20 线程池（非硬配额） | `MaxConcurrentRuns`（缺省 8）硬配额，满则 `job_running` |
| 程序更新中 | `_updating` 时返回 `updating` | `BeginProgramUpdate` 同语义 |
| 暂停 | `scheduledJob.pause()` + `enable=0` | 触发器 `Paused` 且 `Next` 归零 + 持久化 `enable=0` |
| 继续 | `resume()` + `enable=1` | 重算 `Next` + 持久化 `enable=1` |
| 中止 | `currentJobTask.breakFlag = True` | `context.Cancel` → 终态 `7`（手动中止） |
| 超时 | 任务内 `checkTimeout()` | `context.WithTimeout(task_timeout 小时)` → 终态 `5` |
| 定时 | APScheduler interval/cron | 可注入时钟 + `Plan()`；interval 与显式 second/minute/hour cron |

任务终态决策：运行体 `error` → `6`（失败）；`ctx` 超时 → `5`；`ctx` 取消 → `7`（手动中止）；
否则全部 item 成功 → `2`，任一 item 未成功 → `3`（部分失败）。终态与 items、计数器在同一批短事务内提交。

重启恢复（`LoadRestore`）顺序与冻结 `initJob` 一致：清理无主行 → `status in (0,1)` 置 `4`（因重启而中止）→
`result='launching'` 的投递置 `failed/link_interrupted`（**绝不重放可能已启动的目标**）→ 重新装载每个作业
（持久化的 `enable=0` 保持暂停）。

### 7.6 文件级重试

`ClaimFileRetries` 忠实复刻冻结 SQL：只挑 `status=7`、`isPath=0`、`type in (0,1,2)`、`fileName != ''`
的 item，且 `coalesce(lastRetryStatus, run.status)` **不为 0/1/2**——从未重试过（NULL）视为可重试。
一次 claim 生成一个 `job_task(fileRetry=1)` 并把 item 的 `retryTaskId` 指过去；重复 claim 不会重复挑中。
运行体属后续切片：本切片 claim 后把该 run 标为 `6` 并返回 `not-implemented`，不会留下 `status=1` 的悬挂任务。

### 7.7 同步执行体接口（后续切片实现）

```go
// internal/jobs/runner.go
type SyncRunner interface {
    Run(ctx context.Context, ticket Ticket) (Result, error)
}

type Ticket struct {
    Job      repository.Job
    TaskID   int64
    Report   func(Item) error                 // 每个已投递文件一个小事务
    Snapshot func() (SnapshotIdentity, error) // 读源快照身份
    Identity SnapshotIdentity                 // 运行开始时的快照身份
    Now      func() int64
}

type Result struct {
    Items              []Item
    SourceScanComplete bool        // 源扫描是否完整（不完整不得推进快照）
    SourceEntries      []SourceEntry
    FullScan           bool        // 是否完整比对了目标（推进 fullScanTime）
    Moved              bool        // 移动模式（需逐文件复核）
}
```

契约：每个任务在自己的 goroutine 上调用一次；**不得占用数据库写事务**；`ctx` 取消后需尽快返回并把
已投递的 item 放进 `Result.Items`；返回 `error` 即任务失败（`6`）；不得自行写 job/task 行，
只能经 `Report`；引擎传输并发由运行体自行限流，作业级配额由本包负责。
缺省实现 `UnimplementedRunner` 返回 `ErrSyncNotImplemented`，任务落 `6` 并在 `errMsg` 写明。

**接入点**：`internal/jobs/runner_adapter.go` 是唯一的装配位置，目前是纯注释（不 import 尚不存在的包）。
W9 落地后在该文件里提供生产 `SyncRunner`，并在 `cmd/opensync` 的 `scheduler.Options{Runner: ...}` 传入即可，
作业域其余代码无需改动。

### 7.9 周期性调度循环

`scheduler.Loop` 每秒 tick 一次（`DefaultTickInterval`），由 `cmd/opensync` 在 `LoadRestore()` 之后启动：

```go
registry := scheduler.New(...)
registry.LoadRestore()                       // 重启恢复
loop := scheduler.NewLoop(scheduler.LoopOptions{Registry: registry, Interval: time.Second})
go loop.Run(loopCtx)                         // 定时触发 + 链接投递
```

**一轮 tick 做什么**（`Registry.Tick`）：取 `DueJobs`（按 job id 升序）→ 对每个到期作业**先推进触发器再尝试接纳**
→ 被接纳的作业在独立 goroutine 上跑 `StartRun`（受每作业单跑 + 全局配额约束）→ 最后 `DispatchDue` 处理链接投递。
tick 自身**从不等待**运行体，慢传输不会拖住下一次定时检查。

**同刻到期 + 配额语义（此处选定的语义）**：

1. 到期作业按 **job id 升序**处理，所以两个作业同一时刻到期时决策恒定可复现；
2. 每个到期作业的触发器**每次到期只推进一次**，无论是否被接纳——被配额拒绝或上一轮仍在跑的作业是
   **错过这次**，不是排队堆积（与「不重复建、不丢」一致）；
3. 配额内的作业**并发**执行（各自 goroutine），不是串行排队，因此不会互相拖慢。

**停机顺序**（`Loop.shutdown`）：停 ticker（不再接纳新触发）→ 以 `ErrShuttingDown` 取消运行上下文
并直接取消所有在途 run → 在 `ShutdownTimeout`（缺省 10s）内等待 `ActiveRuns` 归零。
`cmd/opensync` 在收到信号时先停调度器再停 HTTP，最后才关闭数据库；HTTP 启动失败的分支也走同一条停止路径
（`sync.Once` 保护，`go vet` 的 context 泄漏检查通过）。

**取消原因区分终态**（`context.Cause`）：

| 取消原因 | 终态 | errMsg |
|---|---|---|
| `ErrShuttingDown`（进程退出） | **4** 因重启而中止 | `scheduler_shutting_down` |
| `ErrAbortedByOperator`（界面中止） | **7** 手动中止 | `copy_interrupted` |
| 任务超时 | **5** | `task_timeout` |
| 运行体返回错误 | **6** | 错误文本 |

进程退出落 4 而不是 7，是因为这正是冻结版本崩溃/重启后 `initJob` 会修复的状态；下一次启动的
`LoadRestore` 依然会把它保持为 4 并清理无主行，**不会重放**已中止的任务。

### 7.10 试审三处静态缺陷的修复

外部试审在 `c7a8923e` 报的三条静态缺陷全部**成立**，已按最小修复处理，各配一条定向回归。

| # | 缺陷 | 根因 | 修法 | 用例 |
|---|---|---|---|---|
| 1 | 改了源路径也可能不重扫 | `sameValue` 用 `asInt(a)==asInt(b) \|\| text(a)==text(b)`，`asInt` 遇到非数字字符串返回 0，于是 `"/a"` 与 `"/b"` 都变 0 判等 | 仅当**两侧都是数字**时才整数比较，否则退回文本比较；文本渲染对数字统一成十进制形式 | `TestSourceSnapshotInvalidatedOnPathChange`、`TestSameValueRules` |
| 2 | 终态持久化失败仍报成功 | `commitOutcome` 的错误只写日志，调用方拿到 success | 把错误变成失败结果（`status=6`、`errMsg=commit_failed: ...`、`CommitErr` 非空）；同时**先写 items 再写终态**，写失败时任务保持 running，下次启动按 4 修复 | `TestCommitFailureIsNotReportedAsSuccess` |
| 3 | 同一 item 被写两遍 | `Report` 逐文件 insert，`commitOutcome` 又把 `Result.Items` 全量 insert 一遍 | 新增 `UpsertTaskItems`（按 `(taskId, srcPath, dstPath, fileName, type)` 先删后插，单事务），两条路径都改用它；保留「逐文件提交、崩溃最多丢一个文件」语义 | `TestReportedItemsAreNotDuplicated` |

修复前失败 / 修复后通过（同一批用例，仅回退三处缺陷逻辑）：

```
缺陷 1  before: --- FAIL: TestSourceSnapshotInvalidatedOnPathChange
                 regression_test.go:189: snapshot rows after a source change = 1, want 0
         before: --- FAIL: TestSameValueRules
                 samevalue_test.go:14: two different paths compared equal
缺陷 2  before: --- FAIL: TestCommitFailureIsNotReportedAsSuccess
                 regression_test.go:124: a run whose commit failed was reported as success
缺陷 3  before: --- FAIL: TestReportedItemsAreNotDuplicated
                 regression_test.go:50: job_task_item rows = 6, want 3
全部    after:  ok taosync/internal/scheduler   2.1s（4 个用例全过）
```

缺陷 2 的时序是修 3 时才暴露的：原先**先写终态再写 items**，所以在 items 写失败时数据库里已经是一条
`status=2` 的成功任务。顺序改成 items→终态后，「持久化失败」才不会留下一条骗人的成功记录。

回归范围：`go test ./internal/jobs/... ./internal/scheduler/... ./internal/repository/...`

### 7.8 本切片实跑证据

```
go build ./...          通过
go vet ./...            通过
go test ./internal/... -count=1
  ok taosync/internal/auth        ok taosync/internal/config
  ok taosync/internal/httpapi     ok taosync/internal/repository
  ok taosync/internal/scheduler   ok taosync/internal/settings
```

验收用例（`internal/scheduler/scheduler_test.go`、`usecase_test.go` 与 `internal/httpapi/job_contract_test.go`）：

1. **并发触发**：同一作业 8 个并发触发，只有被接纳的创建任务且无遗留 `status=1`；
   不同作业在配额 1 时第二个被拒为 `job_running`，配额无泄漏。
2. **重启恢复**：`status=0/1` 的任务变 `4`，无主任务被清理，暂停作业恢复后仍 `enable=0` 且无下次触发。
3. **部分失败**：3 个 item 中 1 失败 → 任务 `3`，计数器 `all=3/success=2/fail=1`；
   claim 只挑出失败项 `b`，二次 claim 返回 0。
4. **链接触发**：`success` 条件在成功时投递 2 条（due = 完成时刻 + 5 分钟），提前不触发、到期按序各执行一次；
   完成两次只投递一次；`success` 不因部分失败触发而 `finished` 会；自环与 A→B→A 均报 `link_cycle`；
   禁用的目标报 `link_target_disabled`，运行中的目标报 `skipped`；`launching` 遗留投递在重启后为
   `failed/link_interrupted` 且不重放。
5. **HTTP 合同**：方法/载荷/缺省值/分页/状态/code-data-msg 逐条断言（含 `[]` 而非 `null`、
   分页 `count`、禁用作业无法手动执行、重试不留悬挂任务、分组与链接的完整往返）。

---

## 4. 未完成清单（缺口）

所有未实现路径都返回 `code=500` + 明确原因，绝不返回成功。

1. **`jobClient` 同步执行体**：目录扫描、指纹比对、过滤器、空源保护、移动模式复核。
   接口已冻结（7.7），缺省实现明确报错；因此**定时与手动执行**都会落一条 `status=6` 的任务并带上原因
   （调度循环本身工作正常，缺的是被调用的同步体）。
2. **文件级重试的运行体**：claim 与终态已实现，实际重跑要等执行体。
3. `/svr/alist`、`/svr/storage`：引擎与存储挂载管理、目录浏览、云盘操作（W3）。
4. `/svr/notify` 新增/编辑/测试发送（W4）；`/svr/settings/update/*` 除 info 外全部动作。
5. `POST /svr/settings/update/online/install`：Android 专用，按 v0.2 退役。
6. 日志文件（`data/log/sys_*.log`）、日志保留清理、匿名统计上报、桌面壳页面。
7. `GET /svr/job?id=&current=` 的实时视图只报 `taskId` 与**已落库**的 items。**这是接口能力，不是实现取巧**：
   实时进度必须由 sync 层在传输过程中回调（每文件 `Ticket.Report` 落库后才会出现），
   接口与 `Ticket.Report` 已按此留好；本构建**不**轮询数据库假装实时，也不会把
   "当前没有已落库条目" 伪装成 0% 进度。sync 层实现后此接口无需改动即可给出真实进度。
8. ~~周期性调度循环尚未接到主循环~~ —— 已实现（见 7.9）。

---

## 5. 与冻结实现的有意偏离

1. **`data/config.ini` 不做插值**：冻结用默认 `BasicInterpolation` 的 ConfigParser，值里出现裸 `%`
   会**整份放弃配置**。Go 侧按字面读取；其余行为（大小写、`=`/`:`、续行、注释）保持一致。
2. **配置优先级**：冻结 `password = os.getenv('TAO_PASSWORD')` 无论是否设置都覆盖已有值，与任务书
   「先默认值、再 TAO_*、后 config.ini」不符。Go 按任务书实现：
   `TAO_PASSWORD` > `TAO_PASSWD` > `[tao] password` > 默认 `RANDOM`。
3. **`user_list` 不再进程内缓存**：冻结 `userMapper` 缓存用户行，Go 每次读库（行为等价）。
4. **登录失败计数随进程重启清空**：冻结同样是内存字典，行为一致。
5. **not-implemented 文案不写进 `locales/*.yaml`**：`locales/` 属冻结基线资产，文案内置在
   `internal/settings`，中英各一条；后续统一整理文案时可迁回 YAML。
6. **`GET /svr/settings/update` 的 `target` 由字符串改为对象**：冻结返回 `platform_target()`；
   当前 `supported=false`，前端不会据此启动更新，W4 落地时按真实载荷对齐。
7. **全局并发配额**：冻结靠 APScheduler 的 20 线程池间接限流；Go 用显式 `MaxConcurrentRuns`（缺省 8）
   并对超额触发返回 `job_running`。依据：任务书要求「并发配额生效」，而冻结的线程池排队会让
   「同一作业被连续触发」产生重复任务，与「不重复建、不丢」冲突；此处选「显式拒绝」一侧。
8. **`isCron` 的严格比较**：`isCron == 2` 严格等于，字符串 `"2"` 不触发仅手动作业规则——与 Python 一致，
   已用固定用例覆盖，避免宽松转换悄悄改变行为。
9. **cron 触发器子集**：只实现显式 `second`/`minute`/`hour`（+ 可选 `start_date`/`end_date`），
   即冻结 UI 写出的形态；其他 APScheduler 表达式一律报 `cron_lost` 而不是近似计算。
10. **`max_instances`/`coalesce`**：冻结投递串行 `coalesce=True`；Go 的 `DispatchDue` 用
    `claim`（`result is null → launching`）保证同一投递只执行一次，未复制 APScheduler 的合并参数。
11. **成功的空任务**：冻结把「无需同步」呈现为 `task_status[8]`（文案层）；Go 记 `status=2` 且
    `allNum=0`，由展示层决定文案，状态机不新增取值。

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

驱动版本固定为 `modernc.org/sqlite v1.63.0`（纯 Go，无 cgo），无需 cgo 即可覆盖 11 个平台目标。
