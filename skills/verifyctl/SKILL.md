---
name: verifyctl
description: 用 verifyctl 命令行操作飞牛 NAS 上的「查重助手（Verify）」重复文件清理服务时使用。覆盖扫描、分组、搜索、移动/重命名/转码/清理、回收站、清理计划、导入导出与全部只读查询；当用户提到 verify、查重、重复文件、清理大文件、groups/search/move/rename/transcode/trash/cleanup 等操作时使用。本机默认地址 http://127.0.0.1:18898，CLI 不在 PATH，必须用全路径或加 PATH。
---

# verifyctl —— 查重助手（Verify）CLI 操作

飞牛 NAS 上的重复文件清理服务的命令行客户端。134 个子命令，全部经过 `--help-json` 自描述。

## 当前版本行为（v4.9.12 起，踩过就知道）

- **没配扫描目录时，扫描/健康会直接被拒**：`verifyctl scan` 返回「还没有扫描目录：请先到「设置 → 路径与安全」添加要扫描的文件夹」，退出码非 0。这是 4.9.8 起的有意行为（旧版会静默回退成扫整个 `/vol*`，把 `/vol02` 这类系统盘普通目录也算进去）。
- **扫描根只等于配置里列出的目录**：不再有「空 = 自动发现全部卷」的语义，`verifyctl status` 里的 `config.volumes` 为空就是真的没范围。
- **索引体检在没扫描目录时只统计不删除**：每行都落在「不在受管卷内 → 跳过」，`Removed=0` 属预期。
- 服务进程参数（4.9.x）：`/vol1/@appcenter/verify/bin/verify --data /vol1/@appdata/verify/data --app-dest /vol1/@appcenter/verify --addr 127.0.0.1:18898 --unix /vol1/@appcenter/verify/app.sock`。

## 本机约定（优先于下文示例）

- **CLI 不在 PATH**，调用一律写全路径或先加 PATH：
  ```bash
  export PATH=/vol1/@appcenter/verify/bin:$PATH
  verifyctl status
  # 或直接
  /vol1/@appcenter/verify/bin/verifyctl status
  ```
- 服务本体：`/vol1/@appcenter/verify/bin/verify --data /vol1/@appdata/verify/data --addr :18898`
- 默认地址 `http://127.0.0.1:18898`；`--url` 可覆盖（调试实例在 `:18899`）。
- **全局参数必须放在子命令之前**（`verifyctl --format table groups`，不是 `verifyctl groups --format table`），放后面会解析失败。
- 认证模式以服务端当前配置为准。**本机实测（v4.8.5 起分层鉴权）**：经飞牛统一网关（/app/verify）打开时，NAS 管理员免应用密码；本机直连（CLI/脚本）仍需应用密码，此时 `--token`（含 `access-token.txt` 里的旧令牌）**不通过**，必须用 `--password` 或环境变量 `VERIFY_PASSWORD`。
  ```bash
  export VERIFY_PASSWORD='...'
  verifyctl status
  ```
  令牌模式仍可用（`--token` / `VERIFY_TOKEN`），但只在服务端还没设密码时用。
- 密码只进请求头，不落日志、不进 URL；**不要**把密码写进任何会被提交或外发的文件。

## 首次设置访问密码（干净机必读）

全新安装（`/api/status` 返回 `auth.mode=setup`）时，**所有业务接口都拒绝**，必须先设密码：

```bash
# 1) 设置密码（干净机流程；--yes 跳过 dry-run 确认）
verifyctl --url http://127.0.0.1:18898 password setup \
  --password '至少8位' --confirm '再输一遍' --yes
# → {"ok":true,...}；重复设置会回 409「访问密码已设置，请直接登录」（幂等保护）

# 2) 之后每次调用带凭据（全局参数放子命令前！）：
verifyctl --password '密码' groups --mode exact --page_size 5
# 或环境变量（脚本/CI 友好）：
VERIFY_PASSWORD='密码' verifyctl groups --mode exact
```

- `login` 命令只验证密码对不对，**不持久化**凭据——verifyctl 无状态，每次都从 `--password` / `VERIFY_PASSWORD` 取。
- `password setup` 默认 dry-run（只回 would_do），必须 `--yes` 才真写；`--help-json` 不提这个全局参数，靠实测才知道。
- v4.8.5 分层鉴权后：浏览器经网关免密码；**CLI/本机脚本必须设密码并每次带凭据**（干净机首次走上面流程）。
- 改密码（已设过之后）：`verifyctl --password '旧密码' password change --password '新密码' --confirm '新密码' --yes`（不带 current 时服务端按 Basic 凭据校验旧密码）。
- 鉴权诊断（分层鉴权排查利器）：`verifyctl diag authz`（当前 auth 模式、是否 required）；`verifyctl auth token`（令牌状态）。服务端 401/403 排查先跑这两个。

## 输出与退出码

- 成功输出统一信封：`{"ok":true,"command":"...","data":{...}}`；错误为 `{"ok":false,"command":"...","error":{"message":"..."}}`（message 是服务端中文原文，原样保留）。
- 退出码：**0** 成功；**2** 本地用法错误（未知命令、缺必填参数、危险操作没走完确认流程，全程没发请求）；**3** 认证失败（401/403）；**4** 连不上；**5** 4xx；**6** 5xx。
- `--pretty` 缩进 JSON；`--format table` 渲染人类可读表格；`--raw` 原样输出（导出类命令固定走原始输出）。

## 命令分四类（决定要不要确认）

| SideEffect | 数量 | 行为 |
| --- | --- | --- |
| `none` | 61 | 直接执行（read/status/search/groups 等） |
| `trigger` | 17 | 触发后台任务（scan/scan stop/tasks pause/resume 等），**默认 dry-run**，加 `--yes` 才真发 |
| `write` | 41 | 改数据（move/rename/trim/settings/trash 等），**默认 dry-run**，加 `--yes` 才真发 |
| `destructive` | 15 | 删数据（trash delete/empty、rename execute、oplog clear 等），**双门槛** `--yes` + `--confirm-token` |

### 危险命令的标准流程（destructive 必须走）

```bash
# 1) 先 dry-run，拿到 confirm_token（只回 would_do，不发请求）
verifyctl trash empty --dry-run
# → {"ok":true,...,"data":{"dry_run":true,"would_do":{...},"confirm_token":"xxxxxxxxxxxxxxxx"}}

# 2) 原样回填执行（令牌 10–20 分钟有效，过期重跑第 1 步）
verifyctl trash empty --yes --confirm-token <上一步拿到的令牌>
```

- 只带 `--confirm-token` 不带 `--yes` → 退出码 2，不发请求。
- `--yes` 与 `--confirm-token` 缺一 → 退出码 2。
- 令牌与 dry-run 签发的不一致或过期 → 退出码 2。
- 服务端要求 body 里 `confirm=true` 的命令（如 trash delete/empty），CLI 自动注入，不用自己传。

`write`/`trigger` 类只加 `--yes` 即可（无 confirm_token），但**先看 dry-run 输出**再执行。

## 常用任务

| 任务 | 命令 |
| --- | --- |
| 服务状态/版本 | `verifyctl status` |
| 触发全量扫描 | `verifyctl scan --yes`（`--mode`、`--quick` 可选；**扫描根目录走配置的 volumes 全卷**，CLI 无 root 参数——想扫指定目录先改配置或用 watch） |
| 停止扫描/任务 | `verifyctl scan stop --yes`、`verifyctl tasks pause --yes` / `tasks resume --yes` |
| 重复分组列表 | `verifyctl groups`（`--mode` 过滤、`--page_size`/`--page` 分页——参数名以下划线为准） |
| 搜文件 | `verifyctl search --q <关键字>`（`--ext`、`--min_size`、`--max_size`、`--sort`/`--order`） |
| 单个分组详情 | `verifyctl groups video --q ...` / `groups photo --threshold ...` / `groups audio` / `groups folder` / `groups semantic` |
| 大文件榜 | `verifyctl big --limit 20` |
| 移动文件 | `verifyctl move --target <目录> --paths '["路径1","路径2"]'`（先 `move preview` 预览） |
| 重命名 | `verifyctl rename preview --files '["..."]' --rules '["..."]' --methods '["..."]'`（none）；`rename plan`（write，只收 `files`/`methods`/`selection_token`/`excludes`，**无 rules**）；执行用 `verifyctl rename execute`（destructive，先 preview/plan） |
| 转码 | `verifyctl transcode --paths '["..."]' --quality balanced` |
| 回收站 | `verifyctl trash list` / `trash restore --ids '[...]'` / `trash delete --ids '[...]' --yes --confirm-token ...` |
| 清理计划 | `verifyctl cleanup plans --id 1 --name ... --schedule ...` / `cleanup run --id 1 --yes` |
| 导出/导入 | `verifyctl export --format json`（CSV/HTML 原样输出）、`verifyctl import --file <路径>`（multipart） |
| 操作日志 | `verifyctl oplog`（只读）、`oplog clear`（destructive） |
| 事件流 | `verifyctl events`（SSE，Ctrl+C 退出 0）；**仅此命令接受 `?token=` 查询参数**（EventSource 无法设请求头），其它接口带 token 一律 401 |
| 文件浏览 | `verifyctl fs list --path <目录>`、`fs roots`（授权根）、`fs mkdir --path <目录>`（write） |
| 缓存 | `verifyctl cache stats`（只读）、`cache clear --yes`（trigger） |
| 配置 | `verifyctl settings`（write，改配置先看 dry-run） |
| 健康检测 | `verifyctl health status` / `health scan --yes` / `health results` / `health trash`（destructive） |
| 保留偏好 | `verifyctl retain pref stats` / `retain pref apply --yes`（偏好反哺权重） |
| 多机同步 | `verifyctl sync export` / `sync import --file <路径>` / `sync peers` |
| 报告 | `verifyctl report`（HTML 报告，write） |
| 全部命令清单 | `verifyctl --help-json`（134 条，含每个命令的 params/side_effect/confirm_required） |
| 单命令详情 | `verifyctl <命令> --help-json` |

## 进阶命令（不常用，按需查 `--help-json`）

| 类别 | 命令 | 用途 |
| --- | --- | --- |
| 重链接 | `relink preview` / `relink` | 修复断链/重链接文件（write，先 preview） |
| 空目录 | `emptydir clean`（destructive） | 清理空目录（双门槛） |
| 文件夹重命名 | `folder_rename preview` / `folder_rename` / `folder_rename undo` | 批量文件夹重命名 |
| 繁简转换 | `fanjian` / `fanjian undo` | 文件名繁简转换（write） |
| 视频标签 | `video_tags` / `video_tags add` / `video_tags delete` | 视频标签管理 |
| 相同片头再分析 | `intro reanalyze`（trigger） | 重新分析片头指纹 |
| 规则搜索 | `rule-search run/status/cancel/results/facets/export` | 规则搜索（trigger + none） |
| 健康/索引 | `index repair`（trigger）、`health fix-encoding`（write）、`health prune`（destructive） | 索引修复与健康维护 |
| 操作快照 | `op-snapshots` / `op-snapshots unfinished` | 查看未完成操作快照（断点续跑） |
| 导入会话 | `import_session delete`（destructive） | 删除导入会话 |
| 同步节点 | `sync_peer delete`（destructive） | 删除同步节点 |
| 监控 | `metrics` / `metric` | 进程指标与前端埋点 |
| 鉴权诊断 | `diag authz` / `auth token` | 当前 auth 模式、令牌状态 |

## 拿不准就问 `--help-json`

- **v4.8.7 起每条命令带 `confirm_hint` 字段**（机器可读）：write/trigger 类为「默认 dry-run，加全局参数 --yes 才真发请求」；destructive 类为「双门槛：先 dry-run 拿 confirm_token，再 --yes --confirm-token 回填」。脚本/AI 消费 help-json 时可直接读这个字段决定要不要确认，不用翻文档。

```bash
verifyctl --help-json | jq -r '.[] | "\(.side_effect)\t\(.name)\t\(.method) \(.path)"'
verifyctl trash delete --help-json   # 单命令的参数表
```

## 坑

- 全局参数放子命令后面会被当命令参数解析失败（报错不显眼，先检查参数顺序）。
- `--timeout 0` 表示不限超时；导出/raw/thumb 类命令默认不限，显式给 `--timeout` 反而会腰斩大文件传输。
- 服务端 409 的中文文案（扫描进行中/搜索未就绪/全选冲突等）原样保留，**不要**靠匹配中文猜冲突类型。
- 服务没起时 `--url` 指向的地址连不上 → 退出码 4；先确认 `verifyctl status` 能通。
- 本机还有一个调试实例跑在 `:18899`（数据目录 `AI/Verify/cache/_dc5bench/verify-data`），测试时注意别打到生产。
