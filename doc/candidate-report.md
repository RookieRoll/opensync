# 候选报告：`ts-candidate`

当前主工作树的迁移和上游适配记录见第 9 节。第 1 至 8 节保留各候选版本在当时的检查结果。

## 1. 候选与来源

| 项 | 值 |
|---|---|
| 分支 | `jusda-cd-d-qinhao/ts-candidate` |
| 候选 SHA | `fa0b3799c94083bf207610aa5d51a61fb32faa16` |
| 版本串（`version.txt` 首行） | `v0.5.3-dev-test-build6` |
| 切片状态 | 十个切片全部合入，工作区无未提交的代码改动 |

### 1.1 各切片来源 SHA

合并提交是第二父（切片 tip），表内按合入顺序列出；"增量/终版"是同一切片的后继提交，最终以"终版"为准。

| 切片 | 合并提交 | 切片来源 SHA |
|---|---|---|
| go-core（W1 骨干） | `3a39cd1` | `42789b2` |
| storage（W4 驱动） | `d12f2db` | `1d061d7` |
| go-api（W3） | `583c3a6` | `c42d47e` |
| react-web（W2） | `6300d47` | `33d3d5a` |
| retire-build（W5） | `e94de2f` | `0d9505e` |
| 作业域与调度器（W1） | `e62dcb8` | `c7a8923` |
| release-tools（W6，含 split） | `f370b6d` | `f354604` |
| go-api 增量（W3） | `2b2b2b9` | `40c7bfd` |
| retire-build 增量（W5） | `bee7040` | `61c469e` |
| sync-engine 快照（W9，已被取代） | `b57efe5` | `fec25ad` |
| release-tools 增量（W6） | `40075cf` | `e7699bb` |
| sync-engine（W9） | `fd952d3` | `228b826` |
| controllers（W8） | `e367845` | `4a6fcc4` |
| 作业域终版（W1） | `5fc6c37` | `1183903` |
| sync-engine 终版（W9） | `17dc55a` | `81ce3f9` |
| controllers 终版（W8） | `a88081b` | `eef1338` |
| release-tools 终版（W6） | `9084b33` | `6fb943d` |
| drop-trust（W10） | `d08e959` | `1a6a763` |
| drop-trust 增量（W10） | `1237b77` | `ca5a86d` |
| drop-trust 终版（W10） | `f82f2a7` | `928748b` |
| W8 flake 修复 | `60b2c66` | `51e0323` |
| W10 启动修复 | `fa0b379`（候选 HEAD） | `08a8532` |

### 1.2 树内三处修复

1. **386 常量**：`reason.go` 用 `var _ int64 = ...` 保持常量类型，386 目标不再溢出。
2. **seal 篡改用例确定性化**：`51e0323` 把概率型篡改改成确定性的内部字符替换，去掉 flake。
3. **缺元数据时按冻结返回空清单**：`08a8532`（`assets.go` 及两个用例），未发布元数据不再阻塞首次启动。

## 2. 清单 A：仍 not-implemented 的端点（2 类 / 14 处）

真·未实现端点：**0 条**。冻结路由的 GET/POST/PUT/DELETE 均已接线，剩余只有下面两种情况。

| # | 端点 | 现状 |
|---|---|---|
| A1 | `POST /svr/settings/update/online/install` | `internal/httpapi/handler_notimpl.go` 里**唯一剩余路由**，v0.2 已退役的 Android 安装，返回 `update_unsupported`（本部署不支持可执行更新），不是静默成功。同一文案也用于 `handler_update.go` 的安装分支与 `internal/programupdate`。 |
| A2 | 13 条路由 × 未定义方法 | 各 handler 方法 `switch` 的兜底分支（共 14 处 `NotImplemented(...)`）：`/svr/noAuth/login`、`/svr/user`、`/svr/settings`、`/svr/settings/api-key`、`/svr/language`、`/svr/settings/https`、`/svr/alist`、`/svr/storage`、`/svr/job`、`/svr/job/groups`、`/svr/job/links`、`/svr/notify`、`/svr/settings/update/online`。只对 PATCH/HEAD 之类未定义方法生效；`cmd/opensync` 总是注入 HTTPS 控制器，`s.https == nil` 的那一处分支只在测试构造下可达。 |

## 3. 清单 B：已知未覆盖项（13 条）

来源：`NOTES-w8.md`「未完成 / 未覆盖」+ `NOTES-w9.md` §6。

| # | 项 | 状态 |
|---|---|---|
| B1 | alist mkdir 重名守卫 | 已闭环（发现 → 修 `TrimSuffix(entry.Path,"/")` → `TestAlistMkdir` 四断言） |
| B2 | aliyunAuthStart / aliyunAuthPoll | 已补 6 用例，实现与断言一致，无偏离 |
| B3 | openlist 分页退出条件（无 total 时只读一页，可能误删目标端文件） | 已闭环（`len(entries)==0 \|\| (total!=nil && received==*total)`，四条用例） |
| B4 | 云盘文件操作（listID marker 死循环、Rename 缺 `check_name_mode`、Move 改"拒绝"语义） | 已闭环（`aliyun_ops_test.go` + `cloudfile_test.go`） |
| B5 | `smbShares`、`aliyunBrowse`/`aliyunMkdir` 无自动化用例 | **仍开放** |
| B6 | `/svr/job` 曾是 not-implemented | 已被 W1 合入关闭（现全方法实现） |
| B7 | 真实 OpenList 远端协议级录制（taskInfo 404 抖动重试、rapidUpload、外部引擎分页） | **开放**，仅 W4 客户端用例覆盖 |
| B8 | SMB / FTP / SFTP / 阿里云盘挂载未在 sync 用例中跑 | **开放**（驱动正确性属 W4） |
| B9 | `crypt` 目录名加密（`encryptDirNames=true`）与跨挂载别名映射未在 sync 用例中跑 | **开放** |
| B10 | 真实时钟下的极端超时抖动 | **部分覆盖**（`TestTaskTimeoutStopsRunAndKeepsFinishedFiles` 注入 250ms） |
| B11 | 多目标"部分目标成功不推进快照"无单独用例 | **开放**，由 `Result.Status == TaskSuccess` + 源扫描完整门控保证 |
| B12 | 首次运行没有已提交视图，无法判断列举是否被截断 | **设计性缺口**，依赖 W8 客户端分页修复 |
| B13 | 完整性判断用已提交快照而非 `storage_directory_cache` 条目数，缓存过期时两者可能不同 | **设计取舍**（取更保守的快照） |

其它切片转交（不计入上面 13 条，仅记录）：`publish-r2.py`、`release-checksums.py`、
`controller/updateController`、`service/system/programUpdate.py` 仍 `import apiServer.trust_manifest`（Python 基线，Go 端 `internal/releasemeta` 不接管）；`apiServer/index.html`、`apiServer/test_trust.py` 按要求保留作参照（见 `NOTES-w10.md` §10）。

## 4. 清单 C：与冻结实现的有意偏离（原始 57 条，去重后 55 条）

逐条正文在各切片 NOTES 的对应小节，这里只做汇总；每条都是有意的、有依据的取舍，不是遗漏。

| 来源 | 条数 | 要点 |
|---|---:|---|
| `NOTES-w1.md` §5 | 11 | `data/config.ini` 不插值；配置优先级（`TAO_PASSW*` 环境变量）；`user_list` 不再进程内缓存；登录失败计数随重启清空；not-implemented 文案不进 `locales/*.yaml`；`GET /svr/settings/update` 的 `target` 改为 `{os,arch}`；全局并发配额取代 APScheduler 线程池；`isCron` 严格等于；cron 触发器只实现显式子集；`max_instances`/`coalesce`；成功空任务的呈现 |
| `NOTES-w2.md` | 3 | 图表实现（不再用 echarts）；登录回跳用 `redirect` 查询参数；`#/home/task` 无 jobId 时给作业选择 |
| `NOTES-w3.md` §7 | 10 | 无未实现端点；非授权端点错误体为纯文本（冻结是 Tornado HTML）；授权类异常路径；建会话 QR 上游请求同步；`refresh_token` 8192 按字节；`/logo.ico` 固定 `image/x-icon`；QR 用 `skip2/go-qrcode` 替代 `qrcode`+Pillow；`-race` 记录；`go.mod` directive 与 sqlite 版本；未改 Dockerfile/`.github` |
| `NOTES-w4.md` §7 | 7 | 本地 `created_at` 未填；ftp/smb 指纹口径；阿里云剩余差异（`auth_service_url` 等）；SMB 容器用例本机未跑；crypt 无原生 rename/move；SFTP 未配置即 TOFU；FTP 无 range 读 |
| `NOTES-w5.md` §11.4 | 3 | 不复刻 `--shuffle-seed` 的真打乱；每包一个临时目录；位置参数只接受 `test`/`tests` |
| `NOTES-w6.md` §2 | 7 | entries 行序；`downloadSources.labels` 键序；r2 保护当前版本；r2 镜像语义；r2 重试；`bench` 输出；`split --probe` 三值语义（另：绝不凭空写 r2） |
| `NOTES-w7.md` §5.3 | 2 | 跨切片复述（与 W1 `target` 对象、W3 错误体两条重复，汇总时去重） |
| `NOTES-w9.md` §5 | 9 | 不写任务行；`source_listing` 严格扫描；`rapidUpload` 标记恒 0；`copyHook`/`delHook` 改为 Result/Report；超时与状态阶梯；`alias_path` 已实现但未接入同步；按文件快照由 runner 承担；移动遇同名拒绝；列举完整性防御 |
| `NOTES-w10.md` §8 | 5 | 元数据从数据库改为文件；`New()` 多 `metadata` 参数；首页保留但清空语义；`logo.ico` 仍内嵌；文案去 trust 化 |

## 5. 预跑数据（预跑，非最终报告数字）

以下数字来自候选收尾之前的预跑，**不是**本报告的最终结果；最终数字要等窗口放开后按
`doc/candidate-todo.md` 重跑。

| 项 | 预跑结果 | 标注 |
|---|---|---|
| 全仓 `go test ./...` | 288 pass / 1 fail（seal 篡改用例概率型 flake） | 预跑；该 flake 已由 `51e0323` 改为确定性篡改，**需重跑确认** |
| Playwright e2e | 54 passed / 2 skipped | 预跑 |
| `linux/386` 目标单独构建 | 通过 | 预跑 |

### 合入 main 后的工作区复测（2026-12-01）

本次验证基于 `d6cabce` 及其后工作区中的实时任务接口、React 作业编辑器和冒烟脚本修改。对应产物尚未发布。

| 检查 | 本次结果 |
|---|---|
| Go 静态检查与隔离测试 | `go vet ./...` 通过。28 个包，291 项通过，3 项跳过，0 项失败，隔离测试用时 125.39 秒。本机缺少 GCC，未验证竞态检测。 |
| React | 生产构建通过。Vitest 41 项通过。Playwright 桌面和窄屏共 54 项通过、2 项跳过。 |
| 主程序发布矩阵 | 全部 11 个目标均成功嵌入同一份 React 构建，包含 Linux/386。 |
| Windows x64 产物 | 首页返回 200 和 `Cache-Control: no-store`，可下载其引用的 JavaScript。临时数据目录内完成登录、建挂载、建作业、触发同步，目标文件 25 字节与源文件一致，任务和文件明细均成功。 |

## 6. Linux/386 运行状态

- **可构建**：`linux/386` 在 `scripts/build-go.sh --all` 矩阵内，预跑已单独构建通过（386 常量溢出已修）。
- **运行：未验证**。本机默认安全保护下未能跑通：daemon 26.1.4 的 builtin seccomp 与 moby v28
  官方 profile 都出现 SIGSEGV，仅在 `seccomp=unconfined` 下能启动。
- 因此这里**不写最低内核/容器版本，也不推荐 `seccomp=unconfined`**；该运行路径按"未验证"记录，
  待有独立环境时补测。

## 7. 不在范围

- **镜像实测不在范围**（业主决定）：本候选只交付 `Dockerfile` 与静态检查，不做实际镜像构建、
  不做容器启动验证。上文 §6 的 seccomp 观察是运行环境记录，不是镜像验证结论。

## 8. 只列不改的一致性问题

1. `doc/candidate-manifest.md` 与 `candidate-evidence.json` 的候选 SHA 停在 `237876c`（产物名、字节数、
   前端 dist 摘要、测试计数都是那一版的），与当前 HEAD 不一致；已移入 `doc/candidate-evidence-prerun/`
   并标为 `prerun, superseded`，最终证据须按 `doc/candidate-todo.md` 重跑生成。
2. 该预跑证据的 4 条入口冒烟里 `GET /` 一栏记录为 `000000 + none / fail`，与其后 W10 的"首页保留但
   清空语义"实现不一致（疑似冒烟在 dist 未嵌入时跑的）；需要重跑冒烟才能定论。
3. `NOTES-w3.md` §7 第 9 条记录 `go.mod` 的 go directive 已对齐本机工具链、`modernc.org/libc` 要求
   go ≥ 1.26，并写明"集成阶段需要把 modernc.org/sqlite 及 libc 降级"。当前 `go.mod` 仍是该状态，
   未做降级——是否需要降级取决于发布工具链，本轮不动代码。
4. `NOTES-w7.md` §5.2（"HTTP 侧未实现的动作"）反映的是 W8 之前的中间态，现已全部接线；该表是历史记录，
   不是当前状态，读的时候以本报告 §2 为准。
5. `NOTES-w6.md` §"需要在 W5/协调侧处理的 workflow 差异"提到 `release-checksums.py` 在产物里找
   `taoSync`（大写 T）而 `build-go.sh` 产出 `taosync`（小写）；W6 最终版的 `dist` 子命令是否已对齐，
   本轮未验证（不跑构建无法确认）。

## 9. 主分支同步和更新功能复验

本次与 dr34m-cn/taosync 的共同基线为 `4c5c658`，核对到 `b7fbe66`。Go 和 React 已接入 CNB、阿里云 ESA 下载源，按版本清单展示可选镜像，自动选择时并发探测首字节并取消其余探测。在线更新绑定选定版本、平台和摘要，手动上传保留历史通道校验。阿里云盘同盘同名新文件可由云端直接复制，跨盘仍走现有传输流程。本次未移植上游新增的 S3 挂载、Android 更新器或镜像发布流水线。

| 场景 | 实现和验证 |
|---|---|
| 文件重试与进度 | 用户可以重试选中的失败文件并在同一作业内追加重试。使用两个临时本地挂载验证了实际复制，未选中的文件留在原处。删除重试会重新读取源与目标，检查空源、同名冲突、目标类型与大小。任务页可读取等待项、进行中的文件和秒传字节数。 |
| 源快照与缓存 | SQLite 在所有选中目标确认后保存文件检查点，完整成功时提交快照。回归用例覆盖部分投递、写入失败、重新打开数据库和作业配置变更。目录扫描结果在作业间共享，修改通过挂载别名更新缓存。 |
| 作业结束 | 普通任务在提交终态时创建关联调度记录，并按配置发送本地化通知。定时派发与失败通知分别通过临时数据库和本机 HTTP 接收端验证。文件重试独立记录结果。 |
| 程序更新 | 发布版由 Go 父进程管理工作进程，候选程序启动且 HTTP 就绪后才记录成功。已用独立子进程验证候选启动与失败回滚。线上云盘账号和生产更新源未用于写操作。 |
| 发布产物 | 11 个目标构建通过。Windows x64 可在没有外置语言目录的临时目录中提供 React 页面、完成登录、创建挂载并执行实际同步，目标文件与源文件逐字节相同。 |
| Go 验证 | `go vet ./...` 通过。隔离运行 29 个包，302 项通过，3 项跳过。全量竞态检测通过，最后新增的镜像探测用例也通过了更新包的竞态复验。 |
| 前端 | 42 项单元测试通过；桌面和窄屏浏览器合计 56 项通过，2 项跳过。覆盖按版本和通道切换镜像。 |
| 旧实现对照 | Windows 规范化临时目录下，`test` 的 209 项通过。`tests` 和随机顺序运行均有三个长路径错误，本机 Windows 长路径策略关闭。对应 Go 运行路径已单独验证长文件名覆盖失败时保留内容，以及两种目录名加密配置重新打开后的读回。 |

真实 SMB 服务、外部 OpenList 和阿里云账号的端到端互操作仍需独立环境验证。第 6 节列出的 Linux/386 运行环境限制仍适用。
