# W4 交付说明：存储驱动 / OpenList 客户端 / crypt 备份格式

冻结基线：`4c5c658b61c03e0a76a3857a7c15c9467edb5333`（Python/Vue 实现只读参考）。
模块名 `taosync`（新建 go.mod）。目录范围：`internal/cryptfmt`、`internal/storage`、`internal/openlist`、`internal/engine`、`testdata/cryptfmt`、`NOTES-w4.md`。

## 1. cryptfmt（TSBK v1 备份格式）

逐字节对齐 `service/storage/backupCipher.py`：

- 文件：`TSBK\x01` + 32 字节随机 salt（头 37 字节，作为 AAD）；scrypt(passphrase, `TaoSync backup passphrase v1`, N=2^17, r=8, p=1, 96) 拆成 64 字节 AES-SIV 名称键 + 32 字节文件根键；每文件密钥 = HKDF-SHA256(根键, salt=头 salt, info=`TaoSync backup file v1`, 32)。
- 记录：除尾块外固定 64 KiB 明文 + 16 字节 tag；尾块 1..64 KiB（空文件为 0，仅 16 字节 tag）。nonce = 12 字节大端 `2*index + final`。无未认证长度字段。
- 名称：≤139 UTF-8 字节用 `tsb-1-` + 无填充小写 base32(AES-SIV)；更长用 `tsb-2-` + SHA-256(记录)，旁文件 `tsb-n-` + 同摘要；AAD 分别为 `TaoSync backup name v1` / `TaoSync long backup name v2`。同口令下同名可关联，不做 Unicode 归一化。
- AES-SIV：仓库内纯 Go 实现 RFC 5297（`siv.go`），未引入 cgo 或第三方 SIV 包。

### 互读实测（四向全部真跑）

| 方向 | 覆盖 | 命令 | 结果 |
|---|---|---|---|
| Python 写 → Go 读（名称/长名旁文件） | 7 个名称：短名、139/140/300 字节边界、中文、emoji | `go test ./internal/cryptfmt/` | 通过：Go `StorageName` 输出与 Python 物理名逐字节相同，`DecodeName`/`DecodeRecord` 还原一致 |
| Python 写 → Go 读（文件） | 0/1/15/4095/65535/65536/65537/131072/131073/200000 字节 | 同上 | 通过：解密 SHA-256 与 Python 明文一致，`DecryptedSize` 一致 |
| Go 写 → Python 读（名称） | 4 个名称（含长名旁文件） | `python testdata/cryptfmt/python_peer_check.py <repo> testdata/cryptfmt/go-v1.json` | 通过：`python peer check ok: names=4 files=5` |
| Go 写 → Python 读（文件） | 0/1/65536/65537/131073 字节 | 同上 | 通过（同一行输出，files=5） |

失败路径同样覆盖：错误口令、尾块损坏、截断（缺尾记录）、仅头、magic 错误、非保留名、非规范 base32、超长名称、名称冲突（另一口令产生的同路径密文）。

隔离环境：`python -m venv --system-site-packages D:/tmp/w4-pyfix/venv`（仓库外，cryptography 50.0.0）；fixture 生成脚本不随仓库提交，生成的 `testdata/cryptfmt/python-v1.json` 已提交，可直接复跑 Go 侧断言。刷新 Go 侧 fixture：`W4_WRITE_GO_FIXTURES=1 go test ./internal/cryptfmt/ -run TestWriteGoFixtures`。

## 2. 存储驱动矩阵

| 驱动 | 状态 | 说明 |
|---|---|---|
| local | 完成 | 统一接口 + 越界/受保护目录边界、符号链接与硬链接拒绝、原子发布（临时名 + rename）、range 读、原生同盘复制（保留权限/时间）、取消 |
| ftp | 完成（协议层未跑真实服务） | jlaffaye/ftp，显式 FTPS 可选、passive、超时；按操作建连；上传/下载/MKD/DELE/RMD/列表；**无 range 读**（不实现 RandomReader，属能力缺失而非静默成功） |
| sftp | 完成（隔离真实协议服务实测） | pkg/sftp + x/crypto/ssh，纯 Go；口令/私钥(含口令)认证、SHA256 主机指纹校验（未配置时 TOFU，与冻结一致）、range 读、临时名 + rename 发布 |
| smb | 完成（协议层未跑真实服务） | cloudsoda/go-smb2，纯 Go；NTLM(可选域)、递归删除、range 读、临时名 + rename 发布 |
| aliyun | 完成核心 + 明确缺口 | 冻结端点/字段（openFile list/get/create/complete/getDownloadUrl/recyclebin/trash/update/move、user/getDriveInfo）；Bearer 认证、401/令牌错误自动刷新（可注入 refresher + 持久化回调）、429/5xx 未重试（见偏离）、单段上传、range 下载、原生 move/rename；**未实现极速上传（hash proof）与分片（>10 GiB）**，后者返回 `ErrNotImplemented` |
| crypt | 完成 | 明文视图：名称编解码、长名旁文件、命名空间锁与 pending 占用、目录名加密开关、清目录别名、占用前缀认证（防覆盖他键密文）、递归删除前整树校验、`crypt_path_busy`/`crypt_name_conflict` 等稳定错误键 |
| 驱动注册 | 完成 | `DriverTypes()` 顺序与冻结一致（crypt 在末位，需 backing）；`SecretFields()` 对齐冻结字段集 |

统一接口：`Type/List/Mkdir/Delete/Download/Upload/FileMetadata/EntryKind`，可选能力用接口断言表达（`RandomReader`、`CreateOnly`、`Relocator`），`StreamTransfer` 负责跨驱动流式复制并复刻冻结的错误优先级（外部取消优先、目的地已提交即成功、源错误优先于内部停止）。所有驱动器均不持有数据库事务，全部接受 `context.Context`。

## 3. OpenList 客户端

`internal/openlist` 按冻结 `alistClient.py` 实现：`/api/me` 验证、`Authorization` 头原样传递、`/api/fs/list` 分页（`per_page=200`，首页才带 `refresh`）、按 `/api/admin/storage/list` 300 秒缓存的驱动表跳过 `local` 的 refresh、total 不一致/空页丢失判为不完整页、重复名判为重复页、`/api/fs/get|mkdir|remove|copy|move`、`/api/admin/task/copy/{info,done,undone,retry,clear_succeeded,delete,cancel}`。

命名兼容清单（写在包注释里）：新标识符用 OpenList，但 `/svr/alist`、`alist_list`、`alistId`（`AlistID` 字段 + `AlistID()` 方法）、`engineType` 默认 `'alist'`、请求/响应字段、URL、token 全部不变。

## 4. engine

`internal/engine` 只依赖 `internal/storage` 与 `internal/openlist`（不 import repository/config）：

- `Engine.Normalize()`：空类型 → `alist`，并发默认 5；`IsInternal()` 判 `taosync`。
- `New()` 分派：`taosync` → 内置客户端（`taosync://internal`、`TaoSync` 用户、`Protected` 标记保持）；其它 → OpenList 客户端（`/api/me` 校验）。
- `Registry`：按 engineId 缓存，每引擎一把构建锁，`Invalidate` 清理；`CopyLimiter` 1..100 校验。
- 内置客户端：mounts 由 `MountProvider` 注入（仓储层实现），crypt 视图由 backing mount 现场构造；`/` 列出挂载名；列表/详情/建目录/删除（重复删除容忍、挂载根拒删）/复制与移动任务（状态 0/1/2/4/7、进度、取消、`WaitTask`）/relocate 仅限原生 move（阿里云）；`CopyTaskRetry` 返回 `ErrNotImplemented`（本地任务由调用方重启）。

## 5. 已知偏离与未完成项

1. **依赖目录缓存/同步切片**：冻结 `TaoSyncClient` 的 `DirectoryCache` 写入失效与 `alias_path`/cloud 身份映射未移植（该能力属于 directoryCache/sync 切片）。内置客户端每次列出都走驱动，`useCache` 参数被接受但暂不命中缓存。
2. **本地 `created_at`**：Go 侧未填（冻结取 `st_birthtime`/Windows ctime）。该字段仅展示用，快照比较不使用。
3. **ftp/smb 指纹**：冻结 ftp 用 MLST `unique`+`modify`、smb 用 `st_ino`+`mtime_ns`；Go 侧 ftp 退化为 `size`+`mtime(RFC3339Nano)`，smb 用 `nil inode`+`mtime_ns`。**已保存的 ftp/smb 源快照会因指纹变化触发一次重新比较**（不会误删，只多一次比较）。sftp 指纹 `FileFingerprint("sftp", mtime 秒)` 与冻结一致。
4. **ftp/smb 未跑真实协议替身**：本机模块缓存中没有可用的纯 Go FTP/SMB 测试服务；两者只做了配置/路径/能力校验。建议集成阶段用 `fclairamb/ftpserverlib`（已在模块缓存）与 Windows/Samba 共享各补一份替身或容器测试。
5. **阿里云**：未实现极速上传（需要 sha1 + CRC64 proof code）、分片上传（>10 GiB 明确返回 `ErrNotImplemented`）、`auth_service_url` 的自建换票服务（提供 `AliyunRefresher` 注入点 + 默认 OAuth 端点）、scanState/云目录别名缓存、429/5xx 指数退避重试（仅 401 令牌重试）。
6. **crypt 驱动不支持原生 rename/move**（与冻结一致）：`storage.Rename`/`Move` 走复制 + 删除；内置客户端对非阿里云挂载的 rename 直接拒绝。
7. **本地严格扫描**：冻结用 `sync_listing` 上下文变量在同步扫描中把不可读条目升级为 `FileRetryError('local_scan_incomplete')`；Go 侧列表跳过不可读条目（浏览器语义）。严格扫描策略建议由 sync 切片通过驱动之上的预扫描实现。
8. **SFTP 主机指纹**：未配置时不校验（TOFU），与冻结 paramiko 行为一致；需要强制校验时配置 `host_key_fingerprint`（必须 `SHA256:` 格式）。

## 6. 自测记录

```text
go build ./...                                                     -> ok
go vet ./...                                                       -> ok（无输出）
go test ./internal/cryptfmt/... ./internal/storage/... ./internal/openlist/... ./internal/engine/... -count=1
  ok taosync/internal/cryptfmt   2.0s
  ok taosync/internal/storage    5.8s
  ok taosync/internal/openlist   0.2s
  ok taosync/internal/engine      1.0s
```

隔离替身真实传输覆盖：
- 本地驱动：上传/下载/改名/移动/删除/取消/越界拒绝/符号链接逃逸/受保护目录/大小不匹配不落盘（`local_test.go`）。
- 阿里云：`httptest` 内存盘复刻冻结端点，跑通建目录、列表、上传、下载、range 读、改名、移动、删除、缺令牌刷新、错误口令（`remote_test.go`）。
- SFTP：进程内 SSH + sftp 子系统（loopback 真实协议），跑通上传、下载、range 读、列表、改名、移动、删除、主机指纹不匹配拒绝（`remote_test.go`）。
- OpenList：`httptest` 复刻协议，覆盖分页/total/refresh 规则、重复页与不完整页、`/api/me` 校验、401 与业务码映射、fs/task 全部调用路径与载荷（`client_test.go`）。
- 内置引擎：两个本地挂载 + crypt 挂载，覆盖根列表、建目录、详情、复制任务成功、移动任务删源、取消任务、清理已完成任务、挂载根拒删、损坏 crypt 挂载只在使用时报错（`engine_test.go`）。

无 cgo：`CGO_ENABLED=0 go build ./...` 通过（纯 Go 的 AES/scrypt/SFTP/SMB 实现）。
