# 冻结基线复现（4c5c658b）

用途：从冻结提交重建旧 Python/Vue 实现与其对照样本（旧库、旧 Cookie、旧静态资源、旧制品），
用于候选对照与整套回退演练。当前工作树已移除旧后端源码，以下命令针对第 1 节取出的历史版本。
文中每条命令都标注了是否在本轮真正执行。

## 1. 取出冻结源码树（已执行）

```sh
git -C <repo> archive 4c5c658b | tar -x -C /tmp/w5-baseline
```

本轮实测输出：22 MB；包含 `main.py`、`main_android.py`、`buildozer.spec`、`android_src/`、
`dockerfiles/{python,pyinstaller,pipReq,alpine}.Dockerfile`、`scripts/run-backend-tests.py`、
`scripts/release-checksums.py`、`requirements.in`、`requirements.txt`。

## 2. 旧版本号（已执行）

```sh
git -C <repo> show 4c5c658b:version.txt | head -n 1
# v0.5.3-dev-test-build6
```

## 3. 旧 Python 服务与旧库样本（未执行）

```sh
cd /tmp/w5-baseline
python -m pip install -r requirements.txt
python main.py           # Tornado 8023，首次启动在 data/ 下生成旧库
```

未执行原因：需要 Python 3.11 完整依赖与真实数据目录；本轮不安装 Python 依赖，避免污染候选构建链。
旧库样本 `data/*.db` 不在仓库内，只能由旧服务首次启动或在用户备份中取得。

## 4. 旧 Cookie / 会话样本（未执行）

未执行原因：需先运行旧服务（见第 3 条），再从浏览器导出；本轮未启动旧服务。

## 5. 旧静态资源（未执行）

```sh
cd /tmp/w5-baseline/web && npm ci && npm run build   # Vue 构建，产出 web/dist
```

未执行原因：`web/**` 归 W2（React 重写），本轮不改动，旧 Vue 构建仅作对照；Vue 依赖已从候选构建链退役。

## 6. 旧制品（未执行）

```sh
python -m PyInstaller taoSync.spec                   # 旧桌面制品
# dockerfiles/ 下的 python → pyinstaller → pipReq → alpine 镜像链产出旧运行镜像
```

未执行原因：`taoSync.spec`、`dockerfiles/` 与 `buildozer.spec` 已在本轮删除（见提交 8ccef76、
7ee0863），重建需私有基础镜像 `dr34m/tao-sync:not-for-use-*` 与 pip 网络。

## 7. 旧 Android APK（未执行，且不再重建）

未执行原因：Android 打包链路（buildozer/p4a/SDK-NDK/签名）已在本轮退役。已分发的旧 APK 只作历史
对照；候选发行无 APK，旧 Android 安装无法通过候选原位升级。

## 8. 回退依据

- 源码：冻结提交 `4c5c658b` 与其后的旧分支在 git 中原样保留（本轮只删除文件，不改写历史）。
- 制品：已提交的旧镜像 tag 与 GitHub/R2 上已分发的旧版本制品（含 `taoSync-checksums.txt`）。
- 旧实现源码在候选树内亦保留（见 `NOTES-w5.md` 第 9 节待退役清单），只从构建/运行/发布链路解除引用。
