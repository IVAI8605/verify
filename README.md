# 查重助手（Verify）

飞牛 NAS 上的重复文件清理工具。单个 Go 二进制 + 内嵌中文 Web UI + 本地 SQLite，不依赖外部服务。当前版本 **v4.6.50**。

## 功能

- **查重**：精确内容（BLAKE3 全量哈希）、快速预哈希、同名、模糊拼音名、语义分组，以及按大小/属性/媒体类型组合的搜索规则；结果统一在一个页面按类型切换。
- **结果页文件行右键菜单**：桌面端右键、触屏长按弹出上下文菜单（预览、查看属性、打开电脑位置（SMB）、复制路径/文件名/所在目录、改名、统一命名、加入转码队列、移入隔离区）；右键未选中行先选中该行，右键多选内的行则对整批生效。「打开电脑位置」复用路径换算配置，安装一次 Windows 打开器后可直接弹出资源管理器并选中文件（见下文）。
- **媒体相似检测**：相似视频、相同片头、重复音频、相似图片、重复文件夹、竖横屏识别；视频分析优先用核显硬解，失败自动回退软解。
- **文件健康**：空文件、空目录、扩展名与内容不符、损坏文件、命名不规范、繁体名、临时文件共 7 类检测，支持批量修正、误报忽略与整类处理。
- **整理与清理**：隔离区（可恢复）、跨卷移动、批量改名（11 种方法链）、硬链接合并、片头剪除、H.265 转码、大文件 Top N；去重时**默认跳过 `nlink>1` 的硬链接文件**，避免破坏硬链接结构（设置 `hardlink_policy` 改为 `allow` 可放行，单次操作也可传 `allow_hardlink`）。
- **自动化与安全**：实时监控、定时数据保鲜、清理计划、操作审计、访问密码、保护文件夹、路径防线校验。
- **运维友好**：中文日志、缓存管理、内置帮助中心、CSV 与 HTML 报告导出。

### Windows 打开器（可选，一次性安装）

网页不能直接启动本机程序。要让结果页右键「打开电脑位置」直接弹出资源管理器并选中文件，需要在 Windows 上安装一次打开器：

1. 结果页右键文件 →「打开电脑位置（SMB）」→「下载安装器」，得到 `verifyloc-install.ps1`。
2. 在 PowerShell 运行：`powershell -NoProfile -ExecutionPolicy Bypass -File "$HOME\Downloads\verifyloc-install.ps1"`。
3. 回到页面点「我已装好，直接打开」；以后右键该项或按 `Ctrl/Cmd+Enter` 直接定位。

安装内容（都只在当前用户下，不需要管理员）：

- `%LOCALAPPDATA%\VerifyLoc\verifyloc.ps1`：`verifyloc:` 协议处理器
- `%LOCALAPPDATA%\VerifyLoc\prefixes.txt`：允许的共享前缀（来自「导出时的路径换算」）
- `%LOCALAPPDATA%\VerifyLoc\verifyloc.log`：打开与拒绝记录
- 注册表 `HKCU\Software\Classes\verifyloc`（`URL Protocol` + 调用命令）

安全边界：处理器只接受 `verifyloc://open?path=`，目标必须解析成绝对路径并落在 `prefixes.txt` 的共享前缀内，文件必须存在，否则只记日志不打开。因此任意网页最多只能在已配置的共享范围内触发打开，打不开共享外的本地路径；修改路径换算后请重新下载安装器更新允许前缀。

卸载：右键菜单「安装/修复 Windows 打开器…」→「下载卸载器」，运行后删除注册表项，脚本目录移入回收站（不永久删除）；也可手动删除上述注册表项与目录。

未签名说明：安装器与处理器都是未签名 PowerShell 脚本，SmartScreen/杀毒软件可能提示；安装器不联网、不下载额外内容。首次从浏览器触发时，Chrome/Edge 会询问是否打开外部应用，勾选「始终允许」后不再提示。

## 快速开始

### 飞牛 NAS

从 [Releases](https://github.com/IVAI8605/verify/releases) 下载对应版本的 `.fpk`，在应用中心手动安装。签名状态随构建时证书自适应（已导入证书→签名包，未导入→未签名包），安装时需在签名风险确认处放行。

Web 访问端口固定为 **18898**（避开 8898、8080 这类常被其他应用占用的端口），安装向导不再选择端口；装完访问 `http://<NAS>:18898`。这样在 fnOS 1.2.1000 等老系统上也一致，不依赖新版才支持的向导端口变量。若 18898 已被占用，需先在系统里腾出该端口。

数据保存在 `@appdata/verify/data`，卸载不会删除该目录。

### 本地运行

```bash
go build -o verify .
./verify -data /path/to/data -addr :18898
```

首次运行生成 `config.json`，扫描目录、排除目录等可在 Web UI 设置页修改。视频/音频分析依赖系统 `ffmpeg` / `ffprobe`（默认 `/usr/bin/ffmpeg`，可用 `VERIFY_FFMPEG` / `VERIFY_FFPROBE` 覆盖）。

## 使用须知

- 删除类操作默认移入隔离区，可恢复；永久删除与清空隔离区需先写审计记录。
- 去重默认不动硬链接文件（隔离/删除/移动/改名/转码/剪除/健康清理/清理计划都跳过），结果里单列「跳过的硬链接」；确需处理可在设置里把 `hardlink_policy` 改为 `allow`。
- 「保护文件夹」内的文件照常参与查重，但任何清理操作都会被拦截。
- 内置帮助中心共 14 章，页面中的 `?` 可直达对应章节。

## 权限与隐私

应用以专用 `package` 用户运行，**不请求 root**，不创建共享目录、不注册 Docker 项目或系统命令链接；只读写用户在飞牛「系统设置 → 应用 → 查重助手」里授权的目录。唯一附加系统组是 `render`，用于可选的 Intel QSV 硬件解码，设备不可用时自动软解。

首次打开页面必须设置访问密码（至少 8 位），之后登录只用密码；密码以 PBKDF2-HMAC-SHA256 加盐哈希保存，配置与日志中没有明文。旧版 `access_token` 升级后仍可登录一次并建议切换到密码，之后可保留作为脚本/API 的 Bearer 凭据。命令行 `verifyctl` 在密码模式下用 `--password` 或环境变量 `VERIFY_PASSWORD` 走 HTTP Basic（用户名为空），密码只进请求头，不进 URL；旧令牌模式继续用 `--token`。

完整声明、超出最小权限的部分与核对/收回方法见 [docs/权限说明.md](docs/权限说明.md)；应用内「操作手册 → 权限与隐私」有同一份说明。

## 开发

前置：Go 1.26+、bash + GNU coreutils；仅打包 fpk 需要 [fnpack 1.3.3](https://developer.fnnas.com/docs/cli/fnpack/)。

```bash
# 本地调试
go build -o verify .

# 静态构建 Linux amd64
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags "-s -w" \
  -o packaging/fpk/app/bin/verify .

# 打包（产物输出到 dist/）
bash scripts/build-fpk.sh

# 本地门禁（日常）
bash scripts/quick-check.sh
# 按类别门禁（专项，防同类缺陷回潮）
bash scripts/check-gates-category.sh
```

前端为零构建的原生 JS/CSS，由 `go:embed` 内嵌，无 CDN、无运行时依赖。`webtypes/types.d.ts` 由后端响应契约自动生成，改响应字段后运行 `python3 tools/gen_types.py`（Windows 上通常只有 `python`）。

真机运行时审计脚本在 `tools/runtime-audit/`：用合成语料 + HTTP/SSH 探针核对扫描、去重、隔离、恢复等真实行为，机器地址与路径从 `cache/runtime-audit/config.json` 读取（该目录已忽略，不进版本库）。用法见 [tools/runtime-audit/README.md](tools/runtime-audit/README.md)。

## 文档

- [CHANGELOG.md](CHANGELOG.md) — 逐版本更新记录
- [docs/权限说明.md](docs/权限说明.md) — 权限声明、最小权限对照与收回方法
- [docs/README.md](docs/README.md) — 开发速查与方案文档

## 许可证

[MIT](LICENSE)。繁简转换词典数据来自 [OpenCC](https://github.com/BYVoid/OpenCC)（Apache-2.0），详见 `internal/engine/data/opencc/NOTICE.md`。
