# TSBK v1 互读 fixture

这里的二进制样例与清单是 `internal/cryptfmt` 的冻结互读证据：**Python 写 → Go 读** 用 `files/` + `meta.json`，
**Go 写 → Python 读** 用 `go/files/` + `go/meta.json`。两个方向都由自动化用例读取，不再依赖手工脚本输出。

## 目录

```
testdata/cryptfmt/
  meta.json         Python 侧清单：口令、名称映射、文件清单（plain_sha / cipher_size / path）
  files/<n>.tsbk    Python 用冻结 backupCipher.py 写出的 TSBK v1 密文（n = 明文字节数）
  go/meta.json      Go 侧清单（由 TestWriteGoFixtures 生成）
  go/files/<n>.tsbk Go 写出的 TSBK v1 密文
  regenerate.py     重建脚本（Python 侧生成 + 调 Go 生成 + Python 复核 Go 产物）
  README.md         本文件
```

名称清单覆盖：短名、`ümlaut-文件.txt`、139 字节（内联上限）、140 字节（长名旁文件）、300 字节、重复中文名。
文件清单覆盖：0、1、15、4095、65535、65536、65537、131072、131073、200000 字节，即空文件与 64 KiB 分块边界两侧。

## 重建

```sh
# 仓库根目录执行；python 需要能 import 冻结的 service/storage/backupCipher.py
python3 testdata/cryptfmt/regenerate.py
# 只重建 Python 侧、保留 Go 产物：
python3 testdata/cryptfmt/regenerate.py --skip-go
```

脚本依次做三件事：

1. 用冻结 `BackupCipher` 写 `meta.json` 与 `files/*.tsbk`（Python 写）；
2. 以 `W4_WRITE_GO_FIXTURES=1` 运行 `go test ./internal/cryptfmt/ -run TestWriteGoFixtures`，由 Go 写 `go/meta.json` 与 `go/files/*.tsbk`；
3. 用 Python 解码并解密 Go 产物，逐项核对名称、摘要与明文 SHA-256，打印 `python reads go artifacts ok: names=… files=…`。

任一步失败即非零退出并打印原因。

## 依赖与 CI 策略

- Python：`cryptography` **50.0.0**（实测版本）。AES-SIV 需要较新的构建；冻结实现自带 `_CompatAESSIV` 回退，但回退路径要求 `cryptography` 至少提供 CMAC/AES。
- Go：fixture 只依赖标准库与 `golang.org/x/crypto`（scrypt）。
- **CI 不可用时不重建**：提交的 `meta.json` / `files/` / `go/` 即权威数据，`go test ./internal/cryptfmt/` 直接读取它们完成双向断言；只有在明确要更新格式证据时才运行 `regenerate.py`。
- 口令 `correct horse battery staple 测试 🔒` 仅用于测试，不得复用到真实备份。
