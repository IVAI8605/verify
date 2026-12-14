# AGENTS.md — Verify查重助手

本文件是仓库内唯一的协作约定来源，自包含、不外链仓库外文档。硬约束（日志与调试前置、永不永久删除、备份先行、发版顺序、产物不入库）分散在下方「构建与测试」「版本与发布」「安全与权限」三节。

**下面的约束是上位约束**：不得违背。确需偏离的，必须先开 issue 或 PR 说明理由并取得维护者同意，不要自行豁免。

---

## 该读哪节

遇到下列动作，先读对应章节再动手：

- 新建或移动任何文件、目录之前 → 按 README「目录结构」定落点；构建产物与本地数据一律不进仓库
- 给文件或目录起名之前 → 沿用现有风格：目录小写、Go 文件用下划线分词、前端文件按职责命名
- 生成产物、要备份、要归档时 → 产物留在 `dist/`（已被 `.gitignore` 忽略），历史版本不随仓库分发
- 碰到密钥、口令、夹带凭据的普通文件时 → 不得写入仓库、日志、测试用例或文档示例
- 准备改动任何文件之前 → 先读「完成前自检」
- 要判断谁在什么时点审核、要不要留痕时 → 见「版本与发布」与「发版门禁」

---

## 项目补充

> 本节只补本项目特有的事实与约束；与通用规范冲突的不在此处自行豁免，确需偏离按文件头口径先问用户并登记。

本文件给在此仓库工作的 AI Agent 使用，也适合人类贡献者快速对齐约定。

### 跨项目经验教训（2026-12-04）

- **跑别人给的测试脚本先核 SCRIPT 路径**（dirvault 实测）：测试脚本里 `SCRIPT=../fpk/cmd/...` 假设它在 `packaging/fpk-tests/` 下，对方项目在 `pack/` 下时路径解析失败 → bash 静默找不到文件 → 断言「没删」反而假通过。核法：`bash -x` 跑一遍或先 `ls` 脚本路径存在性；断言「应删」的用例还要确认脚本真执行了（`bash -x` 看有没有 rm 调用）。
- **`wizard/uninstall` 会让 CLI 卸载被禁（2026-12-04 双项目实测确认）**：规律精确为「**卸载一个已带 `wizard/uninstall` 的实例**时，`appcenter-cli uninstall` 报 `please uninstall it from Web UI`」，与字段是否 required 无关。Verify 实测：4.8.0/4.8.1 升级成功（卸的是**没带**该文件的旧实例），4.8.2→4.8.3 被拦（卸的是**已带**的 4.8.2 实例）。CLI 无传 wizard 值的隐藏参数。**绕法已验证**：卸载前把平台侧副本 `/var/apps/<app>/wizard/uninstall` 临时移走 → CLI 卸载立刻成功 → 装新包时该文件**随包自动恢复**。`AI/_tool/bin/fnos-fpk-install` 已内置自动绕法（检测到就移走、失败则还原），升级不再需要手工处理。
- **ui/config 随包走（2026-12-04 真机验证）**：装新包时包内 `ui/config` 直接覆盖安装实例那份（实测：装前手动改旧端口形态→装后回网关形态）。注意 fnOS **卸载应用会清掉整个 `@appcenter/<app>`**（实测卸载后目录消失），所以「卸载→装」是平凡证明（先删后铺）；in-place 升级（不卸载）无 CLI 直测通道，唯一直接途径是开发者中心「测试设备」预览版下发。旁证：ui/config 是包内文件、实例与包字节一致、无运行期代码写它、应用中心升级=铺包。
- **状态分支文案要按 mode 而非布尔（2026-12-04 干净机实测）**：v4.8.7 干净机 `auth.mode=setup`（还没设密码，本机直连全拒），但概览页提示条按 `auth.required=true`（setup 态也为 true）显示「已启用访问密码」——文案与状态矛盾，用户截图发现。**规则**：`required` 表示「需要凭据才能进」，不表示「已设置凭据」；涉及「已启用/已设置」的文案必须按 `auth.mode`（setup/password/legacy_token）分支。G58 只断言了旧文案不回潮，没覆盖这条，待补门禁。
- **共享门禁脚本改动会影响所有项目**：`AI/_tool/bin/fnos-release-gate` 加 #41 时先拿 dirvault/tongchuan 包回归确认不误伤（都是 INFO、整体仍 PASS）才合入；设计成「无该功能则 INFO 不误伤」。

### 平台归因纪律（2026-12-12 立规）

- **先查证，再怀疑平台**。怀疑飞牛（应用中心、wizard、钩子、授权、卸载流程）行为异常时，
  必须先查本地存档的官方文档 `AI/_tool/docs/fnos-platform/llms-full.txt`（必要时查
  developer.fnnas.com 官方文档），确认平台的应然行为，再判断是不是平台问题。
- **归因分两层写**：「我们的代码/配置」与「平台行为」各自给证据。只有拿到官方文档依据，
  或做出可复现的对照实验，才能把结论写成「平台 bug」；否则一律先按我们的问题排查。
- 反例（2026-12-12）：卸载后数据没删，我依据 `wizard_purge_data=false` 提出「平台显示已勾选、
  提交 false 不一致」——查了自家 `packaging/fpk/wizard/uninstall` 才发现 `initValue` 本来就是
  `"false"`（默认不勾选、保留数据），平台与钩子全程正确。把脏水泼给平台会带偏整条排查线。

### 脚本化与文档同步（2026-12-03 立规）

遵循 NAS 侧通用版《重复流程脚本化与文档同步规范》（本仓为公开仓，按自包含要求不外链仓库外文档，规范全文在维护者的 NAS `_规范/` 下）。

- **触发条件**（满足其一即过清单）：版本号 6 处真源任一变动；版本相关提交（功能/修复/发版脚本/规范类）。纯 typo、纯注释、格式化跳过，回报写明「无需同步+原因」。
- **必查清单**（本项目自己的文件）：

  | 必查项 | 位置 | 同步内容 |
  |---|---|---|
  | 变更日志 | `CHANGELOG.md` | 新版本段（新增/改进/修复/升级说明，中文分组） |
  | 发布说明 | 无独立文件 | GitHub Release 说明引用 `CHANGELOG.md` 该版本段 |
  | 状态卡 | `项目状态卡.md`（gitignore，不入库） | 当前版本、真机证据 |
  | NAS 顶层速查 | `DSH/AGENTS.md` §8 | 无需同步：§8 自 2026-12-09 起只放指针，版本以本项目状态卡/README 为准 |
  | 技能文档 | `skills/verifyctl/SKILL.md` | 路径/端口/版本号；改完跑 `install-skill.sh` |
  | 文档索引 | `docs/README.md` | 新文档登记一行 |
  | 根 README | `README.md` | 「当前版本」行 |
  | 版本号一致性 | 6 处：`internal/web/server.go` / `packaging/fpk/manifest` 的 `version=` 与 `changelog=` 前缀 / `internal/web/ui/index.html` 的 `#ver` / `README.md` / `CHANGELOG.md` 段标题 | `bash scripts/sync-version.sh <X.Y.Z>` 一处改全改 |

- **发版闭环**：`sync-version.sh` → `build-fpk.sh`（构建+签名+自检+sha256+归档）→ 对外发布版才做飞牛真机卸载重装 → 文档同步；日常迭代只走本地（两级节奏与授权要求见「版本与发布」）。
- **脚本索引**：`scripts/README.md`（每个脚本一行：用途+踩坑）。

### 项目是什么

飞牛 NAS（fnOS）上的重复文件清理工具：单个 Go 二进制 + 内嵌中文 Web UI + 本地 SQLite，通过 `.fpk` 分发给飞牛应用中心。

- 精确查重：大小 + 头尾各 4KB 预哈希 → BLAKE3-256 全量哈希
- 同名分组：按文件名归组
- 相似视频：5 秒音频频谱指纹 + 3 帧 dHash，阈值附近二次校验
- 相同片头：前 N 秒（1–300s）音频指纹 + 3 帧 dHash
- 隔离区、实时监控（fsnotify）、CSV/HTML 报告、选择助手、虚拟滚动
- 操作记录（审计）：`op_log` 表 + 内嵌「操作记录」页，删除类操作先记账再动手，可按条件查询并导出 CSV

### 技术约束（不要轻易打破）

- Go 1.26，`CGO_ENABLED=0` 交叉编译到 `linux/amd64`；SQLite 使用纯 Go 的 `modernc.org/sqlite`
- Web UI 通过 `go:embed ui` 内嵌，**不允许引入 CDN 或运行时前端依赖**；v3.0.0 起 `ui/` 含 `index.html` + 8 个经典脚本（helper/api/api-files/settings/view/modal/onboarding/app）+ `styles.css`，由 `index.html` 按顺序 `<script defer>` 引入
- 前端零构建是刻意的部署优势；如需拆模块，必须保证产物仍是单文件并由 `go:embed` 引用
- **v4.0.0 起：响应契约是具名 struct（不改变零构建形态）**。规则：
  - **所有 `writeJSON` 的响应体都必须是 `internal/web/contracts*.go` 里的具名 struct**，不再用 `map[string]any`。
    字段名写在 struct 的 json tag 上，编译器能查出来；写在 map 字面量里则只有字面量知道。
  - **json tag 是前后端字段名的唯一真相源**：改 tag → 跑 `python3 tools/gen_types.py` 重新生成前端类型。
    `webtypes/types.d.ts` 是**自动生成**的，不要手改（手改会被下次生成覆盖）。
  - **`omitempty` 是陷阱**：原 map 里显式写出的键，即使值为 0/false/"" 也一定会出现在 JSON 里；
    struct 的 `omitempty` 会在值为零时把键整个省掉，前端 `out["done"].(float64)` 会 panic。
    所以：原 map 里无条件写出的键 → struct 里**不要**加 omitempty；
    原 map 里条件添加的键（值可能为空）→ 才用 omitempty。
  - **同一个 struct 服务多个键集合不同的接口是不行的**：要么按键集合拆成多个 struct，
    要么用 omitempty 精确表达「这处不写这个键」。改造时用 `tools/compare_json_keys.py` 核对。
  - 类型声明放 `webtypes/`，**不得放 `internal/web/ui/`**——`ui/` 整个目录被 `go:embed` 内嵌，放进去会把编译期文件打进二进制（`check-agents-md.sh` 断言位置）
  - 仍是**零 npm 运行时依赖**：`node_modules/` 只装 `typescript` 一个 devDependency，不进版本库，不进二进制
  - **禁止向系统盘 /tmp 放文件**：系统盘仅 32G，/tmp 曾被构建/测试残留写爆。`/tmp/verify-*`、`/tmp/gocache-verify`、`/tmp/vb/` 等仅限一次性验证，用完立即清；长期测试数据与二进制残留一律落 `AI/Verify/cache/` 或 `Y:/归档/Verify/`，不得长期占用系统盘。
  - 前端类型门禁只阻断**真实类型错误**（字段拼错、对象字面量重复键、参数类型不符）；`TS2339`（属性不存在于 HTMLElement/Element）当前是已知噪音，不阻断——因为 `getElementById` 返回类型没有收窄到具体元素类型
  - **改响应结构后必须跑这两条验证**（它们是「零行为变更」的保证）：
    ```bash
    # 1) 逐接口比对 JSON 键集合（与改造前的源码比，需有基准目录）
    python3 tools/compare_json_keys.py --old <改造前源码目录> --new .
    # 2) 起新旧两个实例实抓响应对比
    python3 tools/compare_api.py --old <旧二进制> --new <新二进制>
    ```
- 直接依赖 7 个（fsnotify、cpuid、blake3、modernc sqlite、golang.org/x/image、golang.org/x/text——GB18030 解码（v3.12.0 修非 UTF-8 文件名）、go-pinyin——拼音音序键，均纯 Go 无 cgo）。新增依赖前先证明必要
- 繁简转换**不引入第三方库**：沿用 OpenCC 上游 Apache-2.0 的词典数据（内嵌在 `internal/engine/data/opencc/`，归属见该目录 `NOTICE.md`），前向最大匹配在 `internal/engine/data/` 自实现。原因是原依赖链里的 `github.com/liuzl/cedar-go` 为 GPL-2.0，静态链接会污染本项目的 MIT 分发；替换时用旧实现输出固化了对齐样本（`internal/engine/data/dict_test.go`）
- 视频分析复用系统 `ffmpeg`/`ffprobe`，不打包静态 FFmpeg
- 内嵌字典/规则数据（internal/**/data/）总量 ≤50M（`check-agents-md.sh` 断言，v1.31 护栏）
- `packaging/fpk/cmd/` 的 `install_init`、`uninstall_init`、`upgrade_init`、`upgrade_callback` 是 fnpack 1.2.3 实测强制要求的（缺文件直接打包失败），不能删；占位脚本至少要写一行日志，避免钩子静默空跑
- **飞牛上架结构约定（2026-11-26，按 developer.fnnas.com 官方文档）**：
  - 包图标 `ICON.PNG` 必须是 **64×64**、`ICON_256.PNG` 是 256×256（旧包曾把 `ICON.PNG` 误做成 256×256，已修）；入口图标 `app/ui/images/icon_64.png`/`icon_256.png` 是独立的一套，别混
  - **发布者/维护者身份固定 `IVAI8605`**：`manifest` 的 `maintainer` 与 `distributor` 都写 `IVAI8605`，`maintainer_url` 用 `https://github.com/IVAI8605/verify`。**除非特殊情况并经维护者登记**，不得改成别值（写错会把包挂到错误身份下、审核认错发布者）。`check-gates-category.sh` G54 断言。
  - `manifest` 上架审核会看 `maintainer_url`、`os_min_version`、`changelog`、`platform`（只有 amd64 二进制就写 `x86`，不要写 `all`）；字段名是 `changelog` 不是 `change_log`
  - `os_min_version` 填**能支持的最低系统版本**，别照抄开发机版本：v4.2.1 曾按开发机填成 `1.2.1200`，结果 1.2.1000 用户被应用中心拦下装不上，v4.3.1 已下调为 `1.2.1000`。本应用是静态 Go 二进制，只用文档级稳定接口（`TRIM_PKGVAR`/`TRIM_APPDEST`/`TRIM_SERVICE_PORT`、`service_port`、`type=url`、系统 ffmpeg），不随系统小版本变化；调低前仍要在目标版本真机装一次
  - 应用入口 `type=url` 是官方文档认可的打开方式（浏览器标签页），不是只能用 `iframe`；管理员专属用 `allUsers=false` + `control.accessPerm=readonly`
  - **访问模型：飞牛统一网关 + 本机 CLI 端口（2026-12-03 v4.8.0 起）**：
    - 外部访问走 `gatewayPrefix=/app/verify` + `gatewaySocket=app.sock`（`ui/config` 的 `type=iframe`），复用 NAS 登录态，**不对外监听端口**。`manifest` 无 `service_port`、`checkport=false`（官方网关标准配置；niudao/speedtest 实测同款，fpk-verify 平台规则已验证接受）。
    - 同时保留一个**仅绑 `127.0.0.1:18898`** 的本地 TCP 端口，专供本机 CLI（`verifyctl`）/ PartZ 直连，对外不可达。`main.go` 用**两个 `*http.Server` 共享同一 handler**（同一实例不能重复 listen）分别 `Serve` unix/tcp listener。
    - **网关身份信任**：只有 Unix listener 经 `http.Server.ConnContext` 注入 `WithGatewayConn(ctx)` 标记的连接才信任 `X-Trim-Userid/Isadmin/Username`；TCP 直连即使伪造头也不当身份（防绕过网关）。应用保留自身密码鉴权，身份头默认不参与鉴权（单用户工具）。
    - socket 目录需可写（应用用户 bind）：`cmd/main` 对 `${TRIM_APPDEST}` `chgrp $TRIM_GROUPNAME` + `chmod 0770`，启动前清理崩溃残留 socket。
    - 安装/升级向导**不再收集端口**（网关形态无需选端口）。旧版 v4.6.8–v4.7.0 曾固定/自选端口，v4.8.0 起统一网关取代。
    - `scripts/check-agents-md.sh` 断言：ui 网关入口（/app/verify + app.sock + iframe）、manifest 无 service_port 且 checkport=false、cmd/main 用 --unix + 127.0.0.1、main.go 有 ConnContext+WithGatewayConn、向导不再收集端口
  - fnpack **1.3.3** 起默认要求开发者证书签名。`scripts/build-fpk.sh` 已按证书状态自适应（2026-12-02 加固）：
    - 已 `fnpack cert import` 开发者证书 → 自动出**签名正式包**；打包后校验包内 `META-INF/signature.json`，**缺失即 FAIL 退出**（防止「以为签了其实没签」把未签名包当正式包发）
    - 未导入证书 → 退回 `--nosign` 出未签名包（仅限本地调试，打 WARN，构建不中断）
    - `--nosign` 不能与 `--key`/`--cert` 同用；自签证书导入会被拒（`Invalid certificate`），证书只能从飞牛官方申请
    - 注：签名只解决上架/信任，不改变本机 CLI 安装行为（仍打印 `Accepting package signature risk for local application`、仍需先卸载再装，2026-12-02 实测）
    - **打包后自检（2026-12-02 加）**：产物交给共享自检器 `AI/_tool/bin/fpk-verify`——已签名包查 `checksums.json` 逐文件 SHA-256 与证书 DER 指纹，未签名包加 `--allow-unsigned` 只查结构；不通过即 FAIL。另在构建前拦截 manifest 的 CRLF（飞牛用 shell 解析，CRLF 会解析错甚至装不上）
      - 该自检器是 `#!/usr/bin/env python3`。Windows 的 Git bash 通常只有 `python`，`build-fpk.sh` 因此显式探测 `python3 → python` 再用解释器调用；**不要改回直接执行 `"$FPK_VERIFY"`**（v4.6.9 修）
      - **Windows 版 fnpack 会把包内 manifest 重写成 CRLF**（1.2.3 实测），哪怕源文件是 LF（v4.6.6 包内实测 CR=18，v4.6.9 复现）；同时会把权限写成 `0666`/属主 `0:0`、并在包内写入打包时刻的时间戳（两个平台都不可复现）。未签名包由 `tools/normalize-fpk-manifest.py` 只替换 manifest 这一个成员改回 LF（其余成员字节、权限、成员数不变）；签名包带 checksums 与证书指纹不能事后改，遇到 CRLF 直接 FAIL 并提示在 Linux 上打包。这两条由 G13 断言
      - **Windows 上的 fnpack 1.3.x 一律不许用**（2026-12-03 实测定论）：1.3.3 Windows 版打包必失败（`sync: Access is denied`），而且**失败仍返回退出码 0、不产出文件**，`if ! fnpack build` 抓不到。`build-fpk.sh` 已按「宿主 Windows + 主版本 1.3」硬拦。要 1.3.3 的能力就去 Linux 侧——NAS 系统自带的 `/usr/trim/bin/fnpack` 就是 1.3.3，打包与签名都在那边做
    - 打包硬约束见 `AI/_tool/docs/2026-12-02_飞牛FPK签名自检与上架要点.md`：入口 ID ≤32 字符且与 `ui/config` 一致、`appname` 升级时不能改、**签名后不要再动包**（补执行位/转行尾必须挪到打包前）
  - **平台规则（2026-12-02 官方更新）**：`service_port` 里写向导变量（`${wizard_port}`）或多端口时，`os_min_version` 必须 ≥ `1.2.1200`。本包已定：`os_min_version` 保持 1.2.1000，**不声明 `service_port`、走统一网关**（见上条，v4.8.0），无多端口/向导端口诉求；`platform=all` 需同时提供双架构产物；`run-as=root` 无法上架（GPU 用 `join-groups`）；文件接口按真实 `/vol*` + 授权目录 + 卷边界校验，读/写/删分别校验；**不能用 `st_dev+inode` 长期识别文件**（用文件系统 UUID）；可选 `feature.app` 配 App WebUI 容器（App ≥1.36.0）。规则速查：`AI/_tool/docs/2026-12-02_飞牛开放平台更新解读与上架规则.md`，官方原文存 `AI/_tool/docs/fnos-platform/llms-full.txt`
  - **向导禁止使用 `switch`（2026-12-12 立规，#42 门禁）**：`wizard/install|upgrade|uninstall|config` 里的选项一律用 `radio`（或 `checkbox`/`select`），每项在 `label` 里直接写明后果，默认项由 `initValue` 指向。原因是飞牛的 `switch` 显示状态与提交值不同步（`initValue: "false"` 被渲染成「打开」，提交仍是 `false`），且点击有毛刺（点三次不切换、第四次才生效）——三组真机对照见 `cache/缺陷记录-20261211.md`。另：`switch.helpText` **不解析 HTML**（会露出 `<b>` 标签），说明文字要放 `tips` 或选项 `label` 里。共享门禁 `fnos-release-gate` **#42** 断言。
  - **卸载可选删除数据（v4.8.2）**：`wizard/uninstall` 提供「同时删除应用数据」开关，**默认关闭**（不勾选保留数据，重装可续用）；`uninstall_init` 读 `wizard_purge_data`，仅 `true/1/on/yes` 才删，且只删严格匹配的 `*/@appdata/verify`（`TRIM_PKGVAR` 不符即拒绝，防越界）。**fnpack 坑**：`switch` 的 `initValue` 必须是字符串 `"false"`，写布尔 `false` 会报「JSON format or content validation failure」打不了包。共享门禁 `fnos-release-gate` **#41** 断言：声明了删数据选项则默认必须保留 + 有卸载脚本（变异测试 M5/M6）。
  - 上架提交走飞牛粉丝群 → 社区主理人 → 「应用中心开发者先锋交流群」，另需真实界面截图；手动安装仅用于本地测试，不作为公开分发方式

### 长任务并发（v3.18.0 起硬约束）

- 任何会吃 CPU / 磁盘 / ffmpeg / 数据库写入的长任务（扫描、健康检测、视频/片头分析、剪除、转码、cropdetect、索引体检、清理计划、空目录清理、批量隔离与恢复/永久删除/清空、改名、导入）**必须**在动手前调用 `internal/engine` 的 `acquireTask(...)`，向 `internal/taskguard` 声明资源与独占组；冲突时拒绝启动并说明占用者，不允许静默并行。
- 新增长任务必须同步 `taskguard.Kind*`、`/api/tasks` 的展示名与本节清单；`scripts/check-agents-md.sh` 会断言 `acquireTask(taskguard.Kind` 的接入点不少于 7 处。
- 优先级固定：`userPaused`（用户暂停）> 闸门拒绝 > `diskBusyNow` 等待 > 正常执行；配置开关 `task_guard_enabled` 关闭时回到 v3.15 行为。

### 构建与测试

```bash
# 本地调试
go build -o verify .

# 目标平台静态构建
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags "-s -w" \
  -o packaging/fpk/app/bin/verify .

# 单元测试
go test ./...
go test -race ./...        # Windows 需要 gcc；CI 在 ubuntu-latest 执行

# 本地门禁（推荐：格式 + vet + 改动包测试 + 文档断言，输出 ≤20 行）
bash scripts/quick-check.sh

# 打包（产物输出到 dist/verify-<版本>.fpk，避免污染根目录）
bash scripts/build-fpk.sh
```

注意：

- 测试中存在 Linux 风格的绝对路径断言（以 `/` 开头的卷路径），**不要把 Windows 的测试失败直接当成代码 bug**；以 CI（ubuntu）为准
- `packaging/fpk/app/bin/verify` 与 `dist/verify-<版本>.fpk` 是构建产物，已被 `.gitignore` 忽略，**不要提交**
- 涉及 `syscall.Stat_t` / `Statfs_t` 的包（engine、watch、web）在 Windows 目标下无法编译，`go vet` / `go test` / `gosec` / `errcheck` 都必须带 `GOOS=linux`；否则 SSA 分析会被跳过，taint 类规则不会执行
- **不要凭印象断言工具是否存在**。`fnpack` 官方提供 Windows x86 版本（当前 `fnpack-1.3.3-windows-amd64`，下载后去掉后缀即可运行），需自行安装并加入 PATH；`scripts/build-fpk.sh` 启动时会检查。同类判断一律先查官方文档
- **公开前把关**：`bash scripts/check-public-safety.sh` 已挂进 `quick-check` 与 CI，扫三处（HEAD 树、待提交差异、可选 `--history`）。零容忍内网地址、本机绝对路径、邮箱、账号、令牌、私有仓地址、构建产物（`docs/` 自 2026-11-17 起随仓库分发，其内容由上面这些内容级规则覆盖，不再按路径整目录拦截）；`/volN/`、`_外置`、`_tool` 只提示。确属误报的写进 `.public-safety-allow`（`glob<TAB>规则<TAB>原因`），门禁会逐条打印放行记录；本机真实值（账号、机器名、姓名）放 `.public-safety.local`，该文件不进仓库
- **按类别门禁（2026-12-01 起）**：`bash scripts/check-gates-category.sh` 把已发现的**缺陷类别**固化成自动检查（其中 G5 需要运行 `internal/web` 的 Linux 测试二进制，在 Windows/macOS 本机明确 SKIP、交 CI，不要把它当成失败）——契约（响应体必须具名 struct、解码错误统一 `friendlyDecodeError`）、吞错指标（Go `_ =` 与 JS 空 catch 只降不升，基线在 `scripts/gate-baseline.env`）、配置字段必须进 `/api/status` 状态视图、版本五处一致（G7 同时校验 manifest `changelog=vX.Y.Z` 前缀）、前端 `api()` 返回值误用（G8：括号配对定位 `api()` 调用结束行后禁止 `.json()`/`.blob()`，`raw:true` 放行）、非测试代码禁止直接 `os.WriteFile`（G9，落盘统一走 `engine.WriteFileAtomic` / `config.writeFileAtomic`）、平台差异测试清单 `scripts/platform-noise.txt` 的有效性（G10，清单条目必须真实存在且有原因）、外部工具多可执行名探测（G11，`python3` 必须兼容 `python`）、门禁脚本禁止无条件交叉执行 `go test/run`（G12）、打包脚本的退出码/旧产物清理/包内 manifest 行尾/解释器探测（G13）、代码体量只降不升（G63，`scripts/check-size.py` + `scripts/size-baseline.txt`）；已接入 `quick-check` 与 CI。**缺陷类别台账**（类别→症状→历史例子→门禁→回归→状态）与「发现新类别就补一条门禁/回归」的流程见 `docs/开发门禁-按类别.md`。目标是同一类缺陷不再复现，而不是每轮重新踩同一批坑

### 开发工作流（省 Token 优先）

会话成本主要来自「整文件读入」和「全量命令输出」。按下面做，质量不降：

1. **定位再读**：改大文件前先拿行号索引，再用 `Read(offset/limit)` 只读目标段。`bash scripts/code-map.sh` 列出建议按需阅读的文件；`bash scripts/code-map.sh internal/web/ui/view.js` 输出该文件的顶层声明行号。不要整读单个 JS 模块（`view.js`/`api.js` 仍各约 1500 行）。
2. **一条命令验证**：`bash scripts/quick-check.sh` 依次跑 gofmt、`GOOS=linux go vet ./...`、工作区改动包的测试、`check-agents-md.sh`，失败才展开末尾日志。Windows 无法编译的包会标 `SKIP`，以 CI 为准；非 linux 主机上与 `scripts/platform-noise.txt` 登记项同名的失败也报 `SKIP`（平台差异，清单外仍照常阻断）；发版前用 `--all` 跑本机全部可编译包，`-race` 与 lint 交给 CI。
3. **读历史要有边界**：`CHANGELOG.md` 只读前 60 行（新版本段插在开头说明行之后）；`docs\` 下的方案文档先读文件头部「阅读顺序」，不整读几十 KB 的旧报告；`.workbuddy/memory` 只读 `MEMORY.md` 与当日文件。
4. **不重复求证**：技术约束、版本号位置、真机路径、发布流程等文档已写明的事实直接引用；只有怀疑文档过期时才核对代码。
5. **CI 日志按需取**：只看失败步骤 `gh run view <run-id> --log-failed | tail -40`；成功只记结论，不拉全量日志。
6. **审查先定范围**：审查 / 盘点类会话开场先按下面「审查范围白名单」确定读取范围，不在归档目录里做递归 glob / grep。

常见任务的起点：

| 任务 | 先读 |
|---|---|
| 前端交互 / 页面 | 按职责找 `helper.js`/`api.js`/`settings.js`/`view.js`/`modal.js`/`app.js` + `styles.css` 的 `:root` |
| 扫描 / 健康 / 剪除 / 转码 | `engine.go` 相关段 + 对应子文件 |
| 接口 / 鉴权 / 路径校验 | `server.go` 相关段 + 本文「安全与权限」 |
| 数据 / schema / 候选查询 | `store.go` 相关段 + 本文「代码风格」数据库条 |
| 发版 | 本文「版本与发布」 |
| 真机运行时审计（合成语料跑扫描/去重/隔离/恢复） | `tools/runtime-audit/README.md`，配置在 `cache/runtime-audit/config.json`（已忽略，不进库） |
| 接手 / 交接 / 续接会话 | `README.md` + 本文件 + `CHANGELOG.md` 顶部版本段，再按需看 `docs\` |

#### UI 验证必须覆盖真实入口（2026-12-12 立规）

- **两个入口都要跑**：直连（`127.0.0.1:18898`）与飞牛统一网关（`/app/verify`）。两者页面根不同，
  前端所有 `/api` 请求必须经 `apiURL()`/`api()` 才在网关下成立；只在直连下测过，等于没测网关。
  2026-12-12 的真机 404（新建查重目录树）就是这么漏的：e2e 全指向直连端口，网关路径一次没跑。
- **接口失败要硬断言**：e2e 不能只看「页面白不白、按钮点得动」。接口 4xx/5xx 后页面往往仍渲染空态，
  肉眼会读成「没数据」。断言口径改为「请求非 2xx 即失败」。
- **`tools/ui-e2e/*` 目前只支持直连**；新增网关模式时同步 README 与该节。
- **写请求的同源校验不能依赖 Host（2026-12-14 立规，源头是上架审核 403）**：飞牛统一网关会改写 `Host`，
  应用按 `Origin.host == r.Host` 判同源必然失败。网关连接（`IsGatewayConn`）跳过该比对，
  但仍要求写请求带 `X-Requested-With: verify`，且 `Sec-Fetch-Site: cross-site/same-site` 一律拒。
  仿真测试时必须同时用 `gateway-proxy.mjs --rewrite-host localhost --strip-sec-fetch`，
  只转发原始 Host 会把这类问题遮住（实测遮了一整天）。
- **交付前必须贴签名证据（2026-12-14 立规）**：`dist/` 的最新包必须带 `META-INF/signature.json`，
  并在回报里贴 `fpk-verify` 的 `签名: RSA-SHA256 · 证书指纹 …` 那一行。原因：同日出现过
  `fnpack cert status` 瞬时非 ready → 构建走 `--nosign`，只打 WARN，产物被当成可交付物交出去。
  现在有两道兜底：`build-fpk.sh` 产物生成后复检、门禁 **G67**。
- **持锁期间不做慢操作（2026-12-14 立规，门禁 G68）**：`Lock()` 到 `Unlock()` 之间（`defer` 解锁视为整个函数）
  不得出现网络调用、文件读写/stat、起外部进程、`time.Sleep`。锁内做 I/O 会让所有并发请求排在这把锁后面，
  表现为「页面卡死」：当天两处实例是授权清单查询（卡 2 秒+）与转码编码器探测（最长 45 秒）。
  确属必要（如有界 5 秒的显卡探测）要写进 `scripts/lock-io.py` 的 ALLOW 并说明理由。
- 前端门禁 **G65** 兜底（三条）：禁 `fetch('/api...')` 字面量；`fetch(` 调用点总数只降不升（基线 7）；
  `fetch(...)` 的实参必须是 `apiURL(...)` 或上文 8 行内由 `apiURL` 赋值的变量（挡 `const url='/api/x'; fetch(url)` 这种形状——
  本轮 404 就是这么写的，前两条全绿）。

#### 审查范围白名单（审查类会话开场先定范围）

全面审查项目前先按这张表划线，不要「先把项目全读一遍」。**审查 / 盘点类会话开场必须先按此表确定读取范围，不得在归档目录里做递归 glob / grep。**

- **必读范围**：`internal/`（按大文件分段读）、`scripts/`、`packaging/fpk/`（不含 `app/bin/`）、`AGENTS.md`、`CHANGELOG.md` 前 60 行。
- **禁读范围**：`cache/_patchcheck/`（整仓旧副本，400+ 项）、`dist/`、`app/bin/`、任何 `*.fpk`、`*.test`、`*.db`、`*.png`、`*.jpg`。
- **理由**：列举噪音按文件数算，历史归档目录曾有数千个文件（2026-11-09 已整体移出仓库，由维护者保存在仓库外）；字节大的是 `dist` 与二进制产物，误读一次就吃满上下文。
- 需要确认「某文件是否存在 / 多大」时，用只统计元数据的命令（`Get-ChildItem ... | Measure-Object`），不要读内容。

### 真机验证（飞牛）

- 使用飞牛官方 CLI（`trim-cli`）通过 HTTP API 访问 NAS（OAuth PKCE 登录，禁止索取/代填账号密码）
- 应用数据目录：fnOS 默认 `@appdata/verify/data`（`verify.db`、`logs/verify.log`、`cache/`）
- Web UI：经飞牛应用中心图标入口 `/app/verify`（统一网关，复用 NAS 登录态，v4.8.0 起）；本机 CLI 用 `http://127.0.0.1:18898`；`/api/status` 可用于只读探测
- 写操作前先做只读探测（`system info`、`file ls`、`storage pools`），写后立即回归；一次只做一个可解释的写操作

### 版本与发布

版本号当前硬编码在 **5 处**，改动时必须同步：

1. `internal/web/server.go` 的 `const Version = "x.y.z"`
2. `packaging/fpk/manifest` 的 `version=`
3. `internal/web/ui/index.html` 的 `#ver` 占位（`vX.Y.Z`）
4. `README.md`（当前版本）
5. `CHANGELOG.md`（新增版本段落，插在开头说明行之后）

另有**一处派生副本**必须跟着改：`packaging/fpk/manifest` 的 `changelog=vX.Y.Z …` 前缀（应用中心「本次更新」直接读它，前缀落后会让用户看到旧版本文案）。它由 `scripts/check-gates-category.sh` 的 G7 与 `scripts/check-agents-md.sh` 一起断言，不单独算版本源。

约定：

- 提交信息使用 Conventional Commits：`feat:` / `fix:` / `docs:` / `refactor:` / `chore:`
- 每个版本在本地打 `vX.Y.Z` tag；只有对外发布版才创建 GitHub Release（附件只挂该版 `dist/verify-<版本>.fpk`）
- **安装包文件名必须带版本号**（2026-11-07 起）：`scripts/build-fpk.sh` 从 manifest 读 `version=`，产物固定为 `dist/verify-<版本>.fpk`，Release 附件沿用同名；不要再用无版本号的 `dist/verify.fpk`
- **大版本发布顺序（2026-11-02 调整）**：本地门禁 → 构建 `dist/verify-<版本>.fpk` → 飞牛正式「卸载 → 重装」并真机验证功能 → 提交 → tag → push → GitHub Release。Git 四项仍打包执行、不逐项确认；**真机验证不通过就先修，不发布**，数据目录必须保留。这条只适用于「对外发布的那一版」，日常迭代按下方两级节奏走
- **推送需明确授权（2026-11-15 起，硬约束）**：未经用户明确授权，不得把本项目的代码、tag、Release 或安装包推送到 GitHub；建仓、改可见性、上传附件与 `gh release create` 同属推送类动作，一并适用。本地构建、`_外置` 归档、本地备份不受限制。**默认状态是「不发」**，只有用户明确说发，才执行 push / tag / Release / 上传附件——「门禁全绿」「验证通过」都不构成授权
- 构建统一走 `scripts/build-fpk.sh`（带 `-buildvcs=false`），保证发布前安装的包与最终 tag 附件是同一份、哈希一致。脚本**默认**附带两个本机动作，公开克隆下会自动降级、不影响构建：
  - 跨项目规范检查：默认取仓库上一级的 `_tool/spec-check/check-spec.ps1`，文件存在且 `pwsh` 可用就执行，FAIL 即中止发版；找不到只打一条 WARN（含期望路径）后继续
  - 归档：默认根为仓库上一级的 `Y:/归档/Verify查重助手`，**仅当该目录已存在**时把包与 `.sha256` 成对放进 `release-v<版本>/`；目录不存在或同名归档已存在时打 INFO / 拒绝覆盖，不会 `mkdir` 出目录树
  - 两者都可用环境变量 `SPEC_CHECK`、`RELEASE_ARCHIVE_ROOT` 覆盖
- **两级发布节奏（2026-11-15 起，与上一条授权要求配套）**：
  - **日常迭代只走本地**：改代码 → 同步五处版本号 → `CHANGELOG.md` 新增版本段 → 写 `cache/验证单/v<版本>.md` → `bash scripts/build-fpk.sh` 产出 `dist/verify-X.Y.Z.fpk` → 归档到 `Y:/归档/Verify/release-vX.Y.Z/` → 本地 commit + 本地打 tag。**不 push、不建 Release**
  - **重大更新才对外发布一次**：`git push origin main`（不带 `--tags`）→ 只推当前这一版的 tag → 建一个 Release，只挂这一版的 fpk 附件；中间版本的安装包一律不上传
  - **禁止 `git push --tags`**：本地 tag 会累积多版，一条命令就把每个中间版本都变成公开发布页。要发哪版就显式写全：`git push origin main vX.Y.Z`
  - **Release 说明写累积差异**：描述「自上次对外发布基线（如 `v3.26.1`）以来的变更」，按主题合并成几组；不逐条罗列中间版本的 commit 或 CHANGELOG 条目
  - **本地 tag 与远端 tag 不一致是预期状态**：远端只保留对外发布版的 tag；需要完整版本对照时以 `Y:/归档/Verify/` 下的 `release-v*` 归档目录为准
  - **飞牛「卸载 → 重装」真机验证只在对外发布的那一版做一次**；日常本地迭代按验证单执行即可
- 非大版本补丁在本地同样先构建、按验证单做真机冒烟再提交；纯文档或仅文案版本可免重装
- CHANGELOG 按「新增 / 改进 / 修复 / 升级说明」分组，使用中文
- 后续计划：用 `-X verify/internal/web.Version=...` 注入版本（需先把 `const` 改为 `var`），并用 `git-cliff` 从提交生成 CHANGELOG
- **产物归位（2026-11-13 起）**：项目内 `dist\` 只留最近 2–3 个 fpk 副本；维护者另外在仓库外保存全部历史版本发布包（一版一目录，目录名与 tag 一致）

#### 发版门禁：验证单与关门三问（2026-11-08 起）

发版前必须有 `cache/验证单/v<版本>.md`。它是「本次改了什么」和「本次要验什么」之间唯一的对应物；
没有它，真机冒烟靠记忆挑几项，改了三件事只验两件也没人会察觉。

- 起草：`pwsh -NoProfile -File scripts/release-sheet.ps1`
  （改动文件取自 `git diff HEAD` + `git ls-files --others`，改动条目取自 CHANGELOG 顶部版本段，套 `scripts/templates/验证单.md`）
- 已存在的验证单默认拒绝覆盖，防止冲掉已填的证据；确认旧单还没填证据时才加 `-Force`
- `/cache/` 已被 `.gitignore` 忽略：验证单留在本机，不进仓库、不随 tag 发布
- **关门三问，三条全过才能提交 / tag / Release**（与 `scripts/templates/验证单.md` 顶部勾选栏同文）：
  1. 验证表行数 ≥ CHANGELOG 条目数（合并同类项要在「来源」列写明合并了哪几条）
  2. 证据列没有空行
  3. 「未验证项」为空，或每一条都标了 `N-A` 并写明原因
- 结论只允许 `PASS` / `FAIL` / `N-A` / `BLOCKED`；证据必须是「命令 + 一行关键输出」或截图文件名，
  **不接受「正常」「已验证」这类叙述**；`FAIL` 与 `BLOCKED` 一律不发版
- 门禁没跑成（本机 bash 不可用、Linux-only 包无法编译等）必须在验证单的「等价替换」栏写清：
  为什么跑不了、替代命令、覆盖了原门的哪几项、结果；**整栏空白视为没跑门禁**

### 代码风格

- 注释、日志、用户可见错误一律中文；错误信息采用「中文描述（英文原错误）」。`internal/apperr` 提供统一封装，但**目前只有 `internal/engine` 接入**，`store` / `web` / `video` 仍各自拼中文串；改到相关代码时优先收敛，不要把这个当成已完成的现状
- 日志走 `internal/applog`，不要直接 `fmt.Println`
- 文件系统错误、ffmpeg 错误要保留原始 stderr 到日志，界面只展示摘要
- 配置校验集中在 `internal/config`；当前 `Load` 与 `Replace` 有重复校验，改动时优先抽公共函数
- 数据库：SQLite WAL；schema 用 `CREATE TABLE IF NOT EXISTS`，新增列必须给出兼容旧库的迁移路径；哈希算法/指纹算法变更必须让旧缓存失效
- 改名入口必须同步索引（v3.10.0 GUARD-01）：任何改名 / 移动函数都要同时更新 `files`（`path` / `name` / `ext`）与 `health_results`（删旧路径的全部行），参考 `internal/engine/group_rename.go` 的四步模板；批量改名用 `store.RenameFilePathsBatch` 只改路径字段、不重算指纹，避免几千个文件一起改名时读满磁盘
- 大函数（`store.go`、`engine.go`、`server.go`）改动时优先拆小，新增函数保持单一职责
- **第二次出现即抽（2026-12-11 立规，台账 C75）**：同一段流程骨架（解析 → 校验 → 查索引 → 执行 → 写审计 → 回滚）第二次出现就必须抽公共函数，第三次出现时禁止再复制。新增加撤销/清理/移动/改名类操作时，先看既有入口有没有「操作表」，能加一行就不新增 handler。成因与判据见 `docs/2026-12-11_代码精简与可维护性评估.md`
- **体量红线（G63）**：单文件 >2000 行、单函数 >300 行必须登记在 `scripts/size-baseline.txt` 里，且只允许变小；新文件/新函数不得越过阈值。拆小后跑 `python3 scripts/check-size.py --update-baseline` 下压基线
- **重复实现指标**：`python3 scripts/check-duplication.py` 统计包内相似函数组数（≥18 行、相似度 ≥75%），基线在 `scripts/dup-baseline.txt`，只降不升；因耗时 1–2 分钟，不进 `quick-check`，列入发版前必跑
- 前端：原生 JS + 原生 CSS，禁止引入框架；交互改动需覆盖空结果、超大结果集、扫描中三种状态
- 设计流程：新建 UI 或整页重设计走 `hallmark` 技能（全局技能目录 `~/.trae-cn/skills/hallmark`）；既有界面的局部改动沿用 `styles.css` 的 `:root` 变量，不套完整流程（技能自身限定不用于既有设计）。Hallmark 的 `tokens.css`、`design.md`、`.hallmark/` 目录、外部字体与 Node 检查脚本都不进本仓库，落地必须服从上面的零构建与无 CDN 约束；`sloplint` 只作本地自检，不进 CI

### 接口契约（v3.9.8 新增）

前端/外部调用方必须按以下契约构造请求。后端对类型/参数缺失做严格校验，错误文案已改成「字段 `xxx` 类型不对，期望 `bool`」风格（见 `internal/web/folder_rename.go` 的 `friendlyDecodeError`）。

| 接口 | 字段 / 参数 | 实际要求 | 错误传参的响应 | 代码位置 |
|---|---|---|---|---|
| `POST /api/folder_rename` | `prefix_a` | **bool** | 传 `""` → 400「字段 'prefix_a' 类型不对，期望 布尔值（true/false）」 | `internal/web/folder_rename.go:15` |
| `POST /api/transcode` | `max_res` | **string**（`""` 或 `"1080"`） | 传 `0` → 400「字段 'max_res' 类型不对，期望 字符串」 | `internal/web/transcode.go:26` |
| `GET /api/trash`、`GET /api/trash/list` | `limit` + `cursor`（均可选） | `limit` 取 1–500；**两个都不传 = 一次返回全部（老行为）**；两者均为纯读（v4.0.1 起 `/api/trash` 不再写库），响应 `items` 语义不变，只追加 `total`/`returned`/`has_more`/`next_cursor` | `limit=abc` → 400「分页参数 limit 必须是 1–500 的整数」；游标非法 → 400「分页游标无效，请刷新隔离区」 | `internal/web/server.go` handleTrash / handleTrashList |
| `GET /api/groups`、`GET /api/groups/video` | `page_size` | 1–**1000**（v3.26.0 F2 从 200 放宽），默认 20；超上界自动钳到 1000 | 非法值按默认 20 处理 | `internal/web/common.go:125`（groupQuery）、`internal/web/server.go:164`（路由）/ `:1450`（handleGroups） |
| `GET /api/metrics` | 无参数 | 只读返回 `pid`/`uptime_seconds`/`cpu_seconds_total`/`rss_bytes`/`io_read_bytes`/`io_write_bytes`/`goroutines`/`version`；与 `POST /api/metric`（前端埋点）不是同一接口 | 非 GET → 405 | `internal/web/metrics.go` handleMetrics |
| `GET /api/events` | `?token=` | **仅该路由接受查询参数令牌**（SEC-6 有意收紧）；`/api/raw`、`/api/thumb` 带 `?token=` → 401，需 Cookie 或 Bearer | — | `internal/web/server.go:581` |
| `GET /api/trash/export` | `ids` 或 `all=true` | 必须显式指定 | 不传 → 400「未指定导出条目」 | `internal/web/trash_export.go:38` |
| `GET /api/import/groups` | `session_id`（不是 `session`） | 正整数 | 传 `session=2` → 400「无效的会话 ID」 | `internal/web/import.go:132` |
| `GET /api/groups` | 同名分组是 `?mode=name` | 无 `/api/groups/name` 路由 | 调 `/api/groups/name` → 404 | `internal/web/server.go:1450`（handleGroups）、`:164`（路由） |
| `POST /api/cleanup/plans` | `schedule` | `daily HH:MM` / `weekly fri HH:MM` / `interval 秒数` | 缺格式 → 「时间格式应为…」 | `internal/engine/cleanup.go:45` |
| 同上 | `retain_strategy` | 仅 `modify_newest` / `largest_size` / `best_codec` | 传 `newest` → 「保留策略只能是…」 | `internal/web/cleanup.go:169` |
| `POST /api/trim` | `jobs[].offset` + `jobs[].group_key` + `jobs[].replace` | offset 是裁剪点秒数（**不是** intro_seconds），group_key 从分组接口取，replace 布尔（true=隔离原文件） | 传 `intro_seconds` 字段 → 后端读不到 offset → 「裁剪点必须大于 0」 | `internal/engine/trim.go:30` |
| `POST /api/trim/probe` | `group_key` + `paths`（不是 jobs） | 边界探测入参与 trim 不同，传 jobs 结构 → 「缺少分组或成员不足」 | - | `internal/web/trim.go:54` |
| `POST /api/cleanup/plans` | `match_mode` 枚举 `all/exact/name/video/audio` | **不是** `same_hash`；same_hash 概念对应 `exact` | 传 `same_hash` → 400「匹配模式只能是 all / exact / name / video / audio」 | `internal/web/cleanup.go:150` |
| `POST /api/retain/score` | `groups` | 非空分组数组 | 传 `[]` → 400「未选择分组」；超限 → 400「分组数量超限（最多 200 组）」 | `internal/web/retain.go:36` |
| `POST /api/trash`、`POST /api/trash/delete` | `allow_hardlink` | **bool**，默认 false，为 true 时允许对硬链接执行本操作（v4.6.0），未放行的硬链接进响应 `skipped` | 传 `"yes"` → 400「字段 'allow_hardlink' 类型不对，期望 布尔值（true/false）」 | `internal/web/server.go` handleTrash / handleDelete |
| `POST /api/move`、`POST /api/move/dir` | `allow_hardlink` | **bool**，默认 false，为 true 时允许对硬链接执行本操作，未放行的硬链接进响应 `skipped` | 同上 | `internal/web/move.go` |
| `POST /api/groups/rename`、`POST /api/file/rename` | `allow_hardlink` | **bool**，默认 false，为 true 时允许对硬链接执行本操作，未放行的硬链接进响应 `skipped`；单文件改名未放行时以逐条错误呈现 | 同上 | `internal/web/group_rename.go` |
| `POST /api/health/rename`、`POST /api/health/trash` | `allow_hardlink` | **bool**，默认 false，为 true 时允许对硬链接执行本操作，未放行的硬链接进响应 `skipped` | 同上 | `internal/web/health.go` |
| `POST /api/transcode`、`POST /api/trim` | `allow_hardlink` | **bool**，默认 false，为 true 时允许对硬链接执行本操作，未放行的硬链接进响应 `skipped` | 同上 | `internal/web/transcode.go`、`internal/web/trim.go` |

**撤销能力说明**（v3.9.8 F-02 修正）：`/api/health/undo` 只回放改名类任务（修正扩展名、繁简改名）；移入隔离区的清理（`/api/health/trash`、`/api/emptydir/clean`）请到隔离区页恢复——恢复入口 `POST /api/trash/restore` 由 `checkTrashRowPath` 做路径复核，不得绕过。

### 安全与权限

本节混着两类条目，必须区分：`[现状]` 描述代码当前行为，可被 `scripts/check-agents-md.sh` 核验；`[要求]` 是对后续改动的约束，没有对应实现，不要当成已做到。

**上架依据**：飞牛应用开放平台《应用入口 › 鉴权和安全》（developer.fnnas.com/docs/core-concepts/app-entry/）要求「网关校验登录态、应用执行业务权限」：用户只能访问自己的数据、管理接口需管理员身份、高风险操作需明确权限检查、文件路径与记录 ID 结合当前用户校验，且文件访问要标准化路径、拒绝 `..`、只从预期目录提供、不暴露密钥/数据库/配置/私有日志。本项目是单用户 NAS 工具（无多用户数据模型），令牌即管理凭据；2026-11-26 上架前逐条核对，下方 `[现状]` 条目即对应这些要求的实现，改动时不得放宽。

- [现状] 应用可能无鉴权运行在局域网内；`AccessToken` 为空表示不登录
- [现状] 令牌比较统一走 `internal/webauth.TokenEqual`：两侧先 SHA-256 再 `subtle.ConstantTimeCompare`，同时避免时序旁路和长度泄露
- [现状] 登录 Cookie 保存的是 `internal/webauth.CookieValue(token)` 派生值，不含明文令牌；令牌变更后旧 Cookie 自动失效
- [现状] `?token=` 查询参数**仅** `/api/events`（SSE）接受（SEC-6 有意收紧）；`/api/raw`、`/api/thumb` 需 Cookie 或 `Authorization: Bearer`，带 `?token=` 一律 401
- [要求] 新增任何令牌校验入口都必须用 `webauth.TokenEqual`，不要写 `==`
- [现状] 所有面向请求的文件路径入口（含 `/api/raw`、`/api/thumb` 与 `internal/fsbrowse` 目录浏览）均做「Clean + 软链接解析 + 卷前缀重判」三步防线校验（v1.13.1 起，`ValidPath`/`ValidDirPath` → `resolveManagedPath`；CI 断言第 18 项防回潮）
- [要求] 任何放宽上述校验的改动都必须补测试
- [现状] `GET /api/trash` 与 `GET /api/trash/list` 均为**纯读**（v4.0.1 起 `/api/trash` 不再调用 `HealTrashRows`、不写库；幽灵隔离行由引擎启动时 `HealTrashMaintenance` 清理）。兼容性验证与生产探测可直接发 GET，但结果仅代表当前时刻
- [现状] 操作审计记录存 `op_log` 表（`internal/oplog` 纯逻辑 + `internal/store/oplog.go` SQL），权威记录不依赖 `verify.log` 轮转；界面「操作记录」页可查、可导出 CSV
- [现状] 永久删除 / 清空隔离区在动文件前独立提交审计行，写入失败即拒绝操作（fail-closed）；其它操作审计失败只告警
- [要求] 新增不可逆操作必须沿用「先记账、再动手」的顺序，且不得把审计行放进业务事务（业务回滚不能带走审计）
- [要求] 任何操作记录都不得写入访问令牌、Cookie、Authorization 头或完整请求体；URL 只记 path 不记 query
- [要求] 发布动作按「提交 → tag → push → Release」一次打包执行（**执行前须按「版本与发布」取得用户明确授权**）；任何版本都不要删除用户数据，也不要改动仓库外的历史归档

### 完成前自检

1. `bash scripts/quick-check.sh` 全绿：gofmt、`GOOS=linux go vet ./...`、`internal/web/ui/*.js` 的 `node --check`、改动包测试、文档断言一次跑完；标 `SKIP` 的 Linux-only 包以 CI 为准。本机 bash 起不来时，按验证单「等价替换」栏逐条顶替并记结果
2. 版本号五处一致（如本次涉及发版）
3. 新增/修改的路径有对应测试；UI 改动附截图或明确说明验证方式
4. 真机相关改动在 NAS 上做过只读探测 + 写后回归
5. 不把构建产物、数据库、日志、缓存提交进仓库
6. 涉及发版：`cache/验证单/v<版本>.md` 存在，且过了关门三问（见「版本与发布」）

### 技能文件（由本项目维护）

- `skills/verifyctl/SKILL.md` 是本项目维护的 DSH 技能（`verifyctl`），随版本更新。
- 改完跑 `bash scripts/install-skill.sh` 同步到 `$DSH_HOME/skills/verifyctl/`；脚本会先备份旧版再覆盖。
- 技能里的「路径 / 版本号 / 退出码 / 参数」以实测为准，升级时一并更新。
