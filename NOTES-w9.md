# W9 交付说明：同步引擎（jobClient 的 Go 实现）

范围：新增 `internal/sync/**`（计划、比对、传输、缓存、重试项、持久化适配）与 `NOTES-w9.md`。`internal/jobs` 不存在，因此对外接口定义在 `internal/sync` 内，集成点见 §3。未改 `web/**`、`internal/storage|openlist|engine|httpapi|auth|config|settings`、`go.mod`。

冻结基线：`4c5c658b service/syncJob/jobClient.py`、`common/directoryCache.py`、`common/fileFingerprint.py`、`common/fileRetryReason.py`、`common/intervalGate.py`、`service/syncJob/fileRetry.py`。

## 1. 文件清单

| 文件 | 内容 |
|---|---|
| `errors.go` | 稳定失败码（`source_empty_protect`、`move_target_verify_failed` 等）与 JSON 化的 `retryReason`（冻结 `storedReason`/`renderReason`） |
| `hashes.go` | 整文件哈希归一化与比较规则（`contentHashes`/`contentHashesDiffer` + 可信度规则） |
| `filter.go` | 排除项匹配器（`PathSpec(GitWildMatchPattern)` 的 git 语义移植，`openlist.Matcher` 实现） |
| `entry.go` | 快照条目、`sourceEntryChanged`、`pathWithin` |
| `job.go` | 作业规格、根路径/相对路径工具、虚拟路径重叠校验、大小过滤 |
| `item.go` | `job_task_item` 记录与状态常量、进度汇总 |
| `list.go` | 目录列举：缓存读写、排除项、`useCache` 规则、失败记录 |
| `plan.go` | 全量比对（递归）与快照增量计划、空源保护、目标多余项删除 |
| `run.go` | 运行状态、并发配额、任务轮询、取消、进度、快照提交、任务状态 |
| `move.go` | 移动模式逐文件复核后删源、空目录清理 |
| `retry.go` | 单文件重试（含冻结的合法性校验） |
| `cache.go` / `cache_memory.go` | `DirectoryCache`（命中/失效/子树遗忘/云别名）与内存后端 |
| `store.go` | 持久化端口 `Store` 与内存实现 |
| `store_sqlite.go` | 基于 `repository.Store` 的 `Store`/`CacheStore` 实现（冻结表结构） |

## 2. 冻结语义对照表

| # | 冻结语义 | 冻结位置 | Go 位置 | 用例 |
|---|---|---|---|---|
| 1 | 首扫建计划、快照增量、周期全量复核 | `jobClient.sync` 924-965、`scanSourceTree` 980-993、`syncFromSourceSnapshot` 993-1072、`fullScanDue` 965-980 | `plan.go: plan` / `scanSourceTree` / `planFromSnapshot` / `fullScanDue` | `TestIncrementalRunDiffersAgainstSnapshot`、`TestPeriodicFullCompareRepairsTarget`、`TestFullCompareDueWhenNeverCompared` |
| 2 | 目录缓存命中与失效 | `common/directoryCache.py`（`read`/`record`/`change`/`cloudAliasPath`） | `cache.go: DirectoryCache.Read/Record/Change/AliasPath` | `TestDirectoryCacheHitAndExpiry`、`TestDirectoryCacheChangePatchesParent`、`TestDirectoryCacheAliasMapsSiblingMount` |
| 3 | `useCache` 开关 | `jobClient.listDir` 1210-1263 | `list.go: listDir`（源/目标各自开关 + 内置引擎强制关闭规则） | `TestSourceCacheHitOnSecondRun`（第二跑命中，全同步仍重扫源） |
| 4 | 仅可信同算法整文件哈希参与比较，缺失退化为大小 | `common/fileFingerprint.py`、`jobClient.syncWithHave` 1415-1426 | `hashes.go: compareHashesDiffer`、`plan.go: needCopy` | `TestHashesOnlyTrustWholeFileDigests`、`TestUntrustedEngineHashesDoNotForceCopy`、`TestTrustedHashesForceCopy` |
| 5 | 外部引擎哈希只参与源变化判断 | 架构 v0.2 “比对”一行 | `entry.go: sourceEntryChanged`（唯一使用指纹/外部哈希处） | `TestUntrustedEngineHashesDoNotForceCopy` |
| 6 | 源/目标过滤、排除项、目录与文件名匹配、大小过滤 | `jobClient.sync` 929-933、`listDir`、`isFileSizeAllowed` | `filter.go`、`job.go: FileSizeAllowed`、`list.go: matcherOf` | `TestExcludeMatchesGit`（242 行 git `check-ignore` 金标）、`TestExcludeParsing`、`TestExcludedSourceEntriesAreSkipped`、`TestSizeFilterSkipsFiles` |
| 7 | 目标排除项继续保留 | `syncWithHave` 1385-1408、`deleteTargetOnlyDir` 1317-1345 | `plan.go: removeExtras` / `removeTargetOnly` | `TestExcludedTargetEntriesSurviveFullSync` |
| 8 | 空源保护（记失败、不清目标） | `protectEmptySource` 1448-1455、`syncWithHave` 1385-1390 | `plan.go: protectEmptySource`、`planFromSnapshot` 的前置判断 | `TestEmptySourceKeepsTarget` |
| 9 | 文件级重试只重跑失败项 | `service/syncJob/fileRetry.py: retryFile`、`common/fileRetryReason.py` | `retry.go: Retry` / `retryFile` | `TestPartialFailureRecordsAndRetries`、`TestRetryRejections` |
| 10 | 并发配额由调用方传入、取消贯穿扫描与传输 | `CopyItem.checkAndGetStatus`、`runTransfers`、`_drainAfterBreak` | `run.go: execute` / `transfer` / `follow` / `abandon`、`Runner.Concurrency` | `TestConcurrencyQuota`、`TestCancelStopsTransfers` |
| 11 | 传输网络等待不占数据库写事务 | 架构 v0.2 “一次文件传输的网络等待不占用数据库写事务” | `store.go` 端口（逐条短语句）、`run.go: checkpoint`/`finish` | `TestNoStoreWriteWhileTransferInFlight` |
| 12 | 移动逐目标复核 + 复读源元数据，失败保留源 | `finalizeMove` 675-751、`verifyTargetCopies` 757-773、`freshFileDetail` 751-757 | `move.go: finalizeMove` / `verifyTargetCopies` / `freshFileDetail` | `TestMoveDeletesSourceAfterVerification`、`TestMoveKeepsSourceWhenTargetVerifyFails`、`TestMoveKeepsSourceWhenSourceChanged` |
| 13 | 大文件/分块边界互读 | `backupCipher`（crypt 包装层） | `run.go` 传输 + `storage` crypt | `TestCryptTargetRoundTrip`（2×64KiB+7 字节跨两个 64KiB 记录边界，回读逐字节相等） |
| 14 | 持久化落库形状 | `mapper/jobMapper`（`addJobTaskItemMany`、`replaceSourceSnapshot`、`checkpointSourceFile`、`saveFileRetryResult`） | `store_sqlite.go` | `TestSQLStoreRoundTrip`、`TestSQLCacheStore` |

## 3. 集成点（`internal/jobs` 尚不存在）

作业层要做的只有三件事：把 `job` 行映射成 `sync.Job`、把配额与取消上下文交给 `Runner`、把重试项按 id 交给 `Retry`。

```go
runner := &sync.Runner{
    Job: sync.Job{
        ID: jobRow.ID, SrcPath: jobRow.SrcPath, DstPaths: sync.Targets(jobRow.DstPath),
        Method: jobRow.Method, SourceMode: jobRow.SourceMode,
        UseCacheS: jobRow.UseCacheS, ScanIntervalS: time.Duration(jobRow.ScanIntervalS) * time.Second,
        UseCacheT: jobRow.UseCacheT, ScanIntervalT: time.Duration(jobRow.ScanIntervalT) * time.Second,
        Exclude: sync.ParseExclude(jobRow.Exclude), MinFileSize: jobRow.MinFileSize, MaxFileSize: jobRow.MaxFileSize,
        FullScanDays: 15,                              // server.source_full_scan_days；旧键 source_full_scan_hours/24
    },
    Client:      engineClient,                          // engine.Registry.Client(row) 的结果
    Store:       sync.NewSQLStore(repositoryStore),     // 或 sync.NewMemoryStore()
    Cache:       sync.NewDirectoryCache(sync.NewSQLStore(repositoryStore)),
    Concurrency: quota,                                 // 作业层持有的配额
    Timeout:     2 * time.Hour,                        // server.timeout 小时换算，0 表示不限制
}
result, err := runner.Run(ctx, taskID)                  // ctx 即作业层取消上下文
```

- 作业层负责 `job_task` 的创建与 `job_task_item` 的读回；`sync` 只写它记录到的行。
- 重试：作业层从 `job_task_item` 读出失败行（带 `retryReason`），`sync.Item` 需要 `ID`、`Type`、`SrcPath`/`DstPath`、`FileName`、`FileSize`，然后 `runner.Retry(ctx, taskID, items)`。`SaveRetryResult` 会写 `lastRetryStatus` / `lastRetryError` / `retryReason`。
- 文案：`sync.Error` 只带稳定码与参数，`ErrMsg` 落库的是渲染后的文本；本地化由调用方按码查表（与冻结 `FileRetryError` 的 key/args 约定一致）。
- 调度（APScheduler 等价物）、链接触发、通知、统计不在本切片。

## 4. 自测记录（实跑）

```sh
go build ./... && go vet ./...            # 均通过
go test ./internal/sync/... -count=1      # ok, 29 个用例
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

（该演示脚本是临时的 `zz_demo_test.go`，跑完即删，数字来自上面这条命令的真实输出。）

排除项金标：`internal/sync/testdata/exclude-golden.txt` 由 `git check-ignore --no-index` 在临时仓库内按 11 组模式 × 22 条路径生成 242 行，`TestExcludeMatchesGit` 全量比对通过；生成脚本保留在 `testdata/gen-golden.sh`。

## 5. 与冻结实现的有意差异

1. **`source_listing` 严格扫描**：冻结把同步扫描中的不可读条目升级为 `FileRetryError('local_scan_incomplete')`；W4 的 `LocalDriver.List` 是浏览器语义（跳过不可读条目），本切片不能改驱动。Go 侧的做法是：源扫描一律 `strict` 记录、规划期从不使用宽松缓存行（`listDir` 的 strict 参数与全同步强制关缓存），但“本地目录里某条目被跳过”这一事实无法从现有驱动接口得知。属已知缺口，需驱动增加严格模式后补齐。
2. **`rapidUpload` 标记**：`openlist.Task` 没有该字段，记录恒为 0；冻结从任务信息里回填。要恢复需在 engine 的 Task 上补该字段。
3. **`copyHook`/`delHook` 回调**：冻结通过回调让调用方即时收到每一条记录；Go 侧改为 `Item` 记录 + `run.Progress()` 快照，由作业层在需要时读取。通知/链接触发在作业层，不在本包。
4. **超时与状态阶梯**：`task_timeout_abort`、`copy_interrupted`、源根失败→任务失败、全部目标根失败→任务失败、部分失败→3 均已移植（`run.go: statusLocked`），但调度器侧的超时投递（APScheduler）不在本切片。
5. **目标根恢复**：冻结在目标根无法列出时尝试 `mkdir` 再列；Go 相同（`recoverTargetRoot`），但只在“非根目录失败”时才静默返回，避免把一次网络抖动升级为整任务失败——与冻结 `if not isTargetRoot: return` 一致。
6. **云别名（`alias_path`）**：`DirectoryCache.AliasPath` 已实现并通过用例，但同步主流程暂未调用它（需要 crypt 视图 ↔ backing 子树的保守映射表，属跨挂载视图问题）；当前只在缓存层可用。
7. **任务计数落库**：`job_task.taskNum` 只写 `num` 部分（wait/running/success/fail/other），冻结写的是完整 `getCurrent()` JSON 的子集，前端按 `num` 读取不受影响。
8. **重试字段**：只写 `lastRetryStatus` / `lastRetryError` / `retryReason`，没有写 `retryTaskId` / `lastRetryReason`（冻结用于把重试聚合到同一任务行，属作业层聚合逻辑）。

## 6. 已知未覆盖边界

- **真实 OpenList 远端**：sync 侧用的是内置引擎（local/crypt）与一个只注入哈希的替身。`taskInfo` 404 抖动重试、`rapidUpload`、外部引擎分页等分支由 W4 的客户端用例覆盖，sync 层未再做协议级录制。
- **SMB / FTP / SFTP / 阿里云盘挂载**：未在 sync 用例中跑（驱动正确性属 W4）；sync 只依赖 `engine.Client` 契约。
- **crypt 目录名加密**（`encryptDirNames=true`）与跨挂载别名映射未在 sync 用例中跑。
- **任务超时**：`Runner.Timeout` 与 `statusLocked` 已实现，但没有专门用例触发超时（会依赖时钟，容易抖动）；取消路径有真实用例。
- **多目标部分成功**：`TestPartialFailureRecordsAndRetries` 是单目标；多目标“部分目标成功不推进快照”由 `_allOperationsSuccessful` 等价逻辑（`finish` 里 `status == TaskSuccess` 且源扫描完整）保证，未单独造用例。
