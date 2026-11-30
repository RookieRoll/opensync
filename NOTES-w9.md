# W9 交付说明：同步引擎（jobClient 的 Go 实现）

范围：新增 `internal/sync/**`（计划、比对、传输、缓存、重试项、目录缓存持久化）与 `NOTES-w9.md`。`internal/jobs` 不在本分支，因此对外入口按 ts-go-core 已冻结的 `jobs.SyncRunner` 缝（c7a8923，NOTES-w1.md 7.7）设计成可直接适配的形状，见 §3。未改 `web/**`、`internal/storage|openlist|engine|httpapi|auth|config|settings`、`go.mod`。

冻结基线：`4c5c658b service/syncJob/jobClient.py`、`common/directoryCache.py`、`common/fileFingerprint.py`、`common/fileRetryReason.py`、`common/intervalGate.py`、`service/syncJob/fileRetry.py`。

## 1. 文件清单

| 文件 | 内容 |
|---|---|
| `errors.go` | 稳定失败码（`source_empty_protect`、`move_target_verify_failed` 等）与 JSON 化原因（冻结 `storedReason`） |
| `hashes.go` | 整文件哈希归一化与比较规则（`contentHashes`/`contentHashesDiffer` + 可信度规则） |
| `filter.go` | 排除项匹配器（`PathSpec(GitWildMatchPattern)` 的 git 语义移植，`openlist.Matcher` 实现） |
| `entry.go` | 快照条目、`sourceEntryChanged`、`pathWithin` |
| `job.go` | 作业规格、根路径/相对路径工具、虚拟路径重叠校验、大小过滤 |
| `item.go` | `job_task_item` 记录形状与状态常量、进度汇总 |
| `list.go` | 目录列举：缓存读写、排除项、`useCache` 规则、失败记录 |
| `plan.go` | 全量比对（递归）与快照增量计划、空源保护、目标多余项删除 |
| `run.go` | 运行入口 `Run(ctx, Task)`、并发配额、任务轮询、取消、进度、结果装配 |
| `move.go` | 移动模式逐文件复核后删源、空目录清理 |
| `retry.go` | 单文件重试 `Retry(ctx, Task, items)`（含冻结的合法性校验） |
| `cache.go` / `cache_memory.go` | `DirectoryCache`（命中/失效/子树遗忘/云别名）与内存后端 |
| `cache_sqlite.go` | `SQLCacheStore`：`storage_directory_cache` / `storage_mount` 上的读写 |

本包**不写任何任务行**：没有 `job_task`、`job_task_item`、`job_source_snapshot` 的 writer。运行期间唯一的一次写是通过 `Task.Report` 交回调用方的一条已完成记录；源快照由调用方用 `Result.SourceEntries` 在扫描完整且成功时提交。

## 2. 冻结语义对照表

| # | 冻结语义 | 冻结位置 | Go 位置 | 用例 |
|---|---|---|---|---|
| 1 | 首扫建计划、快照增量、周期全量复核 | `jobClient.sync` 924-965、`scanSourceTree` 980-993、`syncFromSourceSnapshot` 993-1072、`fullScanDue` 965-980 | `plan.go: plan` / `scanSourceTree` / `planFromSnapshot` / `fullScanDue` | `TestIncrementalRunDiffersAgainstSnapshot`、`TestPeriodicFullCompareRepairsTarget`、`TestFullCompareDueWhenNeverCompared` |
| 2 | 目录缓存命中与失效 | `common/directoryCache.py` | `cache.go: DirectoryCache.Read/Record/Change/AliasPath` | `TestDirectoryCacheHitAndExpiry`、`TestDirectoryCacheChangePatchesParent`、`TestDirectoryCacheAliasMapsSiblingMount`、`TestSQLCacheStore` |
| 3 | `useCache` 开关 | `jobClient.listDir` 1210-1263 | `list.go: listDir`（源/目标各自开关 + 内置引擎强制关闭规则） | `TestSourceCacheHitOnSecondRun` |
| 4 | 仅可信同算法整文件哈希参与比较，缺失退化为大小 | `common/fileFingerprint.py`、`syncWithHave` 1415-1426 | `hashes.go: compareHashesDiffer`、`plan.go: needCopy` | `TestHashesOnlyTrustWholeFileDigests`、`TestUntrustedEngineHashesDoNotForceCopy`、`TestTrustedHashesForceCopy` |
| 5 | 外部引擎哈希只参与源变化判断 | 架构 v0.2 “比对”一行 | `entry.go: sourceEntryChanged`（唯一使用指纹/外部哈希处） | `TestUntrustedEngineHashesDoNotForceCopy` |
| 6 | 源/目标过滤、排除项、目录与文件名匹配、大小过滤 | `jobClient.sync` 929-933、`listDir`、`isFileSizeAllowed` | `filter.go`、`job.go: FileSizeAllowed`、`list.go: matcherOf` | `TestExcludeMatchesGit`（242 行 git `check-ignore` 金标）、`TestExcludeParsing`、`TestExcludedSourceEntriesAreSkipped`、`TestSizeFilterSkipsFiles` |
| 7 | 目标排除项继续保留 | `syncWithHave` 1385-1408、`deleteTargetOnlyDir` 1317-1345 | `plan.go: removeExtras` / `removeTargetOnly` | `TestExcludedTargetEntriesSurviveFullSync` |
| 8 | 空源保护（记失败、不清目标） | `protectEmptySource` 1448-1455、`syncWithHave` 1385-1390 | `plan.go: protectEmptySource`、`planFromSnapshot` 前置判断 | `TestEmptySourceKeepsTarget` |
| 9 | 文件级重试只重跑失败项 | `service/syncJob/fileRetry.py: retryFile`、`common/fileRetryReason.py` | `retry.go: Retry` / `retryFile` | `TestPartialFailureRecordsAndRetries`、`TestRetryRejections` |
| 10 | 并发配额由调用方传入、取消贯穿扫描与传输 | `CopyItem.checkAndGetStatus`、`runTransfers`、`_drainAfterBreak` | `run.go: execute` / `transfer` / `follow` / `abandon`、`Task.Concurrency` | `TestConcurrencyQuota`、`TestCancelStopsTransfers` |
| 11 | 传输网络等待不占数据库写事务 | 架构 v0.2 同一条 | `run.go: record` → `Task.Report`（每次一次短写，传输结束后） | `TestNoStoreWriteWhileTransferInFlight` |
| 12 | 移动逐目标复核 + 复读源元数据，失败保留源 | `finalizeMove` 675-751、`verifyTargetCopies` 757-773、`freshFileDetail` 751-757 | `move.go: finalizeMove` / `verifyTargetCopies` / `freshFileDetail` | `TestMoveDeletesSourceAfterVerification`、`TestMoveKeepsSourceWhenTargetVerifyFails`、`TestMoveKeepsSourceWhenSourceChanged` |
| 13 | 大文件/分块边界互读 | `backupCipher`（crypt 包装层） | `run.go` 传输 + `storage` crypt | `TestCryptTargetRoundTrip`（2×64KiB+7 字节跨两个 64KiB 记录边界，回读逐字节相等）、`TestCryptSyncRoundTripWithLongName`（local→crypt 往返：短名 `tsb-1-` 内联、长名 `tsb-2-` + `tsb-n-` 旁记录，回读逐字节相同，第二跑 0 次传输） |
| 14 | 目录缓存落库形状 | `common/directoryCache.py` 的 `SCHEMA` | `cache_sqlite.go` | `TestSQLCacheStore` |
| 15 | 目录列举不完整时不得当作删除（W8 分页 bug 的同源防御） | 空源保护的反向延伸，见 §5.8 | `plan.go: incompleteSource` / `shortListing` / `planFromSnapshot` | `TestTruncatedSourceListingDoesNotDeleteTarget`（全量 + 增量两段） |
| 16 | 移动遇到已存在的目标同名即拒绝，源保留 | `finalizeMove`/`copyFile` 走引擎 `check_name_mode=refuse`（W8 已对齐驱动） | `plan.go: compare` 的移动分支、`retry.go` 的重试前置检查 | `TestMoveRefusesExistingTargetName`（含重试仍失败） |
| 17 | 任务超时中止并保留已完成项 | `taskTimeoutSeconds` 89-98、`checkTimeout` 527-536、`updateTaskStatus` 1510-1536 | `run.go: stoppedLocked` / `statusLocked`（`TaskTimeout`） | `TestTaskTimeoutStopsRunAndKeepsFinishedFiles` |

## 3. 集成方如何调用（对齐 `jobs.SyncRunner`）

`internal/sync` 不 import `internal/jobs`（依赖方向：作业用例 → 比对与传输）。W7 的适配函数把 `jobs.Ticket` 摊平成 `sync.Task`，再把 `sync.Result` 摊回 `jobs.Result`：

```go
func (a adapter) Run(ctx context.Context, ticket jobs.Ticket) (jobs.Result, error) {
    runner := &sync.Runner{
        Job: sync.Job{
            ID: ticket.Job.ID, SrcPath: ticket.Job.SrcPath, DstPaths: sync.Targets(ticket.Job.DstPath),
            Method: int(ticket.Job.Method), SourceMode: ticket.Job.SourceMode,
            UseCacheS: ticket.Job.UseCacheS != 0, ScanIntervalS: time.Duration(ticket.Job.ScanIntervalS) * time.Second,
            UseCacheT: ticket.Job.UseCacheT != 0, ScanIntervalT: time.Duration(ticket.Job.ScanIntervalT) * time.Second,
            Exclude: sync.ParseExclude(deref(ticket.Job.Exclude)),
            MinFileSize: ticket.Job.MinFileSize, MaxFileSize: ticket.Job.MaxFileSize,
            FullScanDays: fullScanDays(cfg),      // server.source_full_scan_days，旧键 source_full_scan_hours/24
        },
        Client: engineClient,                     // engine.Registry.Client(row)
        Cache:  sync.NewDirectoryCache(sync.NewSQLCacheStore(repositoryStore)),
    }
    task := sync.Task{
        TaskID:      ticket.TaskID,
        Concurrency: quota,                       // 调用方配额；<=0 时本包按 1 处理
        Timeout:     timeout(cfg),                // server.timeout 小时换算，0 表示不限制
        Now:         func() time.Time { return time.Unix(ticket.Now(), 0) },
        Report:      func(item sync.Item) error { return jobs.ReportItem(ticket, item) },
        Snapshot:    func() (sync.Snapshot, error) { return loadSnapshot(ticket) },
    }
    result, err := runner.Run(ctx, task)
    return jobs.Result{Items: convert(result.Items), SourceScanComplete: result.SourceScanComplete,
        SourceEntries: convertEntries(result.SourceEntries), FullScan: result.FullScan,
        Moved: result.Moved}, err
}

// 重试：作业层把失败行读出来交给本包，结果记录带原行 id。
result, err := runner.Retry(ctx, task, failedItems)   // failedItems[].ID = job_task_item.id
```

- **输入**：`sync.Job`（来自 job 行）与 `sync.Task`（任务 id、配额、超时、时钟、`Report`、`Snapshot`）。
- **返回**：`sync.Result{TaskID, Status, Counts, Items, SourceScanComplete, SourceEntries, FullScan, Moved}`。`Status` 已按冻结阶梯算好（成功 2 / 部分 3 / 超时 5 / 失败 6 / 中止 7）；`SourceEntries` 只在成功且源扫描完整时非空，移动模式下已剔除被移走的文件；`FullScan` 为真时调用方推进 `fullScanTime`。
- **取消**：传入的 `ctx` 即取消上下文；取消后本包取消引擎任务、等在飞任务收尾，把未开始项记为 4/`copy_interrupted`，不留半写目标文件。
- **进度**：每次 `Report` 一条已完成记录；`Result.Counts` 是冻结 `getCurrent()` 的 num/size 汇总，`sync.Count(items)` 可对任意记录集重算。
- **重试**：`Retry` 只处理传入的行，产出的记录 `ID` 即被重试的 `job_task_item.id`，调用方据此写 `lastRetryStatus`/`retryReason`。
- 调度、链接触发、通知、统计不在本切片。

## 4. 自测记录（实跑）

```sh
go build ./... && go vet ./...            # 均通过
go test ./internal/sync/... -count=1      # ok，33 个用例
```

真实本地目录 + 临时目录端到端（内置引擎 → local/crypt 驱动 → StreamTransfer，全部真实文件 I/O）：

```
DEMO plain: status=2 copies=3 deletes=1 targetFiles=3 targetBytes=1030
DEMO empty-source: status=6 codes=[source_empty_protect] keptFiles=1 keptBytes=4
DEMO partial: status=3 failed=[bad.txt] delivered=1
DEMO retry: status=2 copied=1 targetFiles=2 targetBytes=6
DEMO interrupt: status=3 filesAfterInterrupt=0 bytes=0
DEMO resume: status=2 targetFiles=6 targetBytes=12288
DEMO move: status=2 sourceKept=false copied=1
DEMO crypt: status=2 plainBytes=131079 cipherFiles=2 cipherBytes=131217 readBack=131079 equal=true
DEMO cache: listCallsFirstRun=2 afterSecondRun=2 hit=true
```

（该演示是临时的 `zz_demo_test.go`，跑完即删；数字来自上面这条命令的真实输出。）

收尾两项（`go test ./internal/sync/ -run ... -v`）：

```
TestTaskTimeoutStopsRunAndKeepsFinishedFiles   PASS  0.30s
TestCryptSyncRoundTripWithLongName             PASS  2.34s
  cipher root entries: [docs tsb-1-nbtljqyf7e4nfnocav3x4kqx74ree7kzfd3vcmw4 tsb-2-aced7554...4152c3 tsb-n-aced7554...4152c3]
  plaintext view: [docs nnn…n.txt notes.txt]
  read back /notes.txt: 18 bytes, identical
  read back /nnnn….txt (154 字节名): 3001 bytes, identical
  read back /docs/readme.md: 13 bytes, identical
  第二跑：status=2，copies=0（未重复传输）
```

crypt 侧没有发现 sync 层的路径/命名缺陷，也没有改 `internal/storage/crypt*`：短名内联加密、长名（>139 字节明文）转 `tsb-2-<digest>` 数据文件 + `tsb-n-<digest>` 旁记录、`encryptDirNames=false` 时目录名保持明文，都与 W4 驱动一致；第二跑靠“同名 + 同大小”判定无变化（crypt 视图不提供整文件哈希，按 §2.4 的规则退化为大小比较）。

排除项金标：`internal/sync/testdata/exclude-golden.txt` 由 `git check-ignore --no-index` 在临时仓库内按 11 组模式 × 22 条路径生成 242 行，`TestExcludeMatchesGit` 全量比对通过；生成脚本保留在 `testdata/gen-golden.sh`。

## 5. 与冻结实现的有意差异

1. **不写任务行**：按 `jobs.SyncRunner` 的合同，本包不写 `job_task`/`job_task_item`/`job_source_snapshot`，只 `Report` 一条已完成记录并返回 `Result`；冻结在 `JobTask` 内部直接调 `jobMapper`。
2. **`source_listing` 严格扫描**：冻结把同步扫描里的不可读条目升级为 `FileRetryError('local_scan_incomplete')`；W4 的 `LocalDriver.List` 是浏览器语义（跳过不可读条目），本切片不能改驱动。Go 侧的做法是：源扫描一律 `strict` 记录、规划期从不使用宽松缓存行、全同步强制关源缓存；但“本地目录里某条目被跳过”这一事实无法从现有驱动接口得知。属已知缺口，需驱动增加严格模式后补齐。
3. **`rapidUpload` 标记**：`openlist.Task` 没有该字段，记录恒为 0；冻结从任务信息里回填。要恢复需在 engine 的 Task 上补该字段。
4. **`copyHook`/`delHook` 回调**：冻结通过回调让调用方即时收到每条记录；Go 侧改为 `Report` 逐条交回 + `Result.Items` 汇总，通知/链接触发仍在作业层。
5. **超时与状态阶梯**：`task_timeout_abort`、`copy_interrupted`、源根失败→任务失败、全部目标根失败→任务失败、部分失败→3 均已移植（`run.go: statusLocked`）；调度器侧的超时投递（APScheduler 等价物）不在本切片。
6. **云别名（`alias_path`）**：`DirectoryCache.AliasPath` 已实现并通过用例，但同步主流程暂未调用（需要 crypt 视图 ↔ backing 子树的保守映射表，属跨挂载视图问题）；当前只在缓存层可用。
7. **按文件推进快照**：冻结在每交付一个文件后 `checkpointSourceFile`；Go 侧由调用方在成功且扫描完整时用 `Result.SourceEntries` 整体提交一次。语义相同（部分成功不推进），写次数更少。
8. **移动遇到已存在目标名**：冻结的移动路径是“拒绝”而不是“覆盖”，而且**不比较内容**——目标同名即使字节相同也记失败并保留源（`move_target_exists`）；重试同样前置检查，用户不清掉目标就会一直失败。这样行为不再依赖驱动是否支持覆盖，与 W8 对齐 `check_name_mode=refuse` 的改动一致。
9. **列举完整性防御**：目录列表可能被截断（远端不返回 total 时只读一页，W8 刚修的那类 bug）。全同步与增量两条路径都先与已提交的源视图比对：某目录列出的条目为空、或不到记录数的一半，就按 `source_listing_incomplete` 记失败、跳过该目录的删除与复制，目标一个字节都不删（`plan.go: shortListing`）。代价是一次合法的大批量源删除会先表现为一次失败，直到源视图刷新；这是“宁可不删”的方向。空源保护（`source_empty_protect`）继续独立生效。

## 6. 已知未覆盖边界

- **真实 OpenList 远端**：sync 侧用内置引擎（local/crypt）与一个只注入哈希的替身。`taskInfo` 404 抖动重试、`rapidUpload`、外部引擎分页等分支由 W4 的客户端用例覆盖，sync 层未再做协议级录制。
- **SMB / FTP / SFTP / 阿里云盘挂载**：未在 sync 用例中跑（驱动正确性属 W4）；sync 只依赖 `engine.Client` 契约。
- **crypt 目录名加密**（`encryptDirNames=true`）与跨挂载别名映射未在 sync 用例中跑。
- **任务超时**：已有专门用例 `TestTaskTimeoutStopsRunAndKeepsFinishedFiles`（注入 250ms 超时 + 一个卡在 running 的引擎任务）：结果为超时 5、已完成文件保留、卡住项记为已取消而非成功、Report 与 Result 一致、目标端没有截断文件。真实时钟下的极端抖动仍未覆盖。
- **多目标部分成功**：`TestPartialFailureRecordsAndRetries` 是单目标；多目标“部分目标成功不推进快照”由 `Result.Status == TaskSuccess` 且源扫描完整这一门控保证，未单独造用例。
- **首次运行没有已提交视图**：列举完整性防御只能对照快照，全新作业的首次扫描无法判断列表是否被截断；这条依赖 W8 在客户端侧修好的分页退出条件（`len(entries)==0 || (total!=nil && received==*total)`），sync 层不重复实现。
- **缓存行与列举完整性**：完整性判断用已提交的源视图，不用 `storage_directory_cache` 的条目数；缓存过期/被外部修改时两者可能不同，取更保守的快照。
