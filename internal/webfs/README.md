# internal/webfs

`go:embed dist` 把前端构建产物编进 `taosync` 二进制，因此可执行文件单独拷走就能跑，
不依赖工作目录里的 `web/dist`。

这里只放了一个占位 `dist/index.html`，作用是在没有 `web/dist` 的检出里
`go build ./...` 仍然能过。**占位文件不含真实前端**，对着它打开首页只会看到一行提示。

## 构建期把前端产物拷进来

发布构建（后续由构建脚本调用）在 `go build` 之前执行这一条，用真实的 `web/dist` 覆盖占位目录：

```sh
rm -rf internal/webfs/dist && mkdir -p internal/webfs/dist && cp -a web/dist/. internal/webfs/dist/
```

Windows PowerShell：

```powershell
Remove-Item -Recurse -Force internal/webfs/dist -ErrorAction Ignore
New-Item -ItemType Directory -Force internal/webfs/dist | Out-Null
Copy-Item -Recurse -Force web/dist/* internal/webfs/dist/
```

本目录不引用 `web/`，也不在运行时读取磁盘：嵌入是编译期行为。
