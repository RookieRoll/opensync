# opensync 前端资源

Go 编译器通过 `go:embed dist` 把 `internal/webfs/dist/` 的内容嵌入 `opensync` 可执行文件。部署时只需分发编译好的程序，前端页面由程序直接提供。

## 构建带 React 界面的程序

在仓库根目录使用 Bash 执行以下命令。示例构建 Linux x86-64 程序。

```sh
npm --prefix web ci
npm --prefix web run build
bash scripts/build-go.sh --target linux/amd64 --out build/linux-amd64 \
  --version "$(head -n 1 version.txt | cut -d, -f1 | tr -d '\r')" --web-dist web/dist
```

输出文件为 `build/linux-amd64/opensync-<版本>-linux-amd64`。构建 Windows x86-64 版本时，将目标改为 `windows/amd64`、输出目录改为 `build/windows-amd64`，即可得到 `build/windows-amd64/opensync-<版本>-windows-amd64.exe`。

构建脚本在编译前把 `web/dist/` 复制到嵌入目录，结束时恢复该目录。仓库自带的 `dist/index.html` 是占位页，方便在尚未构建 React 前端时运行 Go 测试。直接在这样的检出目录执行 `go build ./cmd/opensync`，程序首页会显示占位提示。
