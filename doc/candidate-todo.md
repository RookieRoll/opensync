# 候选待跑清单（窗口放开后执行）

> 这份清单是**唯一还需要跑的东西**。本轮（W11）只做文档与 git，没有编译、没有跑测试。
> 全部命令在 Git Bash 下、仓库根目录执行；每项都把要记录的数字写清楚，跑完回填到
> `doc/candidate-report.md` §5（把"预跑"换成最终数字）。

```bash
cd /d/software/Orca/taosync/ts-candidate
```

## A. 全仓单元测试

```bash
time go test ./... -count=1 2>&1 | tee /tmp/w11-go-test.log
```

CI 用的入口（每包一个独立空临时目录、残留文件判失败、空跑不算绿）：

```bash
bash scripts/run-backend-tests.sh --race 2>&1 | tee /tmp/w11-backend-race.log
```

记录：**包数**（`grep -c '^ok' /tmp/w11-go-test.log` + `FAIL` 数）、**用例数**
（`go test ./... -count=1 -v | grep -c '^=== RUN'`）、**pass / skip / fail**、**总耗时**。
预跑基线是 288 pass / 1 fail（seal flake，已由 `51e0323` 修掉），最终以重跑为准。

## B. 发布矩阵构建

```bash
rm -rf dist && time scripts/build-go.sh --all --out dist --version "$(head -1 version.txt | tr -d '\r')"
wc -c dist/*
sha256sum dist/* | tee /tmp/w11-artifacts.txt
```

记录：**每个目标的产物名 + 字节 + SHA-256**（矩阵见 `scripts/build-go.sh` / `.github/workflows/build.yml`），
以及**总耗时**。`linux/386` 必须出现在清单里（预跑曾单独构建通过）。

## C. 前端构建 + 嵌入 + 首页冒烟

```bash
cd web && npm ci && npm run build && cd ..

# 记录 dist 的文件数与整体摘要
find web/dist -type f | wc -l
( cd web/dist && find . -type f | LC_ALL=C sort | xargs -I{} sha256sum {} ) | tee /tmp/w11-web-dist.txt
sha256sum /tmp/w11-web-dist.txt    # 整体摘要

# 拷进嵌入目录后重编，比较二进制前后大小
cp -r web/dist/. internal/webfs/dist/
go build -o /tmp/w11-taosync-embedded ./cmd/opensync && wc -c /tmp/w11-taosync-embedded
git checkout -- internal/webfs/dist            # 复原占位 index.html

# 起服务并用空数据目录，curl 首页
/tmp/w11-taosync-embedded -data "$(mktemp -d)" &
sleep 3
curl -sS -D - -o /dev/null http://127.0.0.1:8023/
```

记录：**dist 文件数**、**整体摘要**、**嵌入前后二进制字节数**、`curl /` 的**状态码与
`Cache-Control`**（期望 `200` + `no-store`；预跑证据里这一栏记为 `000000 + none / fail`，
是 dist 未嵌入时跑的，必须重测）。跑完记得 `kill %1`。

## D. Playwright e2e

```bash
cd web && time npm run test:e2e 2>&1 | tee /tmp/w11-e2e.log && cd ..
```

记录：**通过数 / 跳过数 / 失败数 / 总耗时**。预跑基线 54 passed / 2 skipped。

## E. 主流程冒烟

```bash
time bash scripts/smoke-main-flow.sh 2>&1 | tee /tmp/w11-smoke.log
```

记录：**同步的文件数、字节数、任务最终状态**（脚本会打印），以及**总耗时**。
注意脚本把挂载根放在程序目录之外（`storage.DefaultBoundary` 会拒绝程序目录内的挂载），
这是有意设计，不要往程序树里改。

## 一次性出全量证据（可选）

上面 A–E 就是 `scripts/candidate-evidence.sh` 做的事，跑它可以直接产出带 SHA/字节/摘要的
证据包，再拿新结果替换 `doc/candidate-evidence-prerun/` 里的过期产物：

```bash
time scripts/candidate-evidence.sh --version "$(head -1 version.txt | tr -d '\r')"
```

## 不在本清单内

- **镜像构建与容器启动实测**：业主决定不在范围，只交付 `Dockerfile` 与静态检查。
- **Linux/386 运行验证**：本机默认安全保护下 SIGSEGV（daemon 26.1.4 builtin seccomp、moby v28
  官方 profile 都命中），只有 `seccomp=unconfined` 能起。按未验证记录，**不写最低版本**、
  **不推荐 unconfined**；要补测得换一个独立环境。
