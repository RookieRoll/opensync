# W8 — /svr/alist、/svr/storage、/svr/notify、更新类动作

分支 jusda-cd-d-qinhao/ts-controllers，基线集成树 3535fe5。冻结实现取 git show 4c5c658b:<path>。

## 新增/改动的包

| 位置 | 职责 |
|---|---|
| internal/engines | 引擎（OpenList 客户端）行、存储挂载行、驱动装配、目录浏览与云盘操作、阿里云扫码授权会话、Fernet 封装 |
| internal/notify | 通知提供方校验 + 九种投递方式 |
| internal/programupdate | 更新目录/选择/摘要校验/安装、上传包解包 |
| internal/httpapi | 把 not-implemented 的 engine/storage/notify/update* 换成真实实现 |

没有改 web/**、internal/sync|jobs|scheduler/**、internal/storage|openlist|engine/cryptfmt 的实现、
internal/auth|config|settings、go.mod（无新依赖）。

## 动作对照表

### /svr/alist（controller/jobController.Alist）

| 动作 | 冻结 | Go | 测试 | 结论 |
|---|---|---|---|---|
| GET 无参数 | getClientList | engines.List | TestAlistCRUD | 冻结一致（displayName、directoryCount、token 不返回、order by protected desc, createTime asc, id asc） |
| GET alistId+path | getChildPath -> filePathList | engines.ChildPath | TestAlistCRUD | 冻结一致 |
| POST action=mkdir | createDirectory | engines.CreateDirectory | 无自动化用例 | 冻结一致（绝对父路径、根目录禁建、directory_name_exists、返回 path+"/"） |
| POST | addClient | engines.Add | TestAlistCRUD、curl | 冻结一致（/api/me 探测后才落库，userName 取探测结果，URL 去尾斜杠） |
| PUT | updateClient | engines.Update | TestAlistCRUD、curl | 冻结一致（builtin_engine_protected、without_token、只改并发量、连接变更清源快照+失效客户端） |
| DELETE | removeClient | engines.Remove | TestAlistCRUD、curl | 冻结一致（delete where id=? and protected=0） |

持久字段 alist_list、alistId、engineType（默认 alist）、taosync://internal、protected 全部照旧；
Go 内部类型/函数/文案用 OpenList。

### /svr/storage（controller/jobController.Storage）

GET 分派（顺序同冻结）：action=localBrowse -> engines.LocalBrowse；action=smbDiscover -> engines.SMBDiscover；
其它非空 action -> 文本 "unknown storage action"；types 存在 -> engines.SupportedDrivers；默认 -> engines.MountList。

| POST action | 冻结 | Go | 结论 |
|---|---|---|---|
| aliyunAuthStart | aliyunAuth.start | engines.AliyunAuthStart | 冻结一致（HTTPS/回环校验、expiresIn 30-1800、pollInterval 1-10、X-Authorization-Session） |
| aliyunAuthPoll | aliyunAuth.poll | engines.AliyunAuthPoll | 冻结一致（pending/error/authorized、claim 后返回 auth_mode=service 配置） |
| sftpTest | driver.probe() | engines.SFTPProbe（列 "/"） | 有意偏离：W4 的 SFTP 驱动没有 probe()，用列目录替代，返回 {entries} |
| sftpBrowse | driver.browse | engines.SFTPBrowse | 冻结一致（{directories:[{name,path}]}） |
| aliyunBrowse / aliyunMkdir | 按 parentId 文件夹 id 列 _list_id | engines.AliyunBrowse | 有意偏离：Go 驱动按路径寻址。parentId 接受 root、/ 或 "/" 前缀路径，返回的 id 就是子目录路径，可原样回传，一次会话内自洽；不再返回 authorization 令牌块 |
| remoteBrowse / remoteMkdir | remoteFolder | engines.RemoteFolder | 冻结一致（picker_mount_type_mismatch、picker_invalid_parent、directory_name_exists） |
| fileList/fileMove/fileRename/fileTask/fileCancel | cloudFileOperation | engines.CloudFileOperation | 有意偏离：fileList 用驱动 List 返回 {name,isDir,size}（冻结返回 _entries 原始行）；fileMove/fileRename 走驱动 Relocator，taskId 为 move:<path>/rename:<path> 而非 OpenList 任务号；fileTask/fileCancel 仍走引擎任务 API |
| smbShares | list_smb_shares | 校验后明确失败 | 有意偏离：W4 的 SMB 驱动只连一个已知 share，没有 NetShareEnum。先做与冻结相同的 _networkRequestConfig 校验，再返回“本构建不支持枚举，请直接填写共享名” |
| 无 action | addMount | engines.AddMount | 见下 |
| PUT | updateMount | engines.UpdateMount | 见下 |
| DELETE | removeMount | engines.RemoveMount | 冻结一致（被 crypt 引用时 remove the referencing crypt mount first） |

挂载 CRUD 保留的冻结规则：_requireTaoSync；_cleanName（invalid storage directory name）；_cacheDays
（directory_cache_days_invalid）；_validateUniqueName（大小写不敏感）；checkDriverFields；cryptConfig；
_prepareSftpConfig（换 host/port/user/auth_type 必须重填密码或私钥）；_prepareAliyunConfig；
_networkRequestConfig（含 ipc$ 拒绝）；_sanitized（密钥置空 + secretState）；copyConcurrency 1-100；
名称与驱动类型不可改；configVersion 乐观校验；cacheDays=0 清缓存；_invalidateEngine（清源快照 + 失效客户端）。

crypt 口令用 Fernet 封装成 fernet:v1:<token>，密钥 = HMAC-SHA256(server.passwdStr,
"TaoSync/mount-encryption-key/v1")，与冻结跨版本可互读（internal/engines/seal_test.go）。

有意偏离（代码里留了 shortcut: 注释）：冻结在云盘 token 轮换时递增 authVersion 并合并 token、按 drive_id
钉住目标；本构建不改 authVersion，改为每次存储变更递增 configVersion 并清目录缓存。理由：W4 的驱动每次
请求自行刷新并用内存态，没有“把轮换后的 token 写回行”的入口。

有意偏离：_validateCryptTarget 保留了“同引擎、已启用、非 crypt、目标目录逐级存在”的校验，但不再做
client.resolve 的 backingLocation/authVersion 二次指纹比对（同上）。

### /svr/notify（controller/notifyController.Notify）

| 动作 | 冻结 | Go | 结论 |
|---|---|---|---|
| GET | getNotifyList（无 ORDER BY） | notify.Service.List | 冻结一致 |
| POST 有 enable | addNewNotify | Add | 冻结一致（onlyFailed 默认 0、remark 空白转 null） |
| POST 无 enable | testNotify | Test | 冻结一致（真发到接收端） |
| PUT 有 notifyId | 只改 enable | SetEnabled | 冻结一致 |
| PUT | editNotify（只写客户端给的字段） | Edit | 冻结一致 |
| DELETE | deleteNotify | Delete | 冻结一致 |

投递方式 0-8 全部实现：自定义 webhook（GET/POST/PUT + json/form）、ServerChan、钉钉、企业微信应用消息、
Lark 卡片、模板化自定义请求（$title/$content 与 url/header/body 插值）、Bark、pushPlus、PushDeer。
校验逐条对应 validateNotify + custom.validate：onlyFailed 属于 {0,1}；remark 必须是文本；httpUrl；
方法与 Content-Type 白名单；头部不得含 CR/LF；body 必须是文本且能解析。

有意偏离：editNotify 在客户端一个可写字段都没给时是空操作（冻结会拼出语法错误的 SQL）。
有意偏离：自定义 webhook 表单里数字的格式化用 Go 最短表示，个别整值浮点可能与 Python str() 不同。
重试：冻结没有重试，本实现同样只发一次；TestCustomWebhookDoesNotRetry 断言接收端只被命中一次。

### 更新类动作

| 动作 | 冻结 | Go | 结论 |
|---|---|---|---|
| GET /svr/settings/update | programUpdate.info() | Service.Info | 冻结一致（target 是字符串如 windows-amd64、maxBytes 256MiB、container、result） |
| GET .../update/check | check_latest_version | Service.Check | 冻结一致（拉不到可信源时 checked:false、latestVersion:null） |
| GET .../update/releases | get_online_releases | Service.Releases | 冻结一致（失败 -> HTTP 503 + code 503 + update_trust_unavailable） |
| GET/POST/DELETE .../update/online | OnlineUpdate | StartOnline/OnlineSnapshot/CancelOnline | 有意偏离：快照字段名与冻结一致（id/phase/mode/requestedVersion/version/channel/requestedSource/source/latencyMs/downloadedBytes/totalBytes/installStatus/installDetail/packageReady/packageFilename/message），阶段值只用 idle/downloading/ready_to_install/failed；不实现延迟重启与监督进程唤起（需要打包后的发布物） |
| GET .../update/online/package | 只有 Android 才发 APK | HTTP 409 + update_unsupported | 冻结一致（v0.2 退役 Android） |
| POST .../update/upload | ProgramUpload | Server.programUpload | 冻结一致（405/401/403/409/413/507 与消息键、X-TaoSync-Update: 1、application/octet-stream、解包只取唯一 taoSync/taoSync.exe、update_archive_program/update_archive_limit/update_zip_unsupported、成功后 {id}） |
| .../update/online/install | Android 专用 | 明确 update_unsupported | 冻结一致（退役） |

摘要校验（verify_digest）与失败恢复：

- 只认 latest.json（外加 auth.json / auth-dev.json）里的 version/arch/sha256 行；命中本机 target 才放行。
- 失败码逐条保留：update_wrong_arch（摘要属于别的架构）、update_version_mismatch（属于别的版本）、
  update_not_trusted（查无此行）、update_trust_unavailable（有文档拉不到）。判定顺序与冻结一致：
  先 arch、再 version、最后 incomplete。
- InstallVerified 先 chmod 0700 再原子替换到更新槽，写 request 标记失败时删除槽内文件；
  PreparePayload 解包失败时删除临时文件、保留原始上传件；Download 失败时删除临时文件。
- 有意偏离：supported() 以 TAO_UPDATE_DIR 与 TAO_UPDATE_CHANNEL 同时存在为准（Go 二进制没有 sys.frozen）。
- 有意偏离：两个可信源从“竞速取第一个有效”改成“并发请求、按配置顺序取第一个有效”，结果相同、可重复。
- 有意偏离：更新槽文件名固定为 taoSync / taoSync.exe（冻结用 updateLauncher.slot 按摘要生成槽名）。

#### update 路径里与 trust 相关的点 -> 保留/移除 -> 依据

| 点 | 结论 | 依据 |
|---|---|---|
| 拉取 TRUST_ORIGINS 上的 latest.json（含 entries[].version/arch/sha256） | 保留 | 冻结 fetch_first_latest 只读发布出去的静态文件；TestCheckReportsUpdateFromLatestJSON、TestUpdateCheckAndReleasesUseLatestJSON 用合成响应覆盖 |
| 用 auth.json / auth-dev.json 补查摘要 | 保留 | 同样是静态发布文件，不是 /v1/trust/manifest；TestVerifyDigestRequiresThisTargetAndThisDigest |
| update_trust_unavailable / update_not_trusted 语义 | 保留 | 语义来自“拉不到/行不匹配”，与端点无关；三条失败路径各有断言 |
| 向 API 注册/查询授信（/v1/trust/manifest、trust.db） | 移除 | 冻结 programUpdate.py 只 import trust_manifest 的纯解析/版本工具（parse_latest_details、compare_versions、artifact_filename、render_download_url、DEFAULT_DOWNLOAD_SOURCES），updateController 只用 LABEL 常量。Go 侧同样只复用 internal/trustmanifest 的解析与版本函数，没有引用任何授信端点或 trust.db |
| 每条校验都只需 latest.json 即可判定 | 确认 | 没有发现只能从 manifest 端点拿到的信息 |

## 未完成 / 未覆盖

- **alist mkdir 重名守卫：发现 -> 修复 -> 用例守护（已闭环）**
  - 发现：TestAlistMkdir 补上第四条断言后暴露——同名子目录被重复创建并返回 code 200，
    而冻结的 custom.createDirectory 会拒绝。根因是 engines.CreateDirectory 拿
    client.FilePathList 返回的**裸名字**（/photos -> ["photos"]）去和**解析后的子路径**
    （"/photos/photos"）比较，永远不相等，守卫从不触发。
  - 修复：只改那一处比较口径，改成 strings.TrimSuffix(entry.Path, "/") == name。
    调用链、错误消息、返回的 "path + '/'" 都没动。
  - 修前：parent=/photos, name=photos -> code 200，data "/photos/photos/"，引擎收到 mkdir 请求。
    修后：同一次请求 -> code 500 + directory_name_exists，且断言引擎一次都没被调用。
  - 同类检查：grep 了 entry.Path / entry.Name == name / 各驱动 Mkdir 守卫，其余四处
    （browse.go 的 folderListing 与 aliyun 建目录、mounts.go 的 crypt 目标逐级存在、
    storage/driver.go 的 EntryKind 经由 SplitPath 取裸名）都是裸名对裸名，无同类缺陷。
  - 守护：TestAlistMkdir 四条断言全部真跑，不再有 t.Skip。
- aliyunAuthStart / aliyunAuthPoll 已补 6 个用例（pending->authorized、error 传播并丢弃会话、
  未知状态、授权服务 4xx/5xx 传播、HTTPS/未配置校验、过期清理与跨引擎句柄），实现与断言一致，
  无偏离。
- **分页：发现 -> 修复 -> 用例守护（已闭环）**
  - 发现：internal/openlist/pagination_test.go 的“服务端不报 total”用例暴露
    directoryEntries 在 total 缺失时直接短路返回（if total == nil || ...），只拿到第一页。
    冻结实现是 if received == total or not entries: break，Python 里 received == None 为假，
    所以没有 total 时会一直翻到空页。Go 版把“没有 total”当成了“已到末尾”。
  - 影响：服务端不返回 total（或被中间层裁掉）时，目录只读第一页；全同步会据此认为
    其余文件已被删除，从而删目标端文件——正是该函数注释里警告的后果。
  - 修复：退出条件改成 len(entries) == 0 || (total != nil && received == *total)，
    其余守卫（total 一致性、received > total、重复名、空页判定）未动。
  - 修前：450 条、无 total -> 1 次请求、只拿到 200 条。修后：4 次请求、450 条齐全。
  - 守护：TestDirectoryEntriesTakesEveryPageNotFullLastPage（450/3 页、最后一页不满）、
    TestDirectoryEntriesStopsWhenExactlyDivisible（400 恰好整除，不得多发空页探测）、
    TestDirectoryEntriesWithoutTotalPollsUntilEmptyPage（无 total，翻到空页为止）、
    TestDirectoryEntriesRejectsAPartialListing（中途 total 变小 -> 拒绝，绝不给短清单）。
    四条都断言 page 从 1 递增、per_page=200、path 恒定、只有第 1 页可能带 refresh。
  - 顺带修了两个替身：internal/openlist/client_test.go 的 TestSpecFilteringAndFileDetail 与
    internal/httpapi/handler_w8_test.go 的 openListDouble 原先不返回 total，正好踩在旧的
    短路行为上；真实 AList 一定回 total，所以给替身补上 total，而不是回到旧行为。
  - 目录发现：TestDirectoryDiscoveryWalksNestedDirectories 走 / -> /photos -> /photos/2024，
    断言拼装后的路径原样到达引擎、尾斜杠被规范化、含空格与中文的名字不被百分号编码、
    ".." 被拒；同时确认 FilePathList 只返回目录（picker 语义），文件名不出现在结果里。
- **peers 替身**：internal/httpapi/testdata/peers/main.go 的 /api/fs/list 现在按
  page/per_page 分页并回 total，根目录 450 条（200/200/50 三页），并带
  /photos -> /photos/2024 的嵌套树与含空格/中文的文件名，供手工 curl 走查分页。
- **云盘文件操作：发现 -> 修复 -> 用例守护（本轮补齐，部分偏离仍在）**
  - 导出入口：**没有新增导出**。测试所需的入口 List / Move / Rename 以及 Relocator 接口本来就是公开的，
    listID / resolve / folderID 都能经由它们走到；再加一个 ResolveFolderID 只会是一段没人调用的死 API。
  - 发现 1（挂死）：listID 的 marker 循环只在 next_marker 为空或该页为空时退出。若服务端返回同一个
    marker，就会无限翻页，把一次同步永久挂住（还占着源快照）。修复：marker 未推进即报错返回。
  - 发现 2（重名）：Rename 发出的 openFile/update 不带 check_name_mode。冻结是 check_name_mode="refuse"，
    而阿里云默认允许重名，等于同目录可以出现两个同名文件。修复：补上 check_name_mode="refuse"。
  - 守护（internal/storage/aliyun_ops_test.go）：TestAliyunListReadsEveryMarkerPage（三页 5 条、最后一页
    不满，断言 drive_id/parent_file_id/limit/order_by/order_direction，且第一页不带 marker、后续页 marker
    等于上一页的 next_marker）；TestAliyunListCoversEmptyAndHomogeneousDirectories（空目录、只有目录、
    只有文件、混合四种形态各一次请求）；TestAliyunListRefusesAStuckMarker（marker 不推进必须立即停止，
    且不得报成 AliyunAPIError）；TestAliyunMoveAndRenameRequestShapes（update 带 drive_id/file_id/name/
    check_name_mode=refuse；move 带 drive_id/file_id/to_parent_file_id，同名移动不发 new_name）；
    TestAliyunErrorsSurfaceAsAPIErrors（403/404/409 分别变成 Status/Code 齐全的 AliyunAPIError）。
  - 守护（internal/engines/cloudfile_test.go）：TestCloudFileListReadsEveryPage 在 HTTP 层再确认一次
    fileList 会把两页都读完（root + 两页共 3 次 list 调用，4 个条目齐全）；TestCloudFileRenameAndTaskShape
    断言 fileRename 落到 openFile/update 并返回 rename:<path>，以及 fileTask 对阿里云盘**一次都不会打到
    云端**——阿里云盘没有异步任务端点，这两个动作走的是引擎任务 API。
  - **Move 已按冻结对齐**（此前是偏离）：修前用 check_name_mode="overwrite" 且 move 之后再发一次
    openFile/update 改名，等于目标端已有同名文件时被静默覆盖。修后与冻结一致：
    同目录改名 -> 单次 openFile/update（drive_id/file_id/name/check_name_mode="refuse"）；
    跨目录 -> 单次 openFile/move（drive_id/file_id/to_parent_file_id/new_name/check_name_mode="refuse"）；
    源与目标完全相同时不发任何写请求。**行为差异点：同名目标修前静默覆盖、修后返回 409/Conflict
    的错误交给调用方**（同步层已被告知：收到即记为失败项、源保留）。
  - 守护：TestAliyunMoveSendsOneRequest（跨目录改名只发一次 move 且带 new_name/refuse、不发 update；
    同目录改名只发一次 update 且不带 new_name；移动到自己不发写请求）、
    TestAliyunMoveRefusesAnExistingTarget（409/Conflict 原样传播、不重试、不回退成 update）。
- smbShares、aliyunBrowse/aliyunMkdir 仍没有自动化用例（smbShares 是驱动能力缺失，见上）。
- /svr/job 仍是 not-implemented（属另一切片）。

## 验证命令与结果

    go build ./...     # 通过
    go vet ./...       # 通过
    go test ./internal/... -count=1   # 全部 ok，180 个用例

各包全绿：apisession apisrv auth config cryptfmt engine engines httpapi notify openlist
programupdate repository settings statscounter storage trustmanifest。

internal/httpapi/testdata/w8-demo.sh 起真实 cmd/opensync + 回环替身（internal/httpapi/testdata/peers）逐条 curl；
internal/httpapi/testdata/w8-compat.sh 用 testdata/legacy-250608.db 启动，确认既有 alist_list / storage_mount /
notify 行不被破坏且可继续增删。