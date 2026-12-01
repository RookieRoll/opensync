# 镜像与部署说明（Go 服务）

## 主服务镜像 `dr34m/tao-sync`（Dockerfile）

构建阶段：

1. `node:22-alpine`（stage `web`）：`npm ci` 后 `npm run build`，产出 `/web/dist`。
2. `golang:1.27`（stage `builder`）：先 `go mod download`，再把 `/web/dist` 拷到静态嵌入目录
   `internal/webfs/dist`，最后 `CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${...}`
   `go build -trimpath -ldflags "-s -w" ./cmd/taosync`（arm 平台按 `TARGETVARIANT` 映射 `GOARM`）。
3. `alpine:3.23`（运行阶段）：只保留 `ca-certificates`、`tzdata` 与 `/app/taosync` 二进制。
   无 Node、无 Python、无前端源码、无 shell 之外的多余运行时。

运行时约定（与旧镜像一致）：数据目录 `/app/data`（VOLUME），HTTP `8023`，HTTPS `8025`。
镜像只设置 `TZ=Asia/Shanghai`；Python 时代默认设置的 `TAO_*` 环境变量不再设置，Go 服务读取
`data/config.yaml`（apiServer 已明确该路径；主服务配置文件路径由 `internal/config` 决定，
本轮未在本地运行验证）。

镜像架构：`linux/amd64`、`linux/arm64`、`linux/arm/v7`、`linux/386`、`linux/arm/v6`、
`linux/s390x`、`linux/ppc64le`（含 `dev-test` 的版本只构建 `linux/amd64`，与改造前一致）。

### linux/386 的运行状态

`linux/386` 制品可构建（本轮已实测 `CGO_ENABLED=0 GOARCH=386` 交叉编译通过）。但它**在默认安全
保护下的运行状态为“未验证”**：本机 docker daemon 26.1.4（client 20.10.9）、内核 5.4.278 下的四组
对照是——默认 seccomp 崩、moby v28 官方 default profile 崩、在 amd64 容器里运行同一个 386 二进制
同样崩、只有 `seccomp=unconfined` 通过。

因此这里不给出“最低 Docker 版本”“从某版本起可运行”之类的结论，也不把
`--security-opt seccomp=unconfined` 写成部署默认或推荐做法（它只是本次故障定位手段）。需要 386
运行保证时，请在受支持的 Docker/独立 runner 上复核，本轮未验证，复现命令形状如下：

```sh
# 默认安全保护（预期复现失败，本轮未执行）
docker run --rm -it --platform linux/386 <镜像> /app/taosync

# 对照定位（不是部署建议，本轮未执行）
docker run --rm -it --platform linux/386 --security-opt seccomp=unconfined <镜像> /app/taosync
```

证据位置：协调者 orca_session_id:8b16796a-28e9-4863-aa14-08baf47aac00 提供的上述四组本机实测记录；
本工作区未重复复现（本机无 buildx，无法本地构建/运行 386 镜像）。

## apiServer 镜像 `dr34m/tao-sync:api-server`（apiServer/Dockerfile）

- 构建上下文是**仓库根目录**（Go 阶段需要 `go.mod`、`cmd/taosync-api`、`internal/**`）。
- `golang:1.27` 阶段 `CGO_ENABLED=0` 编译 `cmd/taosync-api`；运行阶段只留 `/app/taosync-api`。
- `logo.ico` 已由 `go:embed` 打进二进制，镜像内不再拷贝该文件。
- 三份更新元数据（`latest.json`、`auth.json`、`auth-dev.json`）由发布链生成（`auth` 分支 →
  Pages，同时是客户端读取的地址），服务启动时从配置目录下的 `release-metadata/` 只读加载。
  该目录**可选**：没有拷进来时服务照常启动，三个端点返回空清单（`entries: []`）并在启动日志
  记一条 warning；只有文件存在但内容损坏才会启动失败。
- 旧 `data/trust.db`（构建授信登记库）不再被读取或写入：文件保留在原处，可手工归档。
- 端口 `8030`，数据目录 `/app/data`，配置 `data/config.yaml`。

## 构建入口

- 11 个目标的交叉构建（windows/darwin/linux）由 W1 拥有的入口提供，工作流与发布流程只调用它：
  `scripts/build-go.sh --target <goos>/<goarch>[/<goarm>] --out <dir> --version <ver> --web-dist <dir>`。
  产出 `<dir>/taosync`（windows 为 `taosync.exe`）。详见 `NOTES-w5.md` 第 6 节。
- 发布工具（校验清单、collect/split、R2 推送）调用 `go run ./cmd/taosync-release ...`，尚未落地，
  调用形式与 TODO 见 `NOTES-w5.md` 第 6 节。
