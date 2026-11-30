# 去重时排除硬链接（Hardlink Skip）Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 默认跳过 `nlink>1` 的硬链接文件（隔离/删除/移动/改名/转码/剪除），在结果里单列「跳过的硬链接」，并允许配置或单次请求显式放开。

**Architecture:** 判定下沉到 engine 一层（所有写操作共享一个 `hardlinkBlocked`），用实时 `os.Lstat` 而不是索引里的陈旧 `nlink`；各写操作入口加 variadic `opts ...OpOption`，不破坏既有调用与测试。结果结构统一加 `skipped []string`，前端据此展示。

**Tech Stack:** Go 1.26（`syscall.Stat_t` 取 `Nlink`）、原生 JS/CSS（零构建）、`go test`（用 `os.Link` 造硬链接）。

**Spec:** `docs/superpowers/specs/2026-11-30-hardlink-skip-design.md`

## 排期（目标版本 v4.6.0，2026-12 首个功能版）

| 批次 | 任务 | 内容 | 预估 |
|---|---|---|---|
| A 后端 | T1 | 配置项 `hardlink_policy`（默认 skip）+ 校验 + 单测 | 0.5 人日 |
| A | T2 | `OpOptions`/`OpOption` + `hardlinkBlocked` 判定 + 单测 | 0.5 |
| A | T3 | 隔离 / 永久删除 接入 | 0.5 |
| A | T4 | 移动（含目录移动）接入 | 0.5 |
| A | T5 | 组内改名 / 单文件改名 / 转码 / 片头剪除 / 健康项隔离改名 接入 | 1.0 |
| B 契约与前端 | T6 | web 请求体 `allow_hardlink` + 响应契约 `skipped` + 处理器 + AGENTS 接口表 + 单测 | 0.5 |
| B | T7 | 前端：结果行硬链接徽标、默认不勾选、结果弹窗「跳过的硬链接」、设置页下拉 | 1.0 |
| B | T8 | 版本 4.6.0 五处 + CHANGELOG + 验证单 + 打包 + 真机冒烟 + Release（发布需用户授权） | 0.5 |
|  |  | **合计** | **约 5 人日** |

依赖顺序：T1 → T2 → {T3,T4,T5} 可并行 → T6 → T7 → T8。T8 之前必须有 `cache/验证单/v4.6.0.md`。

## Global Constraints

- 判定必须用实时 `os.Lstat`，不得用索引里的 `nlink`；只处理「普通文件」。
- 请求显式 `allow_hardlink=true` > 配置 `hardlink_policy=allow` > 默认 `skip`。
- 「跳过」不是失败：进 `skipped`，不进 `failed`/`errors`；文案「硬链接文件（链接数 N），已跳过」。
- 既有函数签名保持兼容（加 variadic 参数，不改原参数）；既有测试必须原样通过。
- 不碰 relink（硬链接合并）逻辑；不改数据库 schema。
- 注释/日志/错误文案一律中文；响应体走 `internal/web/contracts*.go` 具名 struct；改 json tag 后跑 `python3 tools/gen_types.py`。
- 版本号五处同步（server.go / manifest / index.html / README / CHANGELOG）。
- 发布动作（push / tag / Release）需用户明确授权。

## Review Focus

- **硬链接被误判成普通文件删掉**（最坏：用户以为腾了空间）：T2 单测断言 `nlink>1` 返回非空原因、`nlink==1` 返回空。
- **索引 nlink 过期导致误跳过**：T2 断言用实时 `Lstat`（测试里 link 成功后不重扫索引也必须判对）。
- **普通文件行为回归**：T3/T4/T5 各自保留一条「nlink==1 正常执行」用例。
- **跨卷移动与硬链接叠加**：T4 断言跨卷复制路径同样先被硬链接判定拦下（不会先复制再删源）。
- **前端把 skipped 当失败渲染**：T7 断言弹窗分「跳过」「失败」两栏，且 `skipped` 缺失时不报错。

---

### Task 1: 配置项 `hardlink_policy`

**Files:**
- Modify: `internal/config/config.go`（结构体加字段、`Default` 设默认、校验函数）
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces: `Config.HardlinkPolicy string`（json `hardlink_policy`），取值 `skip`/`allow`，默认 `skip`。

- [ ] **Step 1: 写失败测试** — `TestDefaultHardlinkPolicyIsSkip`（`Default(dir)` 的 `HardlinkPolicy == "skip"`）；`TestValidateHardlinkPolicy`（`"allow"`/`"skip"` 通过；`"nope"` 返回含「hardlink_policy」的错误）。
- [ ] **Step 2: 跑测试确认失败** — `TMPDIR=/tmp go test ./internal/config -run 'Hardlink' -v`，期望 FAIL（字段不存在 / 校验缺失）。
- [ ] **Step 3: 实现** — 在 `Paths` 相关字段旁加 `HardlinkPolicy string \`json:"hardlink_policy"\``；`Default` 里设 `"skip"`；在校验函数里加：仅接受 `""`（按默认）、`skip`、`allow`，其它返回「hardlink_policy 只能是 skip 或 allow」。
- [ ] **Step 4: 跑测试确认通过** — 同上命令，期望 PASS。
- [ ] **Step 5: 提交** — `git commit -m "feat(config): 增加 hardlink_policy（默认 skip）"`。

### Task 2: `OpOptions` 与 `hardlinkBlocked`

**Files:**
- Create: `internal/engine/opts.go`
- Create: `internal/engine/hardlink.go`
- Test: `internal/engine/hardlink_test.go`

**Interfaces:**
- Produces:
  - `type OpOptions struct { AllowHardlink bool }`
  - `type OpOption func(*OpOptions)`；`func WithAllowHardlink() OpOption`
  - `func (e *Engine) opOptions(opts []OpOption) OpOptions`（请求 true > 配置 allow > 默认 false）
  - `func hardlinkBlocked(path string, allow bool) string`（allow=true 或非硬链接返回 `""`；否则「硬链接文件（链接数 N），已跳过」）

- [ ] **Step 1: 写失败测试** — `TestHardlinkBlocked`：临时目录写 `a`，`os.Link(a, b)`；`hardlinkBlocked(b,false)` 非空且含「硬链接」；`hardlinkBlocked(b,true)==""`；普通单链接文件 `==""`；不存在的路径 `==""`（交给后续校验）。
- [ ] **Step 2: 跑测试确认失败** — `go test ./internal/engine -run HardlinkBlocked -v` → FAIL（未定义）。
- [ ] **Step 3: 实现两个文件** — `hardlinkBlocked` 用 `os.Lstat` + `info.Sys().(*syscall.Stat_t)`，`Nlink>1 && Mode().IsRegular()`；`opOptions` 按优先级合并配置。
- [ ] **Step 4: 跑测试确认通过** → PASS。
- [ ] **Step 5: 提交** — `git commit -m "feat(engine): 硬链接判定与单次操作选项"`。

### Task 3: 隔离与永久删除接入

**Files:**
- Modify: `internal/engine/trash.go`（`TrashResult` 加 `Skipped []string`；`TrashFiles` 加 `opts ...OpOption`；`DeletePermanent` 同）
- Test: `internal/engine/hardlink_trash_test.go`

**Interfaces:**
- Consumes: `hardlinkBlocked`、`e.opOptions`
- Produces: `TrashFiles(ctx, paths []string, groups []TrashGroup, opts ...OpOption)`；`DeletePermanent(ctx, ids []int64, opts ...OpOption)`；结果带 `Skipped`。

- [ ] **Step 1: 写失败测试** — `TestTrashFilesSkipsHardlink`：建 `a`+`b`（os.Link），索引两行（复用现有测试辅助），`TrashFiles(ctx, []string{b}, nil)` → `Skipped==["b"]`、`b` 仍存在、`a` 可读；再 `TrashFiles(..., WithAllowHardlink())` → 成功移走、`Skipped` 空。`TestTrashFilesNormalFileUnaffected`（nlink==1 正常）。
- [ ] **Step 2: 跑测试确认失败** → 期望 FAIL。
- [ ] **Step 3: 实现** — 既有单项校验链最前面插入 `if r := hardlinkBlocked(p, opt.AllowHardlink); r != "" { res.Skipped = append(res.Skipped, p+"："+r); continue }`；`DeletePermanent` 对每个 id 先按路径判定，跳过者计入 `Skipped`。
- [ ] **Step 4: 跑测试确认通过** → PASS；再跑 `go test ./internal/engine -run 'Trash'` 确认无回归。
- [ ] **Step 5: 提交** — `git commit -m "feat(engine): 隔离/永久删除跳过硬链接"`。

### Task 4: 移动（含目录移动）接入

**Files:**
- Modify: `internal/engine/move.go`（`MoveResult` 加 `Skipped`；`MoveFiles` 加 opts）
- Modify: `internal/engine/dir_move.go`（`MoveDir` 加 opts，内部逐文件走同一判定）
- Test: `internal/engine/hardlink_move_test.go`

**Interfaces:**
- Produces: `MoveFiles(ctx, targetDir string, paths []string, opts ...OpOption)`；`MoveDir(ctx, srcDir, dstDir string, opts ...OpOption)`。

- [ ] **Step 1: 写失败测试** — `TestMoveFilesSkipsHardlink`（同 Task 3 造 link；跳过后目标目录无该文件）；`TestMoveDirSkipsHardlinkMember`（目录里含一个硬链接成员，移目录时只跳过该成员并记 `Skipped`，其它文件照移）。
- [ ] **Step 2: 跑测试确认失败** → FAIL。
- [ ] **Step 3: 实现** — `moveCheck` 之后/之前加判定；`MoveDir` 逐项复用。
- [ ] **Step 4: 跑测试确认通过** + `go test ./internal/engine -run 'Move'` 无回归。
- [ ] **Step 5: 提交** — `git commit -m "feat(engine): 移动跳过硬链接"`。

### Task 5: 改名 / 转码 / 剪除 / 健康项 接入

**Files:**
- Modify: `internal/engine/group_rename.go`（`RenameResult`+`Skipped`；`RenameGroupTo`、`RenameOne` 加 opts）
- Modify: `internal/engine/transcode.go`（新增 `TranscodeQueueResult{Queued int; Skipped []string}` 与 `TranscodeStartEx`，旧 `TranscodeStart` 调它）
- Modify: `internal/engine/trim.go`（`TrimResult`+`Skipped`；`TrimIntros` 加 opts）
- Modify: `internal/engine/health_ops.go`（`HealthOpResult`+`Skipped`；`TrashHealthFiles`、`RenameHealthFiles` 加 opts）
- Test: `internal/engine/hardlink_ops_test.go`

**Interfaces:**
- Produces: 上述签名（均 `opts ...OpOption`）；`TranscodeStartEx(paths []string, quality, maxRes string, opts ...OpOption) (TranscodeQueueResult, error)`。

- [ ] **Step 1: 写失败测试** — 各操作一条硬链接跳过用例 + 一条普通文件对照；`TranscodeStartEx` 断言 `Skipped` 含路径且 `Queued` 不增。
- [ ] **Step 2: 跑测试确认失败** → FAIL。
- [ ] **Step 3: 实现** — 每个入口在最前做判定；结果追加 `Skipped`；`TranscodeStart` 保留为薄包装。
- [ ] **Step 4: 跑测试确认通过** + `go test ./internal/engine -run 'Rename|Transcode|Trim|Health'` 无回归。
- [ ] **Step 5: 提交** — `git commit -m "feat(engine): 改名/转码/剪除/健康项跳过硬链接"`。

### Task 6: web 请求体、响应契约与处理器

**Files:**
- Modify: `internal/web/trash.go`(body)、`internal/web/move.go`(`moveReq`)、`internal/web/rename_*.go`、`internal/web/transcode.go`、`internal/web/trim.go`、`internal/web/health*.go`：body 加 `AllowHardlink bool \`json:"allow_hardlink"\``，为 true 时传 `engine.WithAllowHardlink()`。
- Modify: `internal/web/contracts_server.go`（`trashResultResp`）、`contracts_domain.go`（`moveResultResponse`）、`contracts_engine_ops.go`（`renameResultResp`、`trimResultResp`）、`contracts_engine_health.go`（`healthOpResultResp`）、transcode 响应：各加 `Skipped []string \`json:"skipped,omitempty"\``，转换函数补填。
- Modify: `AGENTS.md` 接口契约表：`POST /api/trash`、`/api/move`、`/api/transcode`、`/api/trim`、改名接口各加一行 `allow_hardlink`（bool，默认 false）。
- Regenerate: `python3 tools/gen_types.py`
- Test: `internal/web/hardlink_api_test.go`

**Interfaces:**
- Produces: `POST` 请求支持 `allow_hardlink`；响应含 `skipped`。

- [ ] **Step 1: 写失败测试** — handler 级：带 `allow_hardlink:true` 时硬链接被移走；不带时进 `skipped`；`allow_hardlink` 传字符串 `"yes"` → 400「字段 'allow_hardlink' 类型不对，期望 布尔值」。
- [ ] **Step 2: 跑测试确认失败** → FAIL。
- [ ] **Step 3: 实现** — body 字段、传参、契约字段、`gen_types.py`。
- [ ] **Step 4: 跑测试确认通过** + `bash scripts/quick-check.sh`（含类型契约同步）。
- [ ] **Step 5: 提交** — `git commit -m "feat(web): 写接口支持 allow_hardlink 并回传 skipped"`。

### Task 7: 前端徽标、默认不勾选、结果汇总、设置项

**Files:**
- Modify: `internal/web/ui/view.js`（结果行渲染加「硬链接 ×N」徽标，读 `f.nlink`）
- Modify: `internal/web/ui/api.js`（勾选逻辑：`nlink>1` 默认不选中；操作结果弹窗分「跳过/失败」两栏）
- Modify: `internal/web/ui/modal.js`（结果汇总文案）
- Modify: `internal/web/ui/settings.js`（「扫描与性能」组加 `hardlink_policy` 下拉：跳过/允许）
- Test: `node_modules/.bin/tsc --noEmit` + 手工页面检查

**Interfaces:**
- Consumes: 分组接口已有的 `nlink`；响应 `skipped`。

- [ ] **Step 1: 写失败检查** — 加断言/手工步骤：结果页含 `data-nlink="2"` 的行有徽标且 `input[type=checkbox]` 初始未勾选；弹窗含「跳过的硬链接」区块。
- [ ] **Step 2: 确认当前不满足**（无徽标、默认勾选）。
- [ ] **Step 3: 实现** — 见 Files；设置页读写 `hardlink_policy`。
- [ ] **Step 4: 验证** — `tsc --noEmit` 非噪音 0；真机/本地实例截图一张结果页 + 一张设置页。
- [ ] **Step 5: 提交** — `git commit -m "feat(ui): 硬链接徽标与跳过硬链接的批量操作反馈"`。

### Task 8: 发版 v4.6.0

**Files:** 五处版本号、`CHANGELOG.md`、`packaging/fpk/manifest` 的 `changelog=`、`cache/验证单/v4.6.0.md`、`dist/verify-4.6.0.fpk`

- [ ] **Step 1:** `scripts/release-sheet.ps1` 生成验证单，按关门三问填证据（含 Task 3/4/5/6/7 的测试输出、真机截图）。
- [ ] **Step 2:** 五处版本号 4.5.4 → 4.6.0；`CHANGELOG.md` 新增 v4.6.0 段；`manifest` 的 `changelog=` 同步。
- [ ] **Step 3:** `bash scripts/quick-check.sh` 全绿；`go test ./...` 全绿。
- [ ] **Step 4:** `bash scripts/build-fpk.sh` → `dist/verify-4.6.0.fpk` + `.sha256`，`sha256sum -c` 通过。
- [ ] **Step 5:** 真机「卸载 → 重装」冒烟（数据目录保留），验证：硬链接行有徽标、批量隔离后提示跳过。
- [ ] **Step 6:** 本地 commit + tag `v4.6.0`；**push / Release 需用户明确授权后**再执行。

## Self-Review

- Spec 覆盖：配置（T1）、判定（T2）、隔离/永久删除（T3）、移动（T4）、改名/转码/剪除/健康（T5）、接口契约（T6）、UI（T7）、发版（T8）——全覆盖。
- 类型一致：`Skipped []string` 统一命名；`OpOption`/`WithAllowHardlink`/`opOptions` 全篇一致；`TranscodeStartEx` 与旧包装关系已写明。
- Review Focus 五条均已挂到具体任务的测试（T2 两条、T3/T4 回归、T4 跨卷、T7 弹窗）。
