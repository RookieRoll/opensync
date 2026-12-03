# Docker 部署与构建发布

## 本地构建和运行

在仓库根目录执行：

```sh
docker build -t opensync:local .
docker run -d --name opensync --restart unless-stopped \
  -p 8023:8023 -v ./opensync-data:/app/data opensync:local
```

访问 `http://127.0.0.1:8023`，默认用户名为 `admin`，首次随机密码见 `docker logs opensync`。保留数据卷以保存配置、任务记录和密钥。

主服务配置为 `/app/data/config.ini`，文件中的配置优先于 `TAO_*` 环境变量。同步宿主机文件时额外挂载目录，例如 `-v /mnt/photos:/storage/photos`，然后在界面选择 `/storage/photos`。数据目录和程序目录不能用作同步目录。

需要 HTTPS 时额外映射 `8025:8025`，再在系统设置中配置证书。

## 发布到 Docker Hub

1. 登录 Docker Hub，在自己的命名空间下创建 `opensync` 仓库。
2. 在 Docker 账户设置的 Personal access tokens 中生成允许推送镜像的 Token。
3. 进入 GitHub 仓库 **Settings → Secrets and variables → Actions**，配置：

| 位置 | 名称 | 值 |
| --- | --- | --- |
| Variables | `DOCKERHUB_USERNAME` | Docker Hub 用户名，不是邮箱 |
| Variables | `DOCKERHUB_REPOSITORY` | `opensync`，仅填仓库名 |
| Secrets | `DOCKERHUB_TOKEN` | Docker Hub Token |

未设置 `DOCKERHUB_USERNAME` 时跳过镜像发布。用户名与镜像命名空间使用同一个变量。

主服务由 `.github/workflows/build.yml` 构建。在 `main` 更新 `version.txt` 会触发，也可手动运行「构建」工作流。只有版本文件的第一行有效：

```text
v1.0.0,latest
```

第一个值为程序版本，后续值是额外 Docker 标签。验证版例如 `v1.0.0-dev-test-build1`；带预发布后缀的版本不能使用 `latest`。

镜像地址为 `DOCKERHUB_USERNAME/DOCKERHUB_REPOSITORY:标签`。含 `dev-test` 的版本只构建 `linux/amd64`；其他版本的镜像架构由工作流中的 `DOCKER_PLATFORMS` 定义。

独立 API 服务由 `.github/workflows/buildApiServer.yml` 构建，复用同一组配置，标签固定为 `api-server`。它在 `main` 的 `apiServer/version.txt` 变化时触发，也支持手动运行。

## 构建与备份

主服务 Dockerfile 分为三阶段：Node.js 构建前端并注入版本；Go 嵌入静态资源并以 `CGO_ENABLED=0` 编译和注入版本；Alpine 运行镜像保留可执行文件、CA 证书和时区数据。运行时无需 Node.js 或 Go，默认时区为 `Asia/Shanghai`。

升级前备份完整数据目录。拉取新镜像后，用原端口、目录映射和配置重建容器。降级时同时恢复旧镜像及对应的数据备份。

`data/secret.key` 保护已保存的凭据，也用于重置账户密码，应随数据库备份。加密备份使用的密钥还需单独保存。

- [跨平台程序构建](../internal/webfs/README.md)
- [本地开发与检查](development.md)
- [独立 API 服务](../apiServer/README.md)：构建上下文为仓库根目录，使用 `apiServer/Dockerfile`，配置为 `data/config.yaml`，端口为 `8030`。
