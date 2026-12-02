
## 前端 ↔ Go 契约对账（W2 React 客户端 vs 本切片控制器）

枚举方式：web/src/api/*.ts 的 request/opt 调用点（client.ts 的 baseURL 是 /svr）。

| 前端调用（文件:行） | Go 路由 | 方法 | 载荷 | data 结构 | 结论 |
|---|---|---|---|---|---|
| user.ts:3 login {userName,passwd} | /svr/noAuth/login | POST 一致 | 一致 | 一致（id/userName，去掉 passwd/sqlVersion） | 一致 |
| user.ts:6 logout | /svr/noAuth/login | DELETE 一致 | 无 | 一致 | 一致 |
| user.ts:9 resetPwd | /svr/noAuth/login | PUT 一致 | 一致 | 一致 | 一致 |
| user.ts:12 getUser | /svr/user | GET 一致 | 无 | 一致 | 一致 |
| job.ts:13/15/17/19 job/groups | /svr/job/groups | 一致 | 一致 | 一致（groups/totalCount/ungroupedCount） | 一致 |
| job.ts:24/26/28/30 job/links | /svr/job/links | 一致 | 一致 | 一致 | 一致 |
| job.ts:34/37/40/42/44/46 alist | /svr/alist | 一致 | 一致（含 action=mkdir 的 alistId/parent/name） | 一致（displayName/engineType/protected/directoryCount/copyConcurrency） | 一致 |
| job.ts:51 storage?engineId | /svr/storage | 一致（GET query） | 一致 | 一致（config/secretState/configVersion/copyConcurrency/cacheDays） | 一致 |
| job.ts:54 localBrowse、57 smbDiscover | /svr/storage | 一致 | 一致 | 一致 | 一致（smbDiscover 见下方局限） |
| job.ts:60 smbShares | /svr/storage | 一致 | 一致 | — | 调用可达，但本构建明确不支持枚举（驱动无 NetShareEnum） |
| job.ts:63/66/74 storagePost | /svr/storage | 一致 | 一致 | 一致 | 一致 |
| job.ts:69/72 aliyunAuthStart/Poll | /svr/storage | 一致 | 一致 | 一致（handle/status/qrCode/expiresIn/pollInterval/config） | 一致 |
| job.ts:76/78 storagePut/Delete | /svr/storage | 一致（PUT data / DELETE {id}） | 一致 | — | 一致 |
| job.ts:82/85/88/90/93/96/98/101/104 job* | /svr/job | 路由存在 | — | — | **不一致：Go 侧仍是 not-implemented（属 scheduler/sync 切片），前端作业列表/任务/日志会拿到 code 500** |
| notify.ts:3/6/9/12/15 | /svr/notify | 一致 | 一致（{notify} 与 {notifyId,enable}） | 一致 | 一致 |
| settings.ts:4/7 | /svr/settings | 一致 | 一致 | 一致 | 一致 |
| settings.ts:12/15 api-key | /svr/settings/api-key | 一致 | 一致 | 一致 | 一致 |
| settings.ts:18/21/24 https | /svr/settings/https | 一致 | 一致 | 一致 | 一致 |
| update.ts:4/7/10 info/check/releases | /svr/settings/update* | 一致 | 无 | 一致（maxBytes/onlineSupported/manualSupported/mode/target/version/container/result） | 一致 |
| update.ts:13 getOnlineUpdateState | /svr/settings/update/online | GET 一致 | 无 | 一致（id/phase/mode/version/channel/source/downloadedBytes/totalBytes/packageReady/message） | 一致 |
| update.ts:15 startOnlineUpdate | 同上 | **修正后一致**：此前 Go 只接受 GET/DELETE，POST 会落到 not-implemented | {version,source} + X-TaoSync-Update: 1 | 一致 | Go 侧已修（见下） |
| update.ts:19 uploadProgram | /svr/settings/update/upload | 一致 | octet-stream + 两个头 | 一致（{id}） | 一致 |

### 本轮 Go 侧修正
- handler_update.go 的 onlineUpdate：GET 现在只回快照（此前 GET 会顺手启动一次下载），新增 POST 分支——校验 X-TaoSync-Update: 1（缺则 403 update_headers）、非打包构建 409 update_unsupported、body 非对象或 version/source 非字符串 400 lost_part、已有任务 409 update_busy；DELETE 补上同一个头校验。
- programupdate/online.go：自动选源且候选多于一个时，初始 phase 用 probing（冻结行为），否则 downloading。

### 需要前端切片修的清单
- 无。逐条比对下来 web/src/api 的调用点与 Go 路由的方法、载荷字段、data 结构都对得上；唯一的硬缺口是 /svr/job*（后端未实现，属 scheduler/sync 切片，不是前端问题）。
- 一处观察（非缺陷）：前端从不调用 GET /svr/storage?types=1，驱动类型疑似写死在前端常量里；若以后要支持按后端能力渲染，应改为读该端点。

### 主链路实跑
internal/httpapi/testdata/w8-contract.sh：临时 data 目录起 cmd/opensync，用 cookie 走前端真实会发的请求。登录 200 返回 {id,userName}；/svr/user、/svr/settings、/svr/storage?engineId=1、/svr/storage?types=1、/svr/alist、/svr/notify、/svr/settings/update、/svr/settings/update/online 均 200 且字段与前端读取的一致；/svr/job?pageNum=1&pageSize=20 返回 code 500 not-implemented（如上）；POST /svr/settings/update/online 无头 403、带头 409（非打包构建），与冻结一致。