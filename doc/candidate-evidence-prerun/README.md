# 预跑证据（prerun, superseded）

这里是从工作区根目录收进来的过期预跑产物，**保留作对比，不要当最终结果引用**：

- `candidate-manifest.md` / `candidate-evidence.json`：由 `scripts/candidate-evidence.sh` 在候选
  SHA `237876c` 上生成（2026-11-30），早于当前候选 HEAD，产物字节数、前端 dist 摘要、测试计数
  都是那一版的。
- 其中 4 条入口冒烟里 `GET /` 记录为 `000000 + none / fail`，需要在 dist 正常嵌入后重跑。

最新的待跑命令与要记录的数字见 `doc/candidate-todo.md`；最终数字回填到 `doc/candidate-report.md` §5。
