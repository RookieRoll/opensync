# NOTES-W5 · Android/移动端退役 + 构建与发布链路 Go 化

## 1. 工作区与提交

- 工作区：`D:/software/Orca/taosync/ts-retire-build`（独立 worktree，未触碰 D:/Study/taosync 与 gar / gar-semcheck）
- 分支：`jusda-cd-d-qinhao/ts-retire-build`
- 基线：`4c5c658b`（冻结提交，未改写历史）
- 提交（切片）：`8ccef76` Android 退役 / `7ee0863` Dockerfile / `1dee7f5` workflow / 文档提交（本文件与 doc/*.md）

## 2. 删除清单与保留理由

| 删除项 | 类别 | 理由 |
|---|---|---|
| `main_android.py` | Android 入口（p4a Activity 壳） | 方案点名的移动端入口 |
| `service/main.py` | Android 前台服务入口（8023 + 8024 日记/重设页内联） | 方案点名的移动端入口；8024 专用页随之消失 |
| `service/system/androidShell.py` | Android 壳 WebView 令牌/JS 桥 | 仅被已删除文件与 Android 专测引用（已核对 import 方） |
| `android_src/com/github/taosync/ApkInstaller.java` | APK 暂存安装 Java 类 | 方案点名的 ApkInstaller |
| `buildozer.spec` | Android 打包配置 | 方案点名退役 |
| `taoSync.spec` | PyInstaller 打包配置 | 构建入口 Go 化，PyInstaller 退役 |
| `logo_foreground.png`、`logo_background.png` | 自适应图标 | 仅被 `buildozer.spec` 引用；通用 `logo.png`/`logo.ico`/`logo.svg` 保留 |
| `test/test_android_webview_tabs.py`、`tests/test_android_local_reset.py` | Android 专测 | 方案点名退役 |
| `locales/{zh_CN,en}.yaml` 的 `android_shell_*`（各 17 项） | Android 专用语言项 | 唯一引用文件已删除；中英同步删除，YAML 解析与键数一致（各 165 项） |
| `dockerfiles/{python,pyinstaller,pipReq,alpine}.Dockerfile`、`pipReq.Dockerfile.dockerignore`、`verify_requirements_lock.py` | Python 镜像链 | 方案要求退役 buildPython/buildPyinstaller/buildPipReq 与旧 Alpine Python 基础镜像依赖 |
| `.github/workflows/build{Python,Pyinstaller,PipReq,Alpine}.yml` | Python 镜像链工作流 | 同上 |

**保留并说明（未删）**：`common/androidPaths.py`、`service/system/androidUpdater.py`。这两个文件虽属移动端，
但仍被冻结实现 `controller/updateController.py`（`from service.system import androidUpdater`）与
`service/system/programUpdate.py` 引用；本切片边界明确不改 `controller/`、`service/` 业务代码，删除会让
旧实现启动即 ImportError，破坏“参照与回退依据”。退役前提已写入第 8 节待退役清单。

其余未删除项（`main.py`、`controller/`、`service/`、`mapper/`、`common/`、`apiServer/`、`test/`、`tests/`、
`requirements*.txt`、`locales/*.yaml`、`web/**`）按业主口径本轮保留，只从构建/运行/发布链路解除引用。

## 3. 两个镜像的构建阶段结构

主服务 `Dockerfile`（`dr34m/tao-sync`）：

1. `node:22-alpine AS web`：只拷 `web/package.json` + `web/package-lock.json` 先 `npm ci`，再拷 `web/` 后
   `npm run build` → `/web/dist`。
2. `golang:1.27 AS builder`：`go mod download` → `COPY . .` → `COPY --from=web /web/dist ./internal/webfs/dist`
   （沿用唯一静态嵌入目录）→ `CGO_ENABLED=0 GOOS/GOARCH/GOARM` + `go build -trimpath -ldflags "-s -w" -o /out/taosync ./cmd/taosync`。
   `GOARM` 映射：仅当 `TARGETARCH=arm` 时取 `TARGETVARIANT#v`（`linux/arm/v6`→6、`linux/arm/v7`→7，
   `arm64` 不带 variant）。
3. `alpine:3.23`：`apk add --no-cache ca-certificates tzdata`（Go 出站 HTTPS 需系统 CA）+ `/app/taosync`，
   `VOLUME /app/data`、`EXPOSE 8023 8025`、`WORKDIR /app`、`ENV TZ=Asia/Shanghai`。无 Node、无 Python、无源码。

apiServer `apiServer/Dockerfile`（`dr34m/tao-sync:api-server`）：

1. `golang:1.27 AS builder`：`CGO_ENABLED=0` 编译 `./cmd/taosync-api` → `/out/taosync-api`。
2. `alpine:3.23`：只留 `/app/taosync-api` 与 `ca-certificates`/`tzdata`；`index.html`、`logo.ico`、
   `download_sources.json` 已由 `go:embed` 打进二进制（W3 实现），镜像不再拷这些文件。
   端口 8030、`VOLUME /app/data`、读 `data/config.yaml`。

行为差异（需业主确认，已在 `doc/deployment.md` 记录）：运行阶段不再设置 Python 时代的
`TAO_PORT/TAO_LOG_LEVEL/TAO_ALIYUN_AUTH_SERVER` 等默认环境变量，仅保留 `TZ`；`ca-certificates` 为新增。

## 4. workflow 作业改动前后

`.github/workflows/build.yml`：

| 作业 | 改动前 | 改动后 |
|---|---|---|
| `get-version` | 输出 `DOCKER_PLATFORMS`、`STATICX_TARGETS`（jq 过滤 3 个 staticx 目标） | 输出 `DOCKER_PLATFORMS`、`LINUX_TARGETS`（与镜像架构同源）、`DESKTOP_TARGETS`（4 个）；去掉 wheel 缓存常量 |
| `build-frontend` | `npm ci && npm run build` + 上传 `web-dist` | 未改 |
| `build-docker` | 7 平台 buildx 推送 by digest + 下载 web-dist + 从镜像 `docker cp /app/taoSync` 提取二进制并上传 `dist-*` | 7 平台 buildx 推送 by digest（保留）；**删除** web-dist 下载、二进制提取与 `dist-*` 上传（linux 制品改由交叉构建产出）；`needs` 去掉 build-frontend |
| `merge-docker` | 下载 digest 合并清单 | 未改 |
| `build-windows`（`windows-latest`/`windows-11-arm` + setup-python + PyInstaller + 7z） | 已删 | — |
| `build-darwin`（`macos-15-intel`/`macos-15` + setup-python + PyInstaller） | 已删 | — |
| `build-staticx`（QEMU + `python:3.11-slim-bullseye` 容器 + pip wheel 缓存 + PyInstaller + staticx） | 已删 | — |
| `commit-staticx-wheels`（wheel 缓存回写分支） | 已删 | — |
| `build-android`（buildozer/p4a、SDK/NDK 缓存、签名密钥、APK 清理与上传） | 已删 | — |
| `build-linux`（新增） | — | 矩阵 `LINUX_TARGETS`（amd64、arm64、arm/v7、386、arm/v6、s390x、ppc64le，dev-test 仅 amd64）：`scripts/build-go.sh --target … --out build/<pair> --version … --web-dist web/dist` → `taoSync-<ver>-linux-<pair>.tar.gz` → `dist-<pair>` |
| `build-desktop`（新增） | — | 矩阵 4 个（windows amd64/arm64、darwin amd64/arm64），`if: !contains(VERSION,'dev')` 与旧 windows/darwin 一致；windows 出 `.zip`、darwin 出 `.tar.gz`，artifact 名 `dist-windows-<arch>` / `dist-darwin-<arch>`（与旧一致） |
| `create-release` | needs 含 build-android；先校验 APK 存在；`python3 scripts/release-checksums.py dist`；回执用 python 一行 | needs 改为 build-desktop/build-linux/build-docker；**删除 APK 校验**；`go run ./cmd/taosync-release dist "$VERSION"`；回执改 `printf` 写 JSON（内容不变）；新增 setup-go |
| `publish-r2` | setup-python + `python3 scripts/publish-r2.py` | setup-go + `go run ./cmd/taosync-release r2 dist "$VERSION" --receipt …`；`if` 的 needs 改成 build-desktop/build-linux |

其他工作流：

- `test.yml`：backend 由 setup-python + pip + `run-backend-tests.py`（test/tests/shuffle）+ unittest 改为
  setup-go + `go build ./...` + `go vet ./...` + `go test -race ./...`（覆盖原 test、tests 与 apiServer 用例）；
  frontend 作业未改。**注意**：原 `run-backend-tests.py` 的“每例隔离临时目录、检测零用例与遗留文件”
  语义现在由 Go 测试入口承担（W1/W3/W4 实现），CI 侧只调用 `go test`。
- `buildApiServer.yml`：`context: ./apiServer` → `context: .`（Go 阶段需要 `go.mod`/`cmd/taosync-api`），
  `file` 仍为 `./apiServer/Dockerfile`；版本读取、QEMU/buildx/登录/推送语义未改。
- `publish-auth.yml`：`setup-python` → `setup-go`；`python3 scripts/release-checksums.py collect …` →
  `go run ./cmd/taosync-release collect …`；发布/镜像/信任页作业语义未改。
- `auth-pages.yml`：无 Python 与 Android 依赖，未改。
- 删除：`buildPython.yml`、`buildPyinstaller.yml`、`buildPipReq.yml`、`buildAlpine.yml`。

## 5. 假定的调用契约（这两个入口尚未落地）

### 5.1 交叉构建入口（W1 拥有）

```sh
scripts/build-go.sh --target <goos>/<goarch>[/<goarm>] --out <dir> --version <ver> --web-dist <dir>
```

- 非 0 退出即失败；产出 `<dir>/taosync`（windows 为 `<dir>/taosync.exe`）。
- 内部负责把 `--web-dist` 内容拷进 `internal/webfs/dist`、`CGO_ENABLED=0` 编译 `./cmd/taosync`、注入版本。
- 工作流调用点：`build-linux`、`build-desktop` 的每个矩阵单元（共 11 个目标）。
- 工作流在打包前用 `test -f build/<pair>/taosync` 断言产物存在，契约变更会立刻报错而不是静默产出空包。
- 该脚本在本仓库尚不存在（本基线没有 `cmd/`、`internal/`、`go.mod`），因此本轮无法真跑；
  已用真实 Go 模块（W3 的 `cmd/taosync-api`）逐目标验证同一组 `CGO_ENABLED=0 GOOS/GOARCH/GOARM` 命令形状，见第 7 节。
- 主服务 Dockerfile 走的是任务要求 1 写明的 `go build ./cmd/taosync`（单平台、镜像内自建前端），
  没有另建 11 目标入口；静态嵌入目录仍是 `internal/webfs/dist`（与脚本同一路径）。

### 5.2 Go 发布工具（后续切片，未落地）

假定二进制 `cmd/taosync-release`，子命令与旧 Python 脚本的 CLI 一一对应：

| 旧调用 | 新调用 | 调用点 |
|---|---|---|
| `python3 scripts/release-checksums.py dist <dir> <ver>` | `go run ./cmd/taosync-release dist <dir> <ver>` | `build.yml/create-release` |
| `python3 scripts/release-checksums.py collect <dir> <ver> <out.json>` | `go run ./cmd/taosync-release collect …` | `publish-auth.yml` |
| `python3 scripts/release-checksums.py split [--probe] [--receipts d] a b c [in…]` | `go run ./cmd/taosync-release split …` | `scripts/publish-trust.sh` |
| `python3 scripts/publish-r2.py dist <ver> --receipt <path>` | `go run ./cmd/taosync-release r2 dist <ver> --receipt <path>` | `build.yml/publish-r2` |

TODO：`r2` 子命令名是假定的（其余三个沿用旧脚本的位置参数）。所有调用点都已换成 Go 工具，
shell 里**没有**保留 `python3` 回退分支；在工具落地前这几步会失败（与“Python 已退出链路”一致，
不是回归）。调用点所在作业已加 `actions/setup-go`。

## 6. grep 前后对比

统计口径：前 = `git grep` 于 `4c5c658b`（用 `':!doc'` 排除 `doc/`）；后 = 工作区 grep，
排除 `.git`、`node_modules`、`doc/` 与本文件。`doc/` 里仍保留历史 changelog 与本轮新增的退役说明
（`doc/baseline-reproduction.md` 按用途描述被退役的打包链路），因此不计入链路结论。

| 模式 | 前（命中/文件） | 后（命中/文件） | 残余引用位置说明 |
|---|---|---|---|
| `android` | 496 / 29 | 253 / 21 | 冻结 Python 实现（`controller/updateController.py`、`service/system/androidUpdater.py`、`common/androidPaths.py`、`service/system/programUpdate.py`、`service/storage/backupCipher.py` 的 p4a 注释）、`locales/*`、`web/**`（W2）、README、`tests/test_program_update.py` 等冻结用例 |
| `buildozer` | 22 / 3 | **0 / 0** | 已清零（`buildozer.spec` 与 Android 打包作业均已删除） |
| `8024` | 41 / 16 | 11 / 10 | `service/system/httpsListener.py` 仍把 8024 作为保留端口（冻结业务代码，本轮不改）；`locales/*` 的对应提示语与代码保持一致；`test/test_https_listener.py`；`scripts/verify-https-settings.mjs`（Node 验证脚本，按任务边界不改实现）；README；`web/**`（W2） |
| `apk` | 207 / 21 | 151 / 15 | `Dockerfile`/`apiServer/Dockerfile` 的 `apk add` 是 Alpine 包管理器，不是 Android APK；其余为 `apiServer/trust_manifest.py`（历史可信制品记录，方案要求保留）、`scripts/release-checksums.py`（历史 APK 处理，作参照保留）、冻结更新实现与 `tests/test_program_update.py`、`web/**`（W2）、README |
| `pyinstaller` | 17 / 8 | 3 / 2 | 仅 `service/system/updateLauncher.py` 注释与 `test/test_locales.py` 用例名（冻结实现） |
| `pip install` | 18 / 7 | 1 / 1 | 仅 `apiServer/README.md`（冻结 apiServer 的 Python 说明） |
| `python3` | 7 / 4 | **0 / 0** | 已清零（工作流与 shell 均无） |
| `setup-python` | 6 / 3 | **0 / 0** | 已清零 |
| `p4a` | 25 / 9 | 3 / 3 | 冻结实现的注释与兼容分支（`common/androidPaths.py`、`service/storage/backupCipher.py`、`tests/test_backup_cipher.py`） |
| `pyjnius` | 6 / 3 | 2 / 1 | 仅 `service/system/androidUpdater.py`（第 2 节说明的保留项） |

链路结论：`Dockerfile`、`apiServer/Dockerfile`、`.github/workflows/*`、`scripts/publish-trust.sh` 内已无
`python`/`pip`/`pyinstaller`/`buildozer`/APK 打包/`setup-python` 引用（`apk add` 属 Alpine 包管理器）；
仓库内已无 `buildozer.spec`、`build-android` 作业与 8024 专用页文件。

## 7. 自测记录（真实执行）

1. **workflow YAML 解析**：`python -c "import yaml; yaml.safe_load(...)"` 逐个文件通过
   （`auth-pages.yml`、`build.yml`(8 作业)、`buildApiServer.yml`、`publish-auth.yml`、`test.yml`）。
2. **Dockerfile 结构解析**：`dockerfile-parse`（临时目录安装，未进项目依赖）解析
   `Dockerfile` 26 条指令 / 3 阶段（`node:22-alpine AS web`、`golang:1.27 AS builder`、`alpine:3.23`），
   `apiServer/Dockerfile` 17 条指令 / 2 阶段。
3. **真实 docker 构建：未完成（网络）**。`docker build --check` 不可用（本机 `docker buildx` 插件缺失，
   client 20.10.9）。改用经典建造器实测：`docker build --target web -f Dockerfile .` 已进入 BuildKit
   执行阶段（说明 Dockerfile 被成功解析、阶段解析通过），但在拉取 `node:22-alpine` 层时吞吐仅
   ~30 KB/s（15.19MB 层 300s 内只到 10.49MB，随后被 280s 超时终止），**未构建通过，不作为通过结论**。
   apiServer 镜像同样未完成拉取 `golang:1.27`。请在 CI 或网络可用环境复跑：
   `docker build -t taosync:test .`、`docker build -f apiServer/Dockerfile -t taosync-api:test .`。
4. **交叉构建命令形状：已实测**。用真实模块（W3 的 `ts-go-api` 工作区、`modernc.org/sqlite`、无 cgo）
  逐目标执行与 Dockerfile/工作流同一组命令：

   ```
   windows/amd64   OK  12580864 bytes      linux/amd64   OK  12492960 bytes
   windows/arm64   OK  11705344 bytes      linux/arm64   OK  11862176 bytes
   darwin/amd64    OK  12538048 bytes      linux/arm/v7  OK  12320928 bytes
   darwin/arm64    OK  11916738 bytes      linux/386     OK  11935904 bytes
   linux/arm/v6    OK  12320928 bytes      linux/s390x   OK  13107360 bytes
   linux/ppc64le   OK  12386464 bytes
   ```

   限制：本仓库当前没有 `cmd/taosync`（W1 尚未落地），因此实测对象是 `./cmd/taosync-api`；
   11 个目标与本切片工作流定义的 11 个目标完全一致，编译参数（`-trimpath -ldflags "-s -w" CGO_ENABLED=0`）相同。
5. **GOARM 映射**：把 Dockerfile 里那段 shell 单独跑了一遍，`linux/arm/v7`→7、`linux/arm/v6`→6、
   `arm64`/`amd64`/`386`/`s390x`/`ppc64le` 不带 GOARM。
6. **`bash -n scripts/publish-trust.sh`**：通过。
7. **语言文件**：`locales/zh_CN.yaml` 与 `locales/en.yaml` 删除 `android_shell_*` 后均为 165 项，YAML 解析通过。
8. **基线复现文档中的命令**：`git archive 4c5c658b` 已执行（22MB，含 `main_android.py`/`buildozer.spec`/`android_src`），
   其余命令在 `doc/baseline-reproduction.md` 中逐条标注“未执行、原因”。
9. **workflow run 块语法**：解析 5 个 workflow 的全部 `run:` 块（共 22 块，`${{ … }}` 先替换为占位符），
   逐块 `bash -n`，全部通过。

## 8. 待退役清单（旧生产实现，本轮保留为参照与回退依据）

> 标注：以下条目**等价验证通过后从候选有效源树退役**；本轮保留为参照与回退依据，不做删除。

- Python 服务端：`main.py`、`controller/**`、`service/**`、`mapper/**`、`common/**`、`apiServer/*.py`、
  `apiServer/{requirements.txt,config.example.yaml,README.md}`、`requirements.in`、`requirements.txt`
- Python 测试与工具：`test/**`、`tests/**`、`scripts/run-backend-tests.py`、`scripts/release-checksums.py`、
  `scripts/publish-r2.py`、`scripts/benchmark-aliyun-transfer.py`
- 移动端残留（阻塞项）：`service/system/androidUpdater.py`、`common/androidPaths.py` —— 退役前提是把
  `controller/updateController.py` 与 `service/system/programUpdate.py` 的 Android 分支（`mode == 'android'`、
  `android_supported()`、`stage_verified_apk`/`trigger_install`）一并删除；本切片禁止改业务代码，故保留。
- 语言文件：`locales/{zh_CN,en}.yaml` 中仍被冻结实现引用的 `update_android_*`、`update_apk_invalid`、
  以及 8024 相关的 `https_invalid_port` 文案。
- 前端：`web/src` 下 Vue 源与 Vue 专属依赖（归 W2 的 React 重写切片）。
- 文档：`doc/后端.md`（已加“已退役”说明）、`apiServer/README.md`（Python 版说明）。

## 9. 未完成项与风险

1. **两个入口未落地**：`scripts/build-go.sh`（W1）与 `cmd/taosync-release`（后续切片）。本切片只按第 5 节
   契约调用；命名或参数若与实现不同，改动点集中在 `build.yml` 的两处 `scripts/build-go.sh` 调用、
   三处 `go run ./cmd/taosync-release` 与 `publish-trust.sh` 一行。另外所有 `actions/setup-go` 都用
   `go-version-file: go.mod`，该文件要等 W1 的 Go 模块落地后才存在。
2. **镜像真实构建未验证**（第 7 节第 3 条，Docker Hub 吞吐不足）。Dockerfile 里对 `web/package-lock.json`、
   `internal/webfs/dist` 路径、`golang:1.27`/`node:22-alpine` 标签的假设需要在 CI 首次运行时确认。
3. **运行阶段环境变量变化**：去掉 `TAO_*` 默认值（第 3 节）。若 Go 服务仍读这些变量，请回退这一行。
4. **README 未改**（`README.md`/`README_EN.md` 仍描述 APK 与 8024）：按仓库 README 政策，README 只描述
   已发布版本的功能，且改动需业主显式确认；Android 退役属本轮候选，README 变更应随发布文档切片处理。
5. **`test.yml` 不再运行 Python 用例**：原“每例隔离临时目录、检测零用例与遗留文件”的语义需由 Go 测试入口
   等价承接（属 W1/W3/W4 范围），否则这部分覆盖在本轮缺失。
6. **`.gitignore` 中的 `front/`、`wheels/`、`docs/` 条目**未清理（`front/` 是旧 Android 前端拷贝目录）；
   不影响构建，属清理债务。

## 10. linux/386（与 `doc/deployment.md` 同一口径）

`linux/386` 制品可构建（本轮已实测交叉编译通过）；**在默认安全保护下的运行状态为“未验证”**。
本机 docker daemon 26.1.4（client 20.10.9）、内核 5.4.278 的四组对照：默认 seccomp 崩、moby v28 官方
default profile 崩、amd64 容器内跑同一个 386 二进制也崩、只有 `seccomp=unconfined` 通过。
因此不写“最低 Docker 版本”结论，也不把 `--security-opt seccomp=unconfined` 当部署默认或推荐做法；
需要 386 运行保证时须在受支持的 Docker/独立 runner 上复核（复现命令与证据位置见 `doc/deployment.md`）。
