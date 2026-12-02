# Windows 版 fnpack 实测缺陷报告（本机 1.2.3）

> 取证时间：2026-12-02 晚 ~ 2026-12-03 凌晨
> 取证环境：Windows 11 + Git bash（GNU tar 1.35 / Python 3.13.18），`fnpack` 位于 PATH 中
> 样本：本项目 v4.6.6 / v4.6.8 / v4.6.9 三个 `.fpk`，以及现打的两组对照包
> 用途：给后续打包链路加固、工具升级与上架流程定口径；不对外分发

## 一、结论先行

1. **本机装的是 fnpack 1.2.3，不是项目文档假设的 1.3.3**。1.2.3 没有 `cert` 子命令，也没有签名能力——**本机构建只能产出未签名包**。v4.6.8 那种 RSA-SHA256 签名包（含 `META-INF/` 三件）是在 Linux 侧打的。
2. **Windows 版 1.3.3 不能升级**：2026-12-03 实测，官方发布的 `fnpack-1.3.3-windows-amd64` 在本机打包 100% 失败（`sync: Access is denied`），而且**失败仍返回退出码 0、不产出文件**。这比 1.2.3 的任何缺陷都危险，因此 Windows 侧保持 1.2.3，构建脚本已加硬拦（F7）。
3. **Linux 侧已经是 1.3.3**：NAS 系统自带的 `/usr/trim/bin/fnpack` 就是 1.3.3，实测打包成功、manifest 为 LF、权限 `0700`、外层 gzip 头 mtime 为 0。签名只差导入证书（证书在 `_外置/密钥/飞牛开发者/`）。
4. Windows 版打包还有四类**可复现**的产物差异，全部集中在「包内元数据」，不在业务代码：manifest 行尾被改写为 CRLF、键名被重排并追加 `checksum`、文件权限退化成 `0666`/属主 `0:0`、包内时间戳导致**产物不可复现**（Linux 版也有时间戳问题，只是少外层 gzip 头那一处）。
5. 其中「manifest 变 CRLF」违背飞牛 SOP（shell 解析 manifest），「不可复现」让「重打一次验证哈希」这种校验手段失效。
6. v4.6.9 已在本仓库侧加了兜底（解释器探测、未签名包 manifest 行尾归一、签名包遇 CRLF 直接拒绝、Windows+1.3.x 硬拦、门禁 G13）。这些是「绕过」，根治仍是把签名包放在 Linux 侧打。

## 二、取证方法

- 版本与命令面：直接执行 `fnpack`、`fnpack --version`、`fnpack -v`、`fnpack version`、`fnpack build --help`、`fnpack cert status`，逐条记录退出行为。
- 产物差异：用 `tar -tzf` / `tar -tvzf` 比对成员清单、权限、属主；用 `cat -A` 与 `od -c` 看行尾；用 `tr -cd '\r' | wc -c` 统计 CR 数量。
- 可复现性：同一源目录连续打包两次（间隔 2 秒），比 `md5sum`；再解包比 `app.tgz` 的哈希。
- 内容改写：在源 manifest 末尾追加一行注释与一个未知键，打包后看是否保留、是否被对齐。
- 对照样本：`dist/verify-4.6.8.fpk`（Linux 侧签名包）作为「正确形态」基线。

## 三、缺陷清单

### F1　CLI 无法查询版本（低）

- 现象：`fnpack --version`、`fnpack -v`、`fnpack version` 三个都报错，只有裸执行 `fnpack` 才会在帮助头里打印 `Version 1.2.3`。
- 证据：

```
fnpack --version -> Error: unknown flag: --version
fnpack -v        -> Error: unknown shorthand flag: 'v' in -v
fnpack version   -> Error: unknown command "version" for "fnpack"
```

- 影响：脚本无法可靠判断版本，只能解析帮助文本；构建脚本里「按版本决定分支」这类逻辑写不出来，容易把 1.2.3 当成 1.3.3 用。

### F2　没有 `cert` 子命令，`--nosign` 也不存在（高）

- 现象：`fnpack cert status` 直接报 `unknown command "cert"`；`fnpack build --help` 只列出 `-d/--directory` 一个旗标，没有 `--nosign`。
- 证据：

```
fnpack cert status -> Error: unknown command "cert" for "fnpack"
fnpack build --help -> Flags: -d, --directory string
```

- 影响：
  - 1.2.3 **不具备签名能力**，本机永远打不出上架所需的签名包；`build-fpk.sh` 里「检测到证书 → 出签名正式包」的分支在本机是死路。
  - `build-fpk.sh` 原来的 `--nosign` 分支也是死代码（`--help | grep --nosign` 永远不匹配），实际一直走「无旗标直接 build」，好在行为等价（同样是未签名包）。
  - 更加隐蔽的是文案误导：脚本会打印「当前 fnpack 不支持 `--nosign` 且没有可用证书」，真实原因是**工具版本太老、根本没有签名功能**，而不是「缺证书」。

### F3　包内 manifest 被重写：对齐 + 追加 checksum + 全行 CRLF（中高）

- 现象：源 `manifest` 是 17 行、LF、无对齐；包内变成 18 行、每行 CRLF、键名右对齐到同一列，并多出一行 `checksum = <md5(app.tgz)>`。
- 证据（`cat -A`，`^M$` 即 CRLF）：

```
appname                    = verify^M$
version                    = 4.6.9^M$
...
checksum                   = 5071d0cbfaa23a218bbcecf2be8c8568^M$
```

- 量化：源 5997 字节 / 17 行 → 包内 6344 字节 / 18 行；CR 计数 18（每行一个）。
- 字段是否丢失：**不丢**。追加的注释行被原样保留，未知键 `experimental_key=1` 也被保留并对齐。所以它做的是「重排版」，不是「白名单过滤」。
- `checksum` 覆盖范围：等于 `md5(app.tgz)`（实测 `89ce0fa2a13c51ffa26ac0277f34f7fa` 与包内 `app.tgz` 的 md5 完全一致）。**这一点很重要**：只改 manifest 自身行尾不会破坏安装期校验，v4.6.9 的「行尾归一」因此是安全的。
- 影响：飞牛用 shell 解析 manifest，CRLF 会让每个值尾部多一个 `\r`，`[ "$version" = "4.6.9" ]` 这类比较会失败，属于官方 SOP 明确要拦的形态（项目文档 `2026-12-02_飞牛FPK签名自检与上架要点.md` 第 45 行）。

### F4　包内文件权限退化为 0666、属主 0:0，可执行位丢失（中高）

- 现象（Windows 打的包）：

```
-rw-rw-rw- 0/0  app.tgz
-rw-rw-rw- 0/0  cmd/main
-rw-rw-rw- 0/0  (app.tgz 内) bin/verify、bin/verifyctl、ui/config
```

- 对照（Linux 侧签名包 v4.6.8）：

```
-rwx------ <用户ID>/Users  app.tgz
-rwx------ <用户ID>/Users  cmd/main
```

- 影响：
  - `app.tgz` 里的 `bin/verify` 与 `bin/verifyctl` 是 ELF，**0666 没有可执行位**。若飞牛安装脚本不做 `chmod`，服务起不来。历史上 v4.6.6 也是这种形态且用户装过，说明安装侧很可能做了权限处理——但这是「依赖对方兜底」，本仓库不该假设。
  - 属主 `0:0` 与 Linux 包的 `用户:Users` 不同，升级/回退时可能出现属主不一致的文件。

### F5　同一源码连续打包，哈希每次都不同（中高）

- 现象：同一源目录、间隔 2 秒连打两次，`md5sum` 完全不同；解出的 `app.tgz` 哈希也不同。
- 证据：

```
8a830007cb4d53f913d8820a14c88746  one.fpk
09eed68b3c5b7ceda5863b98e5264194  two.fpk
b2621b231ac67c6ea4e9ed26ed44f532  one 的 app.tgz
1063e113b985eb67395b29ea4fbbf81b  two 的 app.tgz
```

- 机理：打包器把「当前时刻」写进包内时间戳。**这不是 Windows 独有**——2026-12-03 用 Linux 版 1.3.3 复测：同一源目录连打两次，外层 gzip 头 mtime 确实为 0，但内层 `app.tgz` 里每个成员的 mtime 就是打包时刻（`01:03:37` vs `01:03:40`），包的哈希照样不同。Windows 版只是**多一处**：外层 gzip 头也写 mtime。
- 证据（Linux 侧对照）：

```
Windows 包外层 gzip 头: 1f 8b 08 08 ae 42 10 6b 02 ff   （含 mtime）
Linux 包外层 gzip 头:   1f 8b 08 00 00 00 00 00 00 ff   （mtime = 0）
Linux 两次打包 app.tgz 成员 mtime: 2026-12-03 01:03:37 / 2026-12-03 01:03:40
```

- 影响：项目约定「发布前安装的包与 tag 附件是同一份、哈希一致」，在本机 1.2.3 下**这个前提不成立**——任何一次重打都会换哈希，`.sha256` 只能证明「这一次的包没被改过」，不能证明「与上次相同」。归档与 Release 的哈希对照价值被削弱，只能退回「源码 commit + 构建记录」来确认来源。

### F6　包结构与 Linux 版不一致（低）

- 现象：Windows 包 22 个成员、含 3 个目录条目（`cmd/`、`config/`、`wizard/`）；Linux 包 26 个成员、0 个目录条目，多出的 4 个是 `META-INF` 下的 `checksums.json`、`developer.crt`、`signature.json` 与 `META-INF` 目录本身。
- 说明：差异主要来自「签名与否」，目录条目差异属于打包器风格差异，飞牛解包能处理。但如果有脚本按「成员数」或「是否含目录条目」做粗校验，会误判。

### F7　Windows 版 1.3.3 打包必失败，且失败仍返回退出码 0（致命）

- 现象：`fnpack build --nosign` 打印 `Verifying files...` / `Packing in progress...` 之后必失败：

```
Packing failed. Compress C:\...\Temp\fnpack.build-<n> file error : sync D:\...\.verify.fpk-<n>: Access is denied.
退出码=0
无 .fpk 产出
```

- 实测：2026-12-03 在本机复现，用的是官方直链 `static2.fnnas.com/fnpack/fnpack-1.3.3-windows-amd64`，文件 5,240,320 字节、SHA256 `4f00ce8d2b503229bd109a25ff0247254a45b1b9b436f063c2f26d73ad8a8a02`，与社区反馈的同一份文件逐字节一致。
- 根因（据社区定位并在本机印证）：1.3.x 在压缩落盘后，以**只读句柄**打开目标文件再调 `Sync()`；Windows 的 `FlushFileBuffers` 要求句柄具备写权限，于是 `ERROR_ACCESS_DENIED (5)`。POSIX 允许对只读 fd 执行 `fsync`，所以 Linux / macOS 不受影响——本机在 NAS 上用 Linux 版 1.3.3 打包成功，可作旁证。
- 危害等级：比 1.2.3 的任何一条都高。**退出码 0 会骗过所有基于退出码的检查**（包括本项目 v4.6.9 刚加的 `if ! fnpack build`），只有额外校验「产物是否存在」才拦得住。若直接替换 PATH 里的 1.2.3，发版流程会变成「每次失败但看起来成功」。
- 现状：官方下载页截至 2026-12-03 仍只提供 1.3.3；社区 2026-11-25 反馈，官方回复「跟进」，12-02 仍有用户复现。
- 处置：已在 `scripts/build-fpk.sh` 加硬拦——宿主是 Windows 且 `fnpack` 主版本为 1.3.x 时直接 FAIL，并提示改用 1.2.3 或把打包放到 Linux 侧。

### 附：一条被证伪的旧说法

项目文档曾记「第二次打包前先移走旧 `.fpk`，否则会把旧包打进去」。实测 1.2.3：把 `old.fpk` 放进被打包的源目录，产物里 `.fpk` 成员数为 **0**，不会被打进去。所以这条只对「产物目录 == 源目录且旧包在产物目录」的旧用法成立；当前脚本把源与产物分在 `packaging/fpk` 与 `dist`，本来就不受影响。

## 四、影响矩阵

| 缺陷 | 本地装包测试 | 上架审核 | 发版可复现 | 排查成本 |
|---|---|---|---|---|
| F1 版本不可查 | 无 | 无 | 低（易误用错版本） | 低 |
| F2 无签名能力 | 无（未签名可装） | **阻断**（必须签名包） | 无 | 中（文案误导） |
| F3 manifest CRLF | 可能装不上/解析错 | **阻断**（SOP 明令） | 无 | 中（需解包才发现） |
| F4 权限 0666/属主 0 | 依赖安装侧 chmod | 审核可能提 | 无 | 高（装完才知道） |
| F5 不可复现 | 无 | 无 | **高**（哈希对照失效） | 中 |
| F6 结构差异 | 无 | 无 | 低 | 低 |

## 五、v4.6.9 已做的兜底

1. `build-fpk.sh` 不再依赖 `fpk-verify` 的 `#!/usr/bin/env python3`，改为探测 `python3 → python` 后用解释器调用（Windows 的 Git bash 只有 `python`，直接执行会 `No such file or directory`）。
2. 打包后检测包内 manifest 是否含 CR：未签名包调用 `tools/normalize-fpk-manifest.py` **只替换 manifest 这一个成员**改回 LF（其余成员字节、权限、成员数不变，实测 22→22）；签名包不能动，遇到 CRLF 直接 FAIL 并提示在 Linux 上打包。
3. 打包前 `rm -f dist/verify.fpk`，防止打包失败时把上一轮旧包 `mv` 成本轮版本号；每处 `fnpack build` 都检查退出码。
4. 以上四条固化进门禁 G13（`scripts/check-gates-category.sh`，现共 11 项），并用 v4.6.3 的旧脚本做了反向验证：旧脚本命中 2 处未包裹调用、清理语句 0 处，门禁会 FAIL。

残留风险（本轮没解决）：

- **F4 权限问题未兜底**：行尾能改，权限改不了（改权限要重打 tar、会动到其他成员的元数据）。本机打的包仍是 `0666/0:0`。
- **F5 不可复现未兜底**：只能靠「归档时记录提交号 + 包哈希」缓解，不能消除。

## 六、建议

1. **Windows 侧不要升级 1.3.3**（2026-12-03 实测定论）：该版本在 Windows 上打包必失败且退出码为 0，比 1.2.3 更危险。Windows 继续用 1.2.3 打本地测试包，`build-fpk.sh` 已对「Windows + 1.3.x」硬拦。
2. **把「签名包」固定在 Linux 侧打**，且这一侧其实已经具备条件：NAS 的系统级 `fnpack` 就是 **1.3.3**（`/usr/trim/bin/fnpack`），实测打包成功、manifest 为 LF、文件权限 `0700`、外层 gzip 头 mtime 为 0。缺的只是证书：`fnpack cert status` 当前为 `missing`，而证书文件在仓库外 `_外置/密钥/飞牛开发者/developer.{crt,key}`，需要时 `fnpack cert import` 导入、签完即清理。
3. **可复现性改口径**（两个平台都做不到逐字节复现，见 F5）：归档时同时记录「源码 commit + 包 sha256」，对外说明「同 commit 可重打得功能等价包，但字节不保证一致」。
4. **安装侧兜底**：若要在 Windows 上继续出包，建议在安装验证单里固定加一条「装后检查 `bin/verify` 可执行位」，把 F4 变成可观测项，而不是靠运气。
5. **上报上游**：F3（manifest 强制 CRLF）、F5（包内时间戳不可复现）、F7（Windows 1.3.3 必失败 + 退出码 0）都属于可复现的打包器缺陷，适合整理成最小样本反馈给飞牛开发者群；反馈时只带一个最小 fpk 与两行命令，不要带业务包。

## 七、附录：完整取证命令

```bash
# 版本与命令面
fnpack
fnpack --version ; fnpack -v ; fnpack version
fnpack build --help
fnpack cert status

# 包内行尾与重排
tar -xzf <pkg>.fpk -O manifest | cat -A | head -6
tar -xzf <pkg>.fpk -O manifest | tr -cd '\r' | wc -c
diff <(tar -xzf <pkg>.fpk -O manifest | tr -d '\r') packaging/fpk/manifest

# checksum 覆盖范围
tar -xzf <pkg>.fpk -C "$W" && md5sum "$W/app.tgz" && grep -a '^checksum' "$W/manifest"

# 权限与属主
tar -tvzf <pkg>.fpk | head -5
tar -xzf <pkg>.fpk -O app.tgz | tar -tvzf - | grep 'bin/verify'

# 可复现性
fnpack build -d src >/dev/null && mv verify.fpk one.fpk
sleep 2
fnpack build -d src >/dev/null && mv verify.fpk two.fpk
md5sum one.fpk two.fpk
od -An -tx1 -N10 one.fpk
```
