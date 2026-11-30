# W4 交付说明：存储驱动 / OpenList 客户端 / crypt 备份格式

冻结基线：`4c5c658b61c03e0a76a3857a7c15c9467edb5333`（Python/Vue 实现只读参考）。
模块名 `taosync`（新建 go.mod）。目录范围：`internal/cryptfmt`、`internal/storage`、`internal/openlist`、`internal/engine`、`testdata/cryptfmt`、`NOTES-w4.md`。

## 1. cryptfmt（TSBK v1 备份格式）

逐字节对齐 `service/storage/backupCipher.py`：

- 文件：`TSBK\x01` + 32 字节随机 salt（头 37 字节，作为 AAD）；scrypt(passphrase, `TaoSync backup passphrase v1`, N=2^17, r=8, p=1, 96) 拆成 64 字节 AES-SIV 名称键 + 32 字节文件根键；每文件密钥 = HKDF-SHA256(根键, salt=头 salt, info=`TaoSync backup file v1`, 32)。
- 记录：除尾块外固定 64 KiB 明文 + 16 字节 tag；尾块 1..64 KiB（空文件为 0，仅 16 字节 tag）。nonce = 12 字节大端 `2*index + final`。无未认证长度字段。
- 名称：≤139 UTF-8 字节用 `tsb-1-` + 无填充小写 base32(AES-SIV)；更长用 `tsb-2-` + SHA-256(记录)，旁文件 `tsb-n-` + 同摘要；AAD 分别为 `TaoSync backup name v1` / `TaoSync long backup name v2`。
- AES-SIV：仓库内纯 Go 实现 RFC 5297（`siv.go`），无 cgo、无第三方 SIV 包。

### 互读 fixture（可重复用例，不再是手工脚本）

```
testdata/cryptfmt/
  README.md           布局、重建方法与依赖版本说明
  regenerate.py       重建脚本（Python 生成 → 调 Go 生成 → Python 复核 Go 产物）
  meta.json           Python 清单：口令、名称映射、文件清单（plain_sha / cipher_size / path）
  files/<n>.tsbk      Python 写出的二进制密文（0/1/15/4095/65535/65536/65537/131072/131073/200000 字节）
  go/meta.json        Go 清单（TestWriteGoFixtures 生成）
  go/files/<n>.tsbk   Go 写出的二进制密文（0/1/65536/65537/131073 字节）
```

Go 用例直接读取这些二进制：`TestGoDecodesFrozenPythonNames`、`TestGoReadsFrozenPythonCiphertext`、`TestGoReadsCommittedGoArtifacts`、`TestEncryptedSizesMatchFrozenFixtures`。
重建：`python3 testdata/cryptfmt/regenerate.py`（脚本内以 `W4_WRITE_GO_FIXTURES=1` 调 `go test`，再用 Python 解码 Go 产物）。

| 方向 | 覆盖 | 执行者 | 结果 |
|---|---|---|---|
| Python 写 → Go 读（名称） | 7 个名称：短名、139/140/300 字节、`ümlaut-文件.txt`、重复中文名 | Go 用例 | 通过：Go `StorageName` 与 Python 物理名逐字节相同，`DecodeName`/`DecodeRecord` 还原一致 |
| Python 写 → Go 读（文件） | 0/1/15/4095/65535/65536/65537/131072/131073/200000 字节 | Go 用例 | 通过：解密 SHA-256 与清单一致 |
| Go 写 → Python 读（名称） | 4 个名称（含长名旁文件） | `regenerate.py` 复核 | 通过：`python reads go artifacts ok: names=4 files=5` |
| Go 写 → Python 读（文件） | 0/1/65536/65537/131073 字节 | `regenerate.py` 复核 | 通过（同上一行输出） |

失败路径：错误口令、尾块损坏、截断（缺尾记录）、仅头、magic 错误、非保留名、非规范 base32、超长名称、他键同路径密文冲突。

依赖：Python `cryptography` **50.0.0**（实测）；Go 侧仅标准库 + `golang.org/x/crypto`（scrypt）。CI 不具备上述环境时以提交的 fixture 为权威，不重建。

## 2. 存储驱动矩阵

| 驱动 | 状态 | 验证层 |
|---|---|---|
| local | 完成 | 真实文件系统：上传/下载/改名/移动/删除/取消/越界与符号链接拒绝/原子发布 |
| ftp | 完成 | **进程内真实 FTP 服务**（`fclairamb/ftpserverlib` + afero 驱动）：登录失败、260 条目列表、上传（自动建父目录）、下载、原生改名、原生移动、递归删除、取消、越界拒绝、错误传播 |
| sftp | 完成 | 进程内 SSH + sftp 子系统（loopback 真实协议）：上传/下载/range/改名/移动/删除/主机指纹不匹配拒绝 |
| smb | 完成 | 三层：① 传输层替身断言原生操作序列（OpenFile 标志、暂存名、Rename 发布、递归删除顺序、取消后删除暂存）；② 生产 go-smb2 发出的**真实 SMB2 帧**（NetBIOS 头 + `\xFESMB` + NEGOTIATE + message id 0）；③ 容器化 Samba 用例（见下方环境限制） |
| aliyun | 完成核心（见 §3） | httptest 复刻冻结端点：生命周期、重试退避、分片边界、部分重试、URL 刷新、秒传 pre_hash |
| crypt | 完成 | 明文视图 over local：往返、长名旁文件、外来文件过滤、他键冲突、损坏尾块、改名（复制+删除）、取消 |
| 驱动注册 | 完成 | `DriverTypes()` 顺序与冻结一致（crypt 末位，需 backing）；`SecretFields()` 对齐冻结字段集 |

SMB 容器化 Samba 的环境限制（本机证据）：`docker run dperson/samba -p 127.0.0.1::445` 后容器 `Up (healthy)`、`docker port` 显示 `445/tcp -> 127.0.0.1:32773`、日志 `smbd ... ready to serve`，但主机 `net.Dial` 该端口为 connection refused；用 `alpine nc -lk -p 9090` + `-p 19090:9090` 复测同样 refused，`netstat` 无监听 => 本机 Docker Desktop 的宿主端口发布不可用，与本用例无关。用例保留并按环境跳过（`TAOSYNC_SMB_CONTAINER=1` 开启）；在端口发布正常的机器上会直接跑真实 SMB2 生命周期。

## 3. 阿里云盘对齐冻结实现

- **重试退避**：`request` 包装 `requestOnce`，429 / 5xx / 传输错误重试，默认 4 次尝试、基础 1s（`retry_attempts` / `retry_base_ms` 可配），退避 1s→2s→4s；服务端 `Retry-After` 更大时采用它；4xx（除 401/429）不重试。重试耗尽返回 `ErrAliyunUnavailable` 并同时用两个 `%w` 保留最后一次 `*AliyunAPIError`（含 Status/Code/RetryAfter），上层可区分瞬时耗尽与确定性拒绝。
- **分片上传**：分片大小 = max(20 MiB, ceil(size/10000))，分片数 = max(1, ceil(size/partSize))；创建时提交 `part_info_list`；单片 `PUT` 至多 3 次尝试；`200/201/204/409` 视为已上传（409 = 服务端已有该片）；`401/403/404` 触发 `openFile/getUploadUrl` 刷新 URL 后重试；`429/5xx` 按 Retry-After/退避重试；URL 列表超过 45 分钟自动刷新；读完不等于提交，进度封顶 99%，`openFile/complete` 成功后才 100%。未知长度时先落一次 spool 学习长度。
- **极速上传（秒传）**：`rapid_upload` 开启且长度达到 `rapid_upload_min_bytes` 时，把内容 spool 到临时文件并计算整文件 sha1，再按冻结公式生成 `proof_code`：`md5(access_token)[:8]` 大端取模文件长度得到偏移，取 `min(8, size-offset)` 字节 base64；随 create 发送 `content_hash`/`content_hash_name=sha1`/`proof_version=v1`/`proof_code`。只有服务端返回 `rapid_upload=true` 才报告秒传成功（并跳过 complete / 分片）；否则继续用同一 spool 走分片。默认关闭，关闭时绝不上报秒传；`RapidUploadEnabled()` 供服务层判断。
- 测试：`TestAliyunRetriesTransientFailures`（429→503→成功，断言 1ms/2ms 退避与 3 次请求）、`TestAliyunExhaustsRetriesOnPersistentFailure`（持续 500 → `ErrAliyunUnavailable`，断言 3 次退避与内层 500）、`TestAliyunDoesNotRetryDefinitiveErrors`、`TestAliyunMultipartBoundaries`（2500B/1000B 分片 → 3 片 1000/1000/500 + 一次 complete + 合并内容）、`TestAliyunPartRetryAndURLRefresh`（500 重试 + 403 刷新 URL）、`TestAliyunRapidUploadSendsFrozenProof`（sha1 与 proof_code 逐字节断言，且不产生任何分片 PUT）、`TestAliyunRapidUploadDisabledSendsNoProof`、`TestAliyunUnknownSizeSpoolsOnce`。

## 4. OpenList 客户端

`internal/openlist` 按冻结 `alistClient.py` 实现：`/api/me` 验证、`Authorization` 头原样传递、`/api/fs/list` 分页（`per_page=200`，首页才带 `refresh`）、按 `/api/admin/storage/list` 300 秒缓存的驱动表跳过 `local` 的 refresh、total 不一致/空页丢失判为不完整页、重复名判为重复页、`/api/fs/get|mkdir|remove|copy|move`、`/api/admin/task/copy/{info,done,undone,retry,clear_succeeded,delete,cancel}`。

命名兼容清单（也写在包注释里）：新标识符用 OpenList，但 `/svr/alist`、`alist_list`、`alistId`（`AlistID` 字段 + `AlistID()` 方法）、`engineType` 默认 `'alist'`、请求/响应字段、URL、token 全部不变。

## 5. engine

`internal/engine` 只依赖 `internal/storage` 与 `internal/openlist`（不 import repository/config）：

- `Engine.Normalize()`：空类型 → `alist`，并发默认 5；`IsInternal()` 判 `taosync`。
- `New()` 分派：`taosync` → 内置客户端（`taosync://internal`、`TaoSync` 用户、`Protected` 标记保持）；其它 → OpenList 客户端（`/api/me` 校验）。
- `Registry`：按 engineId 缓存，每引擎一把构建锁，`Invalidate` 清理；`CopyLimiter` 1..100 校验。
- 内置客户端：mounts 由 `MountProvider` 注入，crypt 视图由 backing mount 现场构造；`/` 列出挂载名；列表/详情/建目录/删除（重复删除容忍、挂载根拒删）/复制与移动任务（状态 0/1/2/4/7、进度、取消、`WaitTask`）/relocate 仅限原生 move；`CopyTaskRetry` 返回 `ErrNotImplemented`。

## 6. 交由 sync / directoryCache 切片（本分支不实现，请勿视为完成）

1. `DirectoryCache`（`storedListings`/`DirectoryCache`）：列出缓存、`read/record/scan/change` 与 `useCache=1` 命中；W4 的 `Client` 已保留 `useCache` 参数，但内置客户端当前每次直接读驱动。
2. `alias_path` 云别名映射与 `_listingChange` 的跨挂载失效传播（含 crypt 视图与 backing 子树的保守映射）。
3. 阿里云 `ScanState`（`scan_state`/`cache_scope`/`_scanned_entry` 的目标目录缓存）与 `cloud_listing`/`source_listing` 上下文收集器。
4. `source_listing` 严格扫描语义：冻结在同步扫描中把不可读条目升级为 `FileRetryError('local_scan_incomplete')`，W4 的 `LocalDriver.List` 采用浏览器语义（跳过不可读条目）。
5. `checkExs` 之外的过滤规则载体（`spec` 由调用方实现；W4 提供 `openlist.Matcher` 接口）。

## 7. 已知偏离与未完成项

1. **本地 `created_at`** 未填（冻结取 `st_birthtime`/Windows ctime）；仅展示用，不参与快照比较。
2. **ftp/smb 指纹**：冻结 ftp 用 MLST `unique`+`modify`、smb 用 `st_ino`+`mtime_ns`；W4 的 ftp 退化为 `size`+`mtime(RFC3339Nano)`，smb 用 `nil inode`+`mtime_ns`。已保存的 ftp/smb 源快照会因指纹变化触发一次重新比较（不会误删）。
3. **阿里云剩余差异**：`auth_service_url` 自建换票服务（已提供 `AliyunRefresher` 注入点 + 默认 OAuth 端点）、`create` 的 `check_name_mode` 复核路径（W4 先回收站删除同名再 `refuse` 创建）、share link 复制、`ScanState`（见 §6）、429/5xx 之外的网络抖动重试上限与冻结略有差异（冻结 4 次尝试，W4 同样 4 次，但分片与请求分别计数）。
4. **SMB 容器用例**：本机 Docker Desktop 宿主端口发布不可用，用例按环境跳过；SMB 逻辑与真实 SMB2 帧已由替身层覆盖（见 §2）。
5. **crypt 驱动不支持原生 rename/move**（与冻结一致）：`storage.Rename`/`Move` 走复制 + 删除；内置客户端对非阿里云挂载的 rename 直接拒绝。
6. **SFTP 主机指纹**：未配置时不校验（TOFU，与冻结 paramiko 一致）。
7. **FTP 无 range 读**：不实现 `RandomReader`，属能力缺失而非静默成功；crypt 驱动会退化为整段下载取前缀。

## 8. 自测记录（本轮收尾后实跑）

```text
go build ./... && go vet ./...                                      -> ok
go test ./internal/... -count=1 -timeout 500s
  ok taosync/internal/cryptfmt  1.5s
  ok taosync/internal/storage   6.5s
  ok taosync/internal/openlist  0.2s
  ok taosync/internal/engine    0.9s

# 真实协议 / 报文级
go test ./internal/storage/ -run "TestFTP" -count=1                  -> ok（进程内 ftpserverlib）
go test ./internal/storage/ -run "TestSFTP" -count=1                 -> ok（进程内 SSH+sftp）
go test ./internal/storage/ -run "TestSMB" -count=1                  -> ok（操作序列 + 真实 SMB2 帧）
TAOSYNC_SMB_CONTAINER=1 go test ./internal/storage/ -run TestSMBRealServer -v
  -> SKIP：容器 healthy 且 docker port 映射存在，但宿主 net.Dial 被拒（本机 Docker Desktop 端口发布不可用）

# crypt 互读重建与复核
python3 testdata/cryptfmt/regenerate.py
  -> cryptography 50.0.0, repo ...
  -> python fixtures: 7 names, 10 files
  -> go fixtures regenerated
  -> python reads go artifacts ok: names=4 files=5
go test ./internal/cryptfmt/ -count=1 -v                             -> all PASS

# 无 cgo / 发布矩阵
CGO_ENABLED=0 go build ./...                                          -> ok
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build ./...            -> ok
```
