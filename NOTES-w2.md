# W2 — React 前端一次替换（web/）

- 分支：jusda-cd-d-qinhao/ts-react-web
- 工作区：D:/software/Orca/taosync/ts-react-web
- 基线（冻结 Vue 提交）：4c5c658b61c03e0a76a3857a7c15c9467edb5333
- 范围：仅 web/** 与本文件；未改动 Go/Python 源码，未改仓库根其他文件。

## 构建链

| 项目 | 冻结 Vue | 现在 |
|---|---|---|
| 框架 | Vue 3 + Pinia + Element Plus + vue-router + vue-i18n + @vueuse | React 19 + react-router-dom（HashRouter）|
| 构建 | Vite 7 + @vitejs/plugin-vue + vite-plugin-vue-devtools + sass | Vite 7 + @vitejs/plugin-react（无 devtools）|
| 样式 | SCSS + Element Plus 主题 | 纯 CSS（src/styles/ui.css + 沿用 src/assets/style/css-vars.css）|
| i18n | vue-i18n + YAML | 自建轻量 t()/useT() + 同一份 YAML（@modyfi/vite-plugin-yaml）|
| 测试 | node --test | Vitest（保留原断言，新增 i18n 键一致性测试）|
| 依赖 | 浮动范围 | 全部锁定精确版本，提交 package-lock.json |

已移除：vue、pinia、pinia-plugin-persistedstate、element-plus、@element-plus/icons-vue、vue-router、vue-i18n、@vueuse/core、@vueuse/motion、@vitejs/plugin-vue、vite-plugin-vue-devtools、eslint-plugin-vue、sass、js-cookie、vite.config.js、jsconfig.json、eslint.config.js。

保留：axios（统一 API 客户端底层）、echarts（依赖保留，图表渲染改为 SVG，见差异说明）、marked（依赖保留）。

/svr 开发代理保留（TAO_DEV_PROXY_TARGET，默认 http://127.0.0.1:8023，changeOrigin），dev 端口仍为 18023。

## 路由与身份

哈希路由沿用 #/、#/login、#/home、#/home/task、#/home/task/detail、#/engine、#/notify、#/setting，查询参数（jobId、taskId）原样保留，刷新与前进后退由 HashRouter 提供；带 taskId 的旧链接冷启动直接进入详情页（受保护路由先核验会话再渲染）。

- #/（IndexGate）：先用 GET /svr/user 向服务端核验会话，成功后替换到 /home，失败展示“加载失败 / 重试”，与冻结实现一致。
- 受保护路由：业务 code=401 触发“登录状态已过期”确认框，确认后跳 /login?redirect=<当前页面含查询参数>；登录成功后回跳该目标（默认 /home），redirect 只接受站内路径。
- Cookie：axios.create({ withCredentials: true })，服务端 tao_sync / __Host-tao_sync 由浏览器自动携带；不再从前端删除 HttpOnly Cookie（冻结实现里的 js-cookie 删除对 HttpOnly 无效）。
- Accept-Language：每次请求按当前语言注入（zh-CN / en）。
- 业务 code 与 HTTP 状态分离：code=200 交付 data；code=401 走会话失效；code=500 与其它 code 走通知；HTTP 层 401（无效 Authorization）走网络错误通道提示，不会误清会话。
- 登录页使用原生 form，字段稳定为 name/id = username、current-password（autocomplete 同步），Enter 直接提交，密码管理器可识别；“记住密码”仍走 taosync.login.remembered。
- 旧版显示偏好：语言读 localStorage.lang（非法值回落 zh-CN），主题读 localStorage['vueuse-color-scheme']（auto|light|dark，非法值回落 auto），并写回同名键，升级用户设置不丢。

## 页面完成度

| 路由 | 实现 | 缺口 |
|---|---|---|
| #/ | 会话核验 → /home；失败重试；语言/主题切换 | — |
| #/login | 登录（记住密码、Enter 提交、回跳）、重置密码（用户名+密钥+两次新密码）；错误定位到字段并聚焦首个无效项 | — |
| #/home | 作业列表（分组筛选+计数、分页与每页条数持久化、展开明细、立即执行/启停/删除、执行全部、启用/禁用全部、刷新）、新建/编辑作业（引擎、源/目标路径选择、目标路径多选、分组、同步方式、源目录模式、目标/源扫描缓存与间隔、调用方式 区间/cron/仅手动、排除规则、文件大小过滤、启停）、分组管理（新建/改名/删除）、作业关联图（SVG 关系图 + 关联规则增删改，含条件/延迟） | 分组批量分配作业界面（逐作业 groupId 可改，assignJobs/setGroupJobs 未做界面）；关联调度日志查看/清空未做界面 |
| #/home/task | 当前任务轮询（610ms，卸载或换作业即取消）、总量/完成/运行/等待与平均速度、整体进度、剩余时间、中止作业、按状态查看任务项（客户端分页，保留展开项）、作业历史任务列表（服务端分页）、删除历史、重试全部失败、跳详情；无 jobId 时提供作业选择 | 速度折线图未绘制，仅数字指标 |
| #/home/task/detail | 任务项列表（状态/类型/传输方式过滤、服务端分页、每页条数持久化）、展开明细、单文件重试与重试状态、重试全部、重试轮询刷新、AbortController 取消旧请求 | 冻结版的重试进度条以文本状态呈现 |
| #/engine | OpenList 引擎增删改（地址/备注/令牌，编辑时令牌留空表示不改）、复制并发、目录（挂载）管理增删改、驱动类型 local/smb/ftp/sftp/aliyun/crypt 及各自配置项、本地目录浏览选择、SMB 设备/共享探测、SFTP 连接测试、阿里云扫码授权（start/poll） | 云端文件管理（fileList/fileMove/fileRename/fileCancel）未实现，界面显式提示“未实现”；远程目录树选择退化为手填 + 本地浏览 |
| #/notify | 通知提供方列表、启用开关、增删改、测试通知；按方式（自定义/serverChan/钉钉/企业微信/Lark/高级自定义/Bark/PushPlus/PushDeer）给出对应参数字段 | 参数区为纯表单，未内置冻结版逐项帮助文案 |
| #/setting | 账户（用户名）、改密、同步配置（任务记录保留、超时、源全量比对周期、阿里云授权服务地址、匿名统计）保存后重读服务端值、HTTPS（启用/端口/证书链/私钥/清除）、两类 API 密钥（general/execute：启用/重置/停用，明文仅展示一次并可复制）、程序更新（版本、检查更新、可用版本、在线更新、手动上传、状态轮询） | 冻结的 API 密钥使用指南（marked 长文档）未渲染 |

## 移动专用视图退役

views/pages/home/mobile.vue、taskMobile.vue、taskDetailMobile.vue 及 useMediaQuery 的“按宽度二选一”分发全部删除。所有宽度共用同一路由、状态与动作；窄屏（max-width: 768px）仅做布局适配：侧栏变底部标签栏、表格容器横向滚动、长路径允许换行、控件均为可聚焦原生元素（button/input/select，含 :focus-visible 轮廓），触控目标不小于 44px。

## 与冻结 Vue 行为的有意差异

1. 作业关联图与速度图不再使用 echarts 画布，改用 SVG（关联图复用 utils/jobLinkGraph.js 的布局结果）；速度图未绘制，仅保留数值指标。
2. 登录后的回跳目标由 redirect 查询参数实现（冻结版一律回 /home）。
3. 组件库换成自建轻量组件（无 Element Plus），因此没有其分页器/树控件样式；路径选择改为“面包屑 + 目录列表 + 就地新建子目录”的浏览器，语义等价（可选择当前目录、可创建子目录）。
4. #/home/task 无 jobId 时提供作业下拉选择（冻结版为空白列表）。
5. 前端不再尝试删除 Cookie（HttpOnly 无法从前端删除）。
6. utils/jobLinkGraph.js、utils/programUpdate.js 保留为 JS（allowJs、checkJs:false），逻辑逐行保留，以保证与冻结行为一致。

## 自测（真实执行）

```
cd web
npm ci            → added 146 packages（锁文件全新安装；仅 esbuild postinstall 沙箱提示）
npm run build     → tsc --noEmit 通过 + vite build 成功
npm test          → Test Files 10 passed (10) / Tests 41 passed (41)
npx tsc --noEmit  → 0 errors
```

dist/ 内容：index.html、assets/index-*.js、assets/index-*.css、assets/*.ttf、assets/*.jpg、logo.png、logo-128-128.png、alist.svg、notify/0..8.png；产物无 require(、无 process.env 引用（纯静态，Go 服务可直接托管，不需要 Node）。

## 未完成清单

1. 云端文件管理（引擎页 fileList/fileMove/fileRename/fileCancel）——界面显式标注未实现。
2. 分组批量分配作业（assignJobs/setGroupJobs）与关联调度日志（GET /svr/job/links?id=、clearLogs/clearAllLogs）——未做界面。
3. 任务速度折线图、作业“上次运行”卡片未绘制。
4. 未搭建 Playwright 冒烟（缺浏览器二进制，且不连真实实例）；因此“桌面+窄屏真实浏览器走查”未完成，只做了构建/类型/单测与 DOM 语义检查。
5. SMB/SFTP/阿里云根目录树选择退化为手填 + 本地浏览，未做远程目录树。
6. API 密钥使用指南的长文档未渲染。
