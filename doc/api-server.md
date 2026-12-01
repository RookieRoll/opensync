# 独立 API 服务与更新元数据（Go）

`cmd/taosync-api` 是独立部署的公共 API 服务，只做三件事：发布客户端校验更新包所需的静态元数据、
接收匿名同步统计、提供阿里云授权会话。**构建授信登记（trust registry）已退役**：没有推送端点，
也不再有在线写入的 `trust.db`。

## 1. 端点

| 端点 | 说明 |
|---|---|
| `GET /`、`GET /index.html` | 极简说明页，只列出三份元数据的链接（不含任何清单内容） |
| `GET /logo.ico` | 图标（`go:embed`） |
| `GET /latest.json` | 最新正式版 + 下载目录 |
| `GET /auth.json` | 正式版清单 |
| `GET /auth-dev.json` | 开发版清单 |
| `GET /v1/stats`、`POST /v1/stats` | 匿名累计统计 |
| `GET /health` | 健康检查 |
| `POST /v1/aliyun/sessions` 等 | 阿里云授权会话（创建 / 查询 / 领取 / 回调 / 刷新） |

已退役：`GET /v1/trust/manifest`、`POST /v1/trust/manifest`（现为 404）。

## 2. 元数据从哪来

三份文件由发布链生成（`.github/workflows/publish-auth.yml` → `scripts/publish-release-meta.sh`），
提交到 `auth` 分支并由 `auth-pages.yml` 部署到 GitHub Pages，同时是客户端读取的固定地址。
服务端不再自行生成，只按启动时读到的字节原样返回：

```
data/
  config.yaml
  release-metadata/
    latest.json
    auth.json
    auth-dev.json
  sync-stats.db          # 匿名统计
  trust.db               # 已停用，保留不删
```

- 这个目录是**可选**的，内容由发布链生成（`publish-auth.yml` → `scripts/publish-release-meta.sh`
  写入 `auth` 分支 → `auth-pages.yml` 部署）。全新部署不必先拷任何文件：目录不存在或缺少某个
  文件时，服务照常启动，缺的那一路返回冻结语义的空清单（`entries: []`、`versions: []`），
  启动日志按文件记一条 `level=WARN ... serving an empty manifest`。
- 文件存在但内容损坏（JSON 无法解析、字段非法）仍然**启动失败**——那是部署故障，不能当空清单。
- 上线新版本时的可选流程：把 `auth` 分支上的三份文件同步到 `release-metadata/` 再重启服务。

## 3. 旧 `trust.db`

构建授信登记退役后，服务不再打开 `data/trust.db`：既不建库、不补列、也不写入。
文件本身**保留在原处供回退**，需要清理时手工归档或删除即可。已发布的客户端只读取三份静态
元数据，不依赖该数据库。

## 4. 配置

`data/config.yaml` 的 `server`、`aliyun` 两段与冻结实现一致；授信推送用的 `trust.api_key`
已删除，写了也会被忽略。`README` 中的部署说明不再需要配置推送密钥。
