# 桌面逐页对照

本次仅核对桌面，不纳入移动端。覆盖当前保留的全部页面路由，并检查下面列出的详情、弹窗及条件表单。结论是完成这一轮逐页比较和已发现差异的修正，不是逐像素相同、全部数据组合或全部后端功能的一比一认证。

## 对照依据

- 用户提供的原版截图，以及只读的历史桌面截图。
- 在独立临时目录运行 `7e895ed^` 的原版 Vue 前端。它与 `0c916e1^` 的视图目录没有差异；用实际渲染结果核对，避免仅根据印象重写。
- 原版和 React 使用同一个独立 Go 验证实例，桌面成对截图采用 1920×1080。原版仍显示的阿里云盘、匿名统计、在线更新按用户要求继续删除，不为还原外观恢复。
- 中文浅色、英文深色覆盖主页面及详情；表单另行检查中文显示、翻译键和焦点。未对每一个弹窗做语言×主题×数据状态的全组合验证。

## 页面与弹窗清单

| 页面 | 实际比较范围 | 本轮修正与结果 |
| --- | --- | --- |
| 作业管理 `/home` | 工具栏、表头展开、目录色块、行内属性、分组栏、分页 | 对齐列宽、恢复分组标签和计数；全部展开保留在表头 |
| 新增/编辑作业 | 双列表单；间隔、Cron、仅手动；大小过滤、排除规则、来源/目标选择 | 调度字段分行；数值与单位同行；大小边界分列；排除规则改为输入与新增按钮同行 |
| 作业目录选择 | 懒加载树、选中、子目录创建 | 沿用前轮真实临时目录验证；不允许在合成根节点创建目录 |
| 分组管理 | 列表、新增、行内重命名、管理分组作业 | 恢复单弹窗的列表/分配视图；支持名称、ID、来源目录搜索；过滤选择不会丢弃其他已勾选项 |
| 作业关联 | 总览、节点/连线选择、编辑、新增、目标多选、调度日志 | 恢复 SVG 关联图、缩放/平移和上下游高亮；表单、日志分别显示，取消额外的嵌套日志弹窗 |
| 作业详情 `/home/task?jobId=…` | 空闲/历史任务、统计展开、运行中显示 | 运行指标恢复三行四列、原版半环图及五个状态页签；运行状态使用浏览器显示样本 |
| 文件详情 `/home/task/detail?taskId=…` | 真实成功文件、路径展开、多文件样本、筛选和分页布局 | 统一展开表头、状态与操作位置；修复英文统计把单复数两种译文同时显示的问题 |
| 引擎管理 `/engine` | 内置引擎、添加 AList、目录管理、并行复制数 | 恢复原版卡片列宽规则；删除额外刷新按钮；对照创建/编辑弹窗 |
| 目录新增/编辑 | 本地、SMB、FTP、SFTP、加密目录 | 逐个查看字段、认证方式、警告及按钮；补齐加密目录两条提示和新建 SFTP 测试按钮禁用条件 |
| 本地/远程目录相关弹窗 | 本地浏览、节点创建、远程浏览、SMB 设备/共享列表 | 本地浏览沿用真实验证；远程和 SMB 条件弹窗沿用前轮截图/源码检查，未重新连接真实服务器 |
| 通知配置 `/notify` | 空列表、有配置卡片、全部九种方式 | 恢复卡片状态文字及编辑/启禁用/测试/删除；默认值、字段顺序、pushPlus 模板选择和提供方说明链接对齐 |
| 通知新增/编辑 | 自定义、Server酱、钉钉、企业微信、Lark、高级自定义、Bark、pushPlus、PushDeer | 九种表单逐个与原版截图比较；补必填校验，切换方式清除前一种方式的错误提示 |
| 系统设置 `/setting` | 同步配置、配置项展开、HTTPS、API 密钥、程序手动更新说明 | 对齐配置页脚、行距、HTTPS 标题内端口和双列证书选择；账户编辑保留在页头，移除重复卡片 |
| HTTPS 条件表单 | 开关、上传/手动输入、格式提示、保存状态 | 恢复拖放图标和点选样式；仅有证书而没有私钥时禁用首次启用保存；未实际启用 TLS |
| API 密钥 | 状态行、重置入口、说明、一次性展示框 | 恢复开关与状态行、640px 使用说明、一次性密钥框；显示框用假密钥，不生成或重置真实密钥 |
| 页头账户 | 用户名、密码弹窗、退出入口 | 对照宽度和标签；Tab 循环限制在弹窗内；关闭恢复焦点 |
| 登录 `/login` | 左侧卡片、语言/主题、密码显示、重置密码 | 恢复原版背景与卡片位置；密码显示按钮和输入标签本地化；重置框恢复宽度和字段顺序 |
| 通用确认框 | 取消、Escape、与目录弹窗叠层 | 默认焦点在取消；关闭上层时保留下层。未确认执行删除、修改密码或升级 |

## 已实际操作检查

- 分配作业：先选一个作业，按另一个作业的来源目录过滤并全选，清除搜索后两个选择均保留；没有保存分配。
- 通知必填校验：企业微信缺少企业 ID、应用 ID、Secret 时显示三项错误，焦点回到第一项，写请求数为零。自定义空请求地址同样阻止提交。
- 通知卡片测试：使用浏览器内假配置和假请求适配器；发出的测试载荷不含保存标志，保留该配置的参数。没有真实推送消息。
- HTTPS 文件输入：浏览器内构造假 PEM 文件，选择后显示文件名；缺少私钥时保存仍禁用，没有提交或写入证书。
- 密码显示：假密码由 password 切换为 text，按钮的 `aria-pressed` 同步变化；没有登录、存储或修改账户密码。
- 弹窗键盘：Tab 从最后一个按钮回到关闭按钮；Escape 关闭并恢复账户按钮焦点；重置密码空提交聚焦用户名。
- 本轮创建的空测试分组和作业关联规则已删除；浏览器假请求适配器通过重载清除。没有修改用户的 `data-local/`。

## 截图证据

截图保存在本机会话的 `opensync-desktop-audit/captures/` 下，路径前缀为：

`C:/Users/chinasoft.h.qin/AppData/Roaming/orca/chat-scratch/addfe96a6f25ad1d02611be76e252b16/`

`original-*` 是原版，`react-*` 是迁移版。带 `final` 的截图用于记录对应修正后的复查；未带该标记的部分截图是修正前的发现依据，不应当作最终状态。

| 对照组 | 证据命名 |
| --- | --- |
| 作业及编辑 | `original-home`、`react-home-final`、`original-job-create`、`react-job-create-final`、`original-job-cron`、`react-job-cron-final` |
| 分组及关联 | `original-groups`、`react-groups-final`、`original-group-jobs`、`react-group-jobs-final`、`original-links`、`react-links-final`、`original-link-edit`、`react-link-edit-final`、`original-link-logs`、`react-link-logs` |
| 任务/文件 | `original-history`、`react-history`、`original-files`、`react-files`、`original-files-many`、`react-files-many-final`、`original-running`、`react-running-final` |
| 引擎/目录 | `original-engine`、`react-engine-final`、两侧 `engine-create`、`mounts`、`mount-new`、`mount-smb`、`mount-ftp`、`mount-sftp`、`mount-crypt`；加密警告复查 `react-mount-crypt-final` |
| 通知 | 两侧 `notify-0` 至 `notify-8`；修正后 `react-notify-1-final`、`react-notify-3-final`；有配置卡片两侧 `notify-populated` |
| 设置/账户 | 两侧 `setting`、`https`、`api-help`、`username`、`password`；修正后 `react-https-final`、`react-api-help-final` |
| 登录/重置 | `original-login`、`react-login-final`、`original-reset`、`react-reset-final` |
| 英文深色 | 两侧 `en-dark-*` 主页面与两个详情页；React 修正后 `en-dark-final-*`。原版登录返回时会重置语言/主题，该张不作为英文深色成对证据 |

## 检查结果及边界

- `npm test`：12 个测试文件、35 项通过，包含英文计数译文回归。
- `npm run build`：TypeScript 检查与生产构建通过。主包仍有 Vite 超过 500kB 的提示，本轮未扩大范围做打包拆分。
- 浏览器通过 Orca 实际打开和操作；未运行 Playwright 全量 E2E。本轮未改 Go 后端，未重跑后端全套检查。
- 原生下拉框/复选框、字体抗锯齿及少量字距仍与 Element Plus 有差异；没有宣称逐像素复刻。
- 没有真实远程文件服务或通知凭据，未验证 SMB/FTP/SFTP、外部 AList 和通知投递的完整集成；SMB 共享枚举后端不支持的问题未在本轮解决。
- 程序上传更新受当前开发部署限制，检查入口和说明；没有上传可执行文件或重启进程。没有验证账户变更、真实密钥轮换和 TLS 启用。
- 已移除的 Android、阿里云盘、匿名统计和在线更新不属于保留功能对照范围。

## Modern Web Guidance

- 我采用了 “Manage focus correctly to and from updated content”：弹窗约束 Tab 焦点，并在关闭后恢复焦点。
- 我采用了 “Connect Labels Programmatically”：输入标签与控件关联，密码显示按钮提供中英文可访问名称。
