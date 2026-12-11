# scripts/ 脚本索引

一行一个脚本：用途 + 踩坑。发版相关脚本按 `_规范/2026-12-03_重复流程脚本化与文档同步规范.md`（NAS 侧通用版）§三闭环顺序用。

| 脚本 | 用途 | 踩坑 |
|---|---|---|
| `sync-version.sh <X.Y.Z>` | 版本号一处改全改（6 处：server.go / manifest×2 / index.html / README / CHANGELOG 段标题） | CHANGELOG 只补段标题，正文人写；**manifest 的 changelog= 会被覆盖成 `v新版 …` 占位**（应用中心「本次更新」文案），升版本后必须从 `git show HEAD:packaging/fpk/manifest` 取回旧文案再补写，否则商店里只显示省略号（2026-12-10 踩过）；幂等，已是目标版本即通过；仓库外清单（状态卡/验证单/NAS 顶层/技能文档）脚本只提醒不代改 |
| `check-size.py` | 体量门禁：单文件 >2000 行、单函数 >300 行必须进 `size-baseline.txt` 且只降不升 | 已接进 `check-gates-category.sh` 的 G63；拆小后跑 `--update-baseline` 下压基线；无 git 的历史目录会读不到文件清单 |
| `check-duplication.py` | 重复实现检测：包内相似函数组数（≥18 行、≥75%）对比 `dup-baseline.txt` | 全仓约 17s，不进 quick-check，发版前必跑；`--top N` 打印最像的几组 |
| `build-fpk.sh` | 构建 + 打包 + 签名 + 自检 + sha256 + 归档，一条命令 | 构建前核对 6 处版本号，不一致即停；Windows 上 fnpack 1.3.x 硬拦（失败仍返回 0）；归档只在根目录存在时动手，不 mkdir |
| `build-cli.sh` | 单独构建 verifyctl CLI | 与 build-fpk.sh 同参数口径，别混用 |
| `quick-check.sh` | 本地门禁：gofmt + vet + 改动包测试 + 文档断言 | Windows 无法编译的包标 SKIP 以 CI 为准；`--all` 跑全部可编译包 |
| `check-gates-category.sh` | 按类别门禁（G1–G52，缺陷类别固化；末尾 `exit $fail` 必须保留，否则 FAIL 不阻断——G51 自检） | G5 需 Linux 测试二进制，非 Linux 标 SKIP 交 CI；新增门禁务必插在汇总+exit **之前** |
| `check-agents-md.sh` | 文档断言（版本一致、端口 18898、类型位置等） | 已挂进 quick-check 与 CI |
| `check-public-safety.sh` | 公开前把关：内网地址/绝对路径/凭据扫描 | 误报写 `.public-safety-allow`；本机真实值放 `.public-safety.local`（不进仓库） |
| `release-sheet.ps1` | 起草发版验证单（改动文件 + CHANGELOG 条目） | 已存在默认拒绝覆盖，`-Force` 才覆盖 |
| `code-map.sh [文件]` | 列建议阅读文件 / 单文件声明行号 | 省 Token 用，改大文件前先跑 |
| `install-skill.sh` | 同步 skills/verifyctl 技能到 $DSH_HOME | 先备份旧版再覆盖 |
| `add-license-header.sh` | 批量补许可证头 | 一次性工具，用完即归档 |
