# 独立 API 服务的旧数据库样本

该 SQLite 样本按旧版 Python 服务的数据格式生成，用于验证升级后退役登记库的处理方式。历史生成器可在提交 `f8f301997f771557d948942370962efd78215f15` 的本目录中查阅。

| 样本 | 内容与验证目的 |
|---|---|
| `legacy-trust.db` | 含旧版 `builds` 和 `metadata` 表，`builds` 只有版本、架构和 SHA-256 三列。Go 服务从发布清单文件读取更新元数据；测试逐字节核对旧登记库在服务运行前后保持一致。 |

## 验证

在仓库根目录运行以下命令。集成测试将数据库复制到临时目录，然后启动测试服务。

```sh
go test -count=1 ./internal/apisrv
```

已提交样本的 SHA-256：

```text
0a57294ebda9e8cd4eb5d716a5b82f1887115e4a9de41bf5797d92a660b1f1bc  legacy-trust.db
```
