# W2 — React 前端一次替换（web/）

- 分支：jusda-cd-d-qinhao/ts-react-web
- 工作区：D:/software/Orca/taosync/ts-react-web
- 基线（冻结 Vue 提交）：4c5c658b61c03e0a76a3857a7c15c9467edb5333
- 范围：仅 web/** 与本文件；未改动 Go/Python 源码，未改仓库根其他文件，未重建 README 截图（只产出截图文件）。

## 构建链

| 项目 | 冻结 Vue | 现在 |
|---|---|---|
| 框架 | Vue 3 + Pinia + Element Plus + vue-router + vue-i18n + @vueuse | React 19 + react-router-dom（HashRouter）|
| 构建 | Vite 7 + @vitejs/plugin-vue + vite-plugin-vue-devtools + sass | Vite 7 + @vitejs/plugin-react（无 devtools）|
| 样式 | SCSS + Element Plus 主题 | 纯 CSS（src/styles/ui.css + 沿用 src/assets/style/css-vars.css）|
| i18n | vue-i18n + YAML | 自建轻量 t()/useT() + 同一份 YAML（@modyfi/vite-plugin-yaml）|
| 测试 | node --test | Vitest（单元/工具/资源键一致性）+ Playwright（真浏览器）|
| 依赖 | 浮动范围 | 全部锁定精确版本，提交 package-lock.json |

已移除：vue、pinia、pinia-plugin-persistedstate、element-plus、@element-plus/icons-vue、vue-router、vue-i18n、@vueuse/core、@vueuse/motion、@vitejs/plugin-vue、vite-plugin-vue-devtools、eslint-plugin-vue、sass、js-cookie、vite.config.js、jsconfig.json、eslint.config.js。
保留：axios、echarts（依赖保留但界面不再用它绘图，见差异 1）、marked（API 密钥指南）。

/svr 开发代理保留（TAO_DEV_PROXY_TARGET，默认 http://127.0.0.1:8023，changeOrigin），dev 端口仍为 18023。

## 路由与身份

哈希路由沿用 #/、#/login、#/home、#/home/task、#/home/task/detail、#/engine、#/notify、#/setting，查询参数（jobId、taskId）原样保留，刷新与前进后退由 HashRouter 提供；带 taskId 的旧链接冷启动直接进入详情页。

- #/（IndexGate）：先用 GET /svr/user 向服务端核验会话，成功后替换到 /home，失败展示“加载失败 / 重试”。
- 受保护路由：业务 code=401 触发“登录状态已过期”确认框并可重新登录；HTTP 401 走传输错误提示，两者提示不同（有 e2e 用例）。
- Cookie：axios.create({ withCredentials: true })，服务端 cookie 由浏览器携带；不再从前端删除 HttpOnly Cookie。
- Accept-Language：每次请求按当前语言注入。
- 业务 code 与 HTTP 状态分离：code=200 交付 data；401 会话失效；500/其它走通知；HTTP 401 不误清会话。
- 登录页原生 form，字段稳定为 name/id = username、current-password，Enter 提交，提交中禁用防重复，密码管理器可识别；记住密码仍走 taosync.login.remembered。
- 旧版显示偏好：语言读 localStorage.lang，主题读 localStorage['vueuse-color-scheme']（auto|light|dark），并写回同名键。

## Playwright 真浏览器套件（本轮新增）

- 入口：npm run test:e2e（= playwright test），配置 web/playwright.config.ts。
- 被测对象：`vite preview` 提供构建产物（与 Go 服务托管的 dist 相同），不连真实后端；/svr/** 全部由 web/e2e/mock.ts 的 page.route 按冻结 code/data/msg 形状应答，可注入慢响应、业务/HTTP 401、保存失败与云端任务状态。
- 视口：desktop 1440x900、narrow 390x844（两个 project，全部用例两边都跑）。

覆盖：

| 验收点 | 用例 |
|---|---|
| 冷启动深链、刷新不白屏 | #/home/task/detail?taskId=123 直接打开 + reload，断言请求带 taskId |
| #/home/task 带/不带 jobId | 带 jobId 显示当前任务与历史；不带显示作业选择 |
| 前进后退 | home → task → detail → 后退 → 前进 |
| 登录自动填充契约 | input[name=username]、input[name=current-password]、autocomplete、Enter 提交 |
| 提交重复 | 登录响应延迟 900ms 时按钮 disabled + aria-busy，且只发出一次请求 |
| 业务 401 vs HTTP 401 | 业务 401 出现“登录状态已过期”对话框；HTTP 401 出现含 401 的 Toast 且不弹会话框 |
| 登录回跳 | 未登录访问详情深链 → /login?redirect=... → 登录后回到该详情 |
| 过滤重置页码 | 第 2 页切分组后回到第 1 页，请求 pageNum=1&groupId=1 |
| 慢响应竞态 | 第 2 页延迟 1500ms，快速切到第 3 页后旧响应不覆盖，行仍是第 3 页 |
| 轮询/刷新保留展开项与页码 | 展开行 + 刷新后仍展开；第 2 页刷新后仍是第 2 页 |
| 设置字段错误 | 非法值保存 → 首个无效字段获得焦点、aria-invalid、错误文案、未发出 PUT |
| 保存后重读服务端值 | 输入 99、服务端保留 45，保存后输入框显示 45 |
| 保存失败 | 服务端 500，Toast 报错且草稿保留 |
| 双语 × 深浅主题 | zh-CN/en × light/dark 各跑 home、setting、login：非空白、html[lang]、html.dark、无 4xx 资源与 pageerror |
| 窄屏 | 无横向整页溢出、底部导航可点且能到达设置页 |
| 云端文件 | 浏览、重命名、非法名拦截、移动、运行中取消（下方第 2 项）|

实测输出（两个 project，共 54 个用例）：

```
npx playwright test --reporter=list
  54 passed (54.3s)
```

截图（固定命名，供后续 README 截图重建；已入库，其余运行产物被 web/test-results/.gitignore 忽略）：

```
web/test-results/screenshots/desktop-login.png
web/test-results/screenshots/desktop-jobs.png
web/test-results/screenshots/desktop-task-detail.png
web/test-results/screenshots/desktop-settings.png
web/test-results/screenshots/narrow-login.png
web/test-results/screenshots/narrow-jobs.png
web/test-results/screenshots/narrow-task-detail.png
web/test-results/screenshots/narrow-settings.png
```

真浏览器这一轮抓到的实际缺陷（已修）：

1. 嵌套对话框每次渲染都重跑“聚焦首个控件”的副作用，内层改名框的焦点被子层外框抢走。
2. 外壳容器复用了旧样式表里的 .page 类（冻结 CSS 里是 justify-content: flex-end 的工具栏行），窄屏下表格被居中推到视口外、展开按钮不可点。改用 .app-page。
3. 分页/展开按钮只有硬编码中文 aria-label，切到英文后备选名仍是中文键名；补 a11y.previousPage/nextPage/expand/collapse/pageSize。
4. 作业列表工具栏按钮的可见文案与行内“详情”重叠，自动化与读屏都难以区分；改为“历史记录”。

## 云端文件管理（本轮新增）

按冻结 controller/storage 的 action 形状接回（仅内置引擎的阿里云挂载，服务端 _requireTaoSync 限制一致）：

| 动作 | 请求 | 说明 |
|---|---|---|
| 浏览 | POST /svr/storage {action:'fileList', engineId, path} | 根为 /<挂载名>，目录可逐层进入，带请求序号防串页 |
| 重命名 | {action:'fileRename', engineId, path, name} | 名称校验（空、.、..、斜杠、控制字符）不通过则不请求 |
| 移动 | {action:'fileMove', engineId, path, destination} | 目标目录用同一 fileList 逐层选择，禁止移入自身子树 |
| 等待 | {action:'fileTask', engineId, taskId, forget:true} 每 500ms | state 2 成功、4/7 失败并显示 error |
| 取消 | {action:'fileCancel', engineId, taskId} | 运行中可取消；关闭对话框/卸载时也会取消在途任务 |

用例：e2e/cloud-files.spec.ts 覆盖浏览 + 重命名（含服务端载荷断言）、非法名拦截、移动、运行中取消，共 4 例 × 2 视口。

## 其余缺口（按用户可见度补齐）

| 项 | 本轮结果 |
|---|---|
| 任务速度折线图 | 已做：当前任务面板按轮询采样绘制 SVG 折线（近 60 个点），显示即时/峰值速度；旧 Vue 是 echarts 状态环形图，本次改为速度折线以满足“速度趋势”诉求 |
| 作业“上一次执行”卡片 | 已做：作业展开区显示状态、执行时间、耗时、成功率、成功/失败条数与大小（字段 lastTask 与冻结一致）|
| 分组批量分配 | 已做：分组管理 → 管理作业 → 搜索/全选/清空 → PUT /svr/job/groups {action:'setGroupJobs', id, jobIds} |
| 关联调度日志 | 已做：GET /svr/job/links?id&page（20/页）查看，单条/全部清空（clearLogs / clearAllLogs），结果与详情按原值展示 |
| API 密钥长指南 | 已做：恢复冻结 api-key.md / api-key.en.md，marked 渲染，随语言切换 |
| 远程目录树选择（smb/sftp/aliyun 根路径）| 未做：仍为手填 + 本地浏览按钮；SMB 设备/共享探测与 SFTP 连接测试可用 |

## 移动专用视图退役

mobile.vue、taskMobile.vue、taskDetailMobile.vue 及 useMediaQuery 的按宽度二选一全部分发删除。所有宽度共用同一路由、状态与动作；窄屏只做布局适配（侧栏变底部标签栏、表格容器横向滚动、长路径换行、原生可聚焦控件），并用窄屏 e2e 断言无整页横向溢出、底部导航可达。

## 与冻结 Vue 行为的有意差异及依据

1. **图表实现**：冻结 Vue 用 echarts 画关联图（canvas）与任务状态环形图；现在关联图复用冻结的 utils/jobLinkGraph.js 布局结果渲染为 SVG，任务侧改为速度折线（SVG 采样）。依据：数据同源、可断言可读屏（canvas 对无障碍与截图对比都不友好）、不引入 canvas 依赖运行时代价；冻结布局算法逐行保留，视觉语义一致。
2. **登录回跳用 redirect 查询参数**：冻结 Vue 登录成功一律 router.replace('/home')；现在受保护路由未登录时跳 /login?redirect=<站内路径含查询>，成功后回跳。依据（已核对冻结后端）：controller/、common/commonService.py、main.py 中没有 redirect 相关参数或校验，服务端登录只读取 userName/passwd（POST /svr/noAuth/login）；redirect 只存在于前端哈希路由的查询串里，从不发给 /svr，因此不存在“服务端强制原参数名”的兼容问题，且只接受站内路径（拒绝 // 与 /login 自身）。
3. **#/home/task 无 jobId 时给作业选择**：冻结 Vue 该状态下任务列表为空（getTaskList 直接 return）。现在同路由提供作业下拉，选中后写入同一个 ?jobId= 查询（不新增服务端参数、不新增路由）。依据：旧书签与深链行为不变，只是把“空白页”变成可继续操作的入口。

## 自测（真实执行）

```
cd web
npm ci                      → 锁文件全新安装
npm run build               → tsc --noEmit 0 error + vite build 成功
npm test                    → 10 个测试文件 41 个用例通过（含 i18n 资源键一致性）
npm run test:e2e            → 54 passed (54.3s)，desktop + narrow 两个 project
npx tsc --noEmit            → 0 errors（含 e2e 与 playwright.config.ts）
```

dist/ 为纯静态产物（index.html、assets/*.js/css、字体与登录图、logo.png、logo-128-128.png、alist.svg、notify/*.png），无 require(、无 process.env，Go 服务可直接托管，运行期不需要 Node。
