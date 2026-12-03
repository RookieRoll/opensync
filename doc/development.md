# 开发与检查

后端使用 Go，前端使用 React、TypeScript 和 Vite。Go 版本以 `go.mod` 为准；前端建议使用 Node.js 22.12 或更高版本。

## 本地启动

在仓库根目录启动后端，使用独立数据目录：

```sh
go run ./cmd/opensync --data ./data-local
```

另开终端，在仓库根目录启动前端：

```sh
npm --prefix web ci
npm --prefix web run dev
```

访问 `http://127.0.0.1:18023`。前端将 `/svr` 请求代理到后端 `8023` 端口。默认用户名为 `admin`，首次随机密码见后端日志。

`data-local/` 已被 Git 忽略。它包含真实数据库和密钥；测试不得读取此目录，也不得依赖已经初始化的开发环境。

## 后端检查

在仓库根目录执行，Bash 入口与 CI 保持一致：

```sh
go build ./...
go vet ./...
bash scripts/run-backend-tests.sh --race
```

隔离测试入口为 `cmd/opensync-testrun`，每包在独立临时目录下运行，并检查残留文件和空跑。Windows 没有 Bash 时可运行 `go run ./cmd/opensync-testrun --race`；竞态检查需要可用的 C 编译器。

仅做不含竞态检测的本地检查时运行 `go run ./cmd/opensync-testrun`，不能把该结果当作 CI 的竞态检查结果。

## 前端检查

```sh
npm --prefix web test
npm --prefix web run build
```

浏览器测试命令见 [前端说明](../web/README.md)。新 UI 文案须同时提供简体中文和英文。修改前后端契约时，同步检查浏览器测试中的请求样本。

## 维护入口

- [静态资源嵌入及跨平台构建](../internal/webfs/README.md)
- [Docker 部署及 Docker Hub 发布](deployment.md)
- [后端结构与同步约定](architecture.md)
- [独立 API 服务](api-server.md)

兼容性样本保留在 `testdata/`，用途见各目录说明，不得用本地运行数据库替换。
