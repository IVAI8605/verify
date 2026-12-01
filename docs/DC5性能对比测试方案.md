# verify × Duplicate Cleaner 5 实际效率对比测试方案（v3）

> 版本：v3 · 2026-12-01 · 取代 v2（2026-11-11，副本在隔离区 `cache/上架前隔离-20261126/docs/`）
> 原则：**不追求实验室公平，只测两条真实用法各要多久拿到可用结果**。verify 在 NAS 本地直接读盘；DC5 在 Windows 上经 SMB 读同一批文件。两者各自的「实际用法」就是被测对象。
> 本文件入库，因此只写占位符（`<NAS>`、`<共享名>`、`/volN`）。机器相关的真实值全部在 `cache/_dc5bench/bench.config.ps1`（`/cache/` 已被 `.gitignore` 忽略），脚本启动时读取。

## 0. v3 相对 v2 改了什么

| # | v2 的说法 | 核实结果 | v3 的处理 |
|---|---|---|---|
| 1 | DC5 命令行 `/load /csv /scan /close /m /mv` | 官方手册只有 `/i /e /p /o /a /c`，另加 Pro 的 `/data`；v2 那组参数在官方文档中不存在 | 全部改为官方参数，档位靠「扫描配置档（profile .dc）」切换 |
| 2 | 「档 A 两边都不读内容」 | verify 的 quick 扫描必然读每个文件头尾各 4KB 做预哈希，预哈希重复项还要全量 BLAKE3 | 拆成 A（结果可用时间，主指标）与 A1（verify 枚举段，只做归因），并明确两侧工作量不完全对等 |
| 3 | 生产实例端口 8898 | 生产实例监听 18898（`--addr :18898`） | 全面改口径；8898 不复存在 |
| 4 | 扫描根是「三个共享」 | 三个根里有一个是子目录（`/volN/.../资源部分`），不是共享根 | DC5 的 `/i` 必须指到子目录，否则两边集合天然不等 |
| 5 | 导出 CSV 做全量比对 | `/api/export` 有 3000 组截断上限（`reportMaxGroups`） | 比对改读 verify 临时实例的 SQLite + DC5 CSV，不再依赖导出 |
| 6 | 子集只按字节数选 | 未处理 SMB 客户端缓存与磁盘缓存导致的「第 2、3 轮变快」 | 增加冷/温口径定义、缓存处置与 ABBA 轮次顺序 |
| 7 | 引用了三个脚本 | `cache/_dc5bench/` 下从未存在这些脚本 | 本次补齐 `run-verify.ps1` / `run-dc5.ps1` / `compare.py` |

## 1. 已核实的环境事实（2026-12-01 复核）

| 项 | 值 | 来源 |
|---|---|---|
| verify 生产版本 | 4.6.2，监听 `:18898`，进程由应用中心托管 | NAS 上 `ps` + `/api/status` |
| 生产库规模 | 187,008 个文件 / 逻辑 31.2 TB；`verify.db` 315 MB | 生产日志「文件枚举完成」+ `du` |
| 生产扫描根 | 三个：`/vol5/.../<共享A>`、`/vol6/.../<共享B>`、`/vol3/.../<共享C>/资源部分` | 生产 `config.json` |
| 生产枚举耗时 | 187,008 个文件 **11 s**（2026-11-28 21:41，元数据已热）；批量重扫同类库 10–30 s | 生产日志 |
| 盘位余量 | 三个数据卷 72% / 87% / 72%（余 2.9–3.2 TB）；SSD 系统卷 78%（余 98 GB） | `df -h` |
| DC5 | **5.23.0 便携版（Pro）**，主程序在便携目录的 `App\DuplicateCleaner\` 下，数据在 `Data\` | 本机探测 |
| DC5 命令行 | 官方只有 `/i` `/e` `/p` `/o` `/a` `/c`，Pro 另有 `/data`；本机实测 `/p` `/o` 无效、`/i` `/a` `/c` `/data` 可用 | 官方手册 §Command Line Parameters + 2026-12-01 实跑（§4.1） |
| 本机到 NAS 的 SMB 通道 | 三块盘符映射可用，TCP 445 走万兆网口出去 | `Get-SmbMapping`、`Get-NetTCPConnection` |
| 实测链路速率 | 2026-12-01 实测 **196 MB/s**（U: 顺序读 256 MB，1.31 s）；每轮开跑前用 `run-dc5.ps1 -LinkProbe` 复测并记入报告 | `out/link-probe.json` |

**规模裁决**：31 TB 全量读内容对两边都不现实（verify 本地放量读 ~10 h 量级，DC5 走 SMB 更久）。所以：**同名/元数据类任务全库跑；读内容的比对只在子集上做**。

## 2. 档位设计

| 档位 | 问题 | DC5 侧 | verify 侧 | 范围 | 读内容 |
|---|---|---|---|---|---|
| **A（主对比）** | 全库同名查重，多久能拿到结果 | `name-size` profile + `/i` 三个根，`/a /c` | 空库 quick 扫描 → `mode=name` 分组 | 全库 31 TB / 18.7 万文件 | DC5 否；verify 读头尾共 ~1.5 GB |
| **A1（归因）** | A 的时间差里多少来自 SMB 元数据往返 | 无法拆阶段（DC5 日志不记扫描耗时） | 取日志「文件枚举完成」那一行的用时 | 同 A | 否 |
| **B** | 子集精确查重（全文哈希） | 内容 profile + `/i <子集>` | 空库 full 扫描（`mode=exact`） | 300 GB–1 TB 子集 | 是 |
| **C（可选）** | 子集视频相似 | 视频 profile | `video_enabled=true` + full（含 video pass） | 同 B | 是（解码抽样） |
| **D（可选，建议做）** | 把「网络」与「实现效率」拆开 | 内容 profile 指向**本机磁盘**上的 20–50 GB 子集副本 | 不参与 | 本地副本 | 是 |

- **A 是核心**：它就是用户的真实工作负载（同名组万余个），且两边都不做全量内容哈希。
- **A1 只用来解释 A**：DC5 没有「只枚举不分组」的等价模式，严格同口径不可得；不据此下「算法谁快」的结论。
- **B** 反映读吞吐差异：SMB 网络读 vs 本地盘读 + BLAKE3-256。
- **C** 算法不同（视频帧/音频指纹 vs DC5 视频模式），只比量级与检出合理性。
- **D** 是为了避免把结论简化成「DC5 慢是因为它笨」——同一份数据放本地盘，差距才反映实现效率。

### 档 B/C/D 子集选定规则（跑前执行）

用一次临时实例调 `GET /api/folder/stats`（只读），从三个根里挑**总字节 300 GB–1 TB、以视频为主**的一个二级目录；选定后把路径与实测字节数写进报告，B/C 共用它；D 用的本地副本从同一目录抽 20–50 GB 拷到本机磁盘。

## 3. verify 侧执行方式

**不碰生产实例。** 起临时实例，二进制直接用生产装的那份（保证测的是用户手上的版本，不是 HEAD）：

```
进程：<应用安装目录>/bin/<二进制> --data <临时数据目录> --addr :18899 --app-dest <应用安装目录>
数据：<项目所在 SSD 卷>/cache/_dc5bench/verify-data/（SMB 可见，便于 Windows 侧直接取库比对）
配置：volumes=三个真实根；min_size=1024；watch=false；match_mode=all；视频开关按档位
```

- 端口 18899，令牌在临时 `config.json` 里自设，不写进报告。
- **每轮冷态 = 删掉整个临时数据目录重建**（含 `verify.db`、`cache/`）。这正是「第一次装完扫描」的真实处境。
- 流程：`POST /api/scan {"mode":"quick"}` → 轮询 `/api/status` 到 `running=false` → 记墙钟 → 抓日志三段（枚举 / 预哈希 / 全量校验）→ 停实例 → 取 `verify.db` 给比对脚本。
- 扫真实目录只读磁盘；不调用任何写接口；生产实例与生产库零接触。

## 4. DC5 侧执行方式（2026-12-01 实跑验证后修正）

**便携版隔离**：把整个便携版目录复制一份到本机工作区的 `dc5app/`（约 100 MB），只用副本。原目录里已有用户的扫描状态、日志和删除记录，不允许被测试污染。

### 4.1 官方参数在本版实测的行为（5.23.0 便携版 Pro）

| 参数 | 手册说法 | 本机实测 | 结论 |
|---|---|---|---|
| `/i <dir>` | 加入扫描目录，可多次 | 正常，SMB 盘符与中文子目录都可用 | 用 |
| `/a` | 自动开扫 | 正常 | 用 |
| `/c` | 扫完自动关 | 正常（退出码 0） | 用 |
| `/p <profile.dc>` | 启动时载入配置档 | **三种写法全部无效**（`name.dc`、绝对路径、`States\` 下），判据回落到 `Settings.data` 里的旧值 | **不用**，改为注入（见 4.2） |
| `/o <csv>` | 扫完导出 CSV | **不产文件**（进程 1.7 s 退出、目录里没有 CSV，多组结果场景同样没有） | **不用**，改读扫描记录库（见 4.3） |
| `/data <dir>` | 指定数据目录 | 正常隔离 `Settings.data`、`Scan\`、`Cache\`、`Virtual\`；**不接管 `States\`**（GUI「保存配置文件」仍写到 `%APPDATA%\DigitalVolcano\DuplicateCleaner\States\`） | 用，但配置档要自己搬 |

附带发现（都会影响无人值守跑分）：

- **自动更新提示会挡住命令行扫描**：首次启动弹「发现新版本 5.28.0 是否跳转」，此时 `/a /c` 会让进程 1.7 s 退出且不产出结果。必须在 GUI「选项 → 常规」里取消「自动检查更新」（写进配置档后即为 `UpdateCheck=False`）。
- **哈希缓存默认开启**会让第二轮明显变快：跑分前在「选项 → 常规」取消「使用文件哈希缓存」（配置档键 `UseHashCaching=False`），与 verify 空库冷跑对齐。
- **DC5 日志里的「总计耗时」** 只在扫描结束后写一行（首轮实测 `00:01:52`），可作为交叉校验，但**不记分段**，所以 A1 档在 DC5 侧仍不可拆。

### 4.2 配置档：怎么建、怎么生效

一次性准备（GUI，只做一次）：

1. 用副本启动：`"<dc5app>\App\DuplicateCleaner\Duplicate Cleaner 5.exe" /data "<dc5data>"`。
2. 「搜索规则」页设判据，然后「主页 → 保存配置文件…」命名保存。本机已建两份：

| 配置档 | 判据（GUI 勾选状态） | 关键键值 |
|---|---|---|
| `name-size.dc` | 忽略内容 + **相同文件名称** + **相同文件大小（容差 0 B）**；不勾「忽略带副本的文件名」、不勾「区分大小写」；筛选器：所有文件类型、最小 1 kB、最大 1024 TB | `Check_Ignore_content=True` `Check_Name=True` `Check_Size=True` `Check_Size_Tol=0` `FileSizeMin=1/Unit=kB` `FileSizeMax=1024/Unit=TB` `TextCaseSens=False` `IgnoreCopySuffix=False` |
| `content.dc` | 常规模式「相同内容」（不叠加名称条件），同一套大小筛选器 | `Check_Same_content=True` `Check_Name=False` `FileSizeAny=False` |

3. 保存出来的文件是 **SQLite 库**（`States\<名字>.data`，36 KB 起），不是文本；把它拷到工作区 `profiles\<名字>.dc` 作为母版。
4. **生效方式**：每轮开跑前把母版覆盖到 `$Dc5Data\DigitalVolcano\DuplicateCleaner\DuplicateCleaner5_Pro_Settings.data`，命令行**不带 `/p`**。这样判据、日志开关、缓存开关一次性到位，且完全可脚本化。

### 4.3 结果从哪来：扫描记录库，不是 CSV

DC5 把结果写进 `$Dc5Data\DigitalVolcano\DuplicateCleaner\Scan\DuplicateCleaner5_Pro_Scan_REG-<时间戳>.data`（SQLite）：

- `files(id, folder_id, filename, groupno, size, …)`；`folders(id, folder_name, …)`；全路径 = `folder_name + filename`。
- **`groupno=0` 表示「未成组」**（非重复项）。只取 `groupno>0` 才是重复分组；本次全量 181,753 行里 `groupno=0` 有 170,909 行，其余正好 5,047 组 / 10,844 个文件，与 DC5 事件日志自报数字一致。
- 库是 WAL 模式，**直接在 SMB 盘上打开会 `disk I/O error`**：必须先在本机磁盘 `wal_checkpoint(TRUNCATE)` + `journal_mode=DELETE`，再把单文件归档出去（脚本 `dc5_finalize.py` 做这件事）。

### 4.4 每轮命令

```powershell
# 冷态：清空 dc5data → 注入配置档 → /i 三个根 → /a /c
pwsh -File cache/_dc5bench/run-dc5.ps1 -Tier A -Profile name-size -Round 1
pwsh -File cache/_dc5bench/run-dc5.ps1 -Tier B -Profile content -Round 1 -Include 'U:\<子集>'
```

- 单实例限制：跑前确认没有残留进程，有就停下问人，不自动杀。
- 脚本收尾会：checkpoint 去 WAL → 归档 `scan.data` → 出 `stats.json`（组数/重复文件/浪费/最大组）与 `members.csv`（`group_id,size,path`），并从 DC5 事件日志抠出「共扫描 N 个文件」「N 组重复文件」交叉校验。
- 同名口径写进报告：DC5 是「同名 **且** 等大（0 B 容差）」；verify 的 `mode=name` 是 `lower(name)` 分组 + `size>=min_size`，**不要求等大**，所以比对时必须用「同名 ∩ 等大」的子集口径（见 §8）。

## 5. 计时口径

| 档 | DC5 | verify |
|---|---|---|
| A | 进程启动 → 进程退出（DC5 无可用 CSV 导出，收尾只 checkpoint 归档，<1 s） | `POST /api/scan` → `/api/status` 回到 `running=false` 的墙钟；单列导出/分组耗时 |
| A1 | —（不可拆） | 日志「文件枚举完成：N 个，…，用时 X」那一段 |
| B/C/D | 同上 | 同上 |

- verify 另记预哈希段、全量校验段耗时作辅助列，不参与主对比。
- 每档 3 轮，取**中位数并同时给出三轮全值与极差**，不隐藏离散度。
- 轮次顺序固定为 **verify → DC5 → DC5 → verify → verify → DC5**（ABBA 交错），避免某一侧独占「冷缓存」这一轮优势。
- **不对等即结论**：SMB 与本地盘的差距本身就是被测对象，不做「扣除启动开销」这类修正。

## 6. 冷/温口径与缓存控制

这类测试最大的自欺是拿「第二轮」跟「第一轮」比。定义：

| 侧 | 冷 | 温 | 处置 |
|---|---|---|---|
| verify | 空临时库，进程新起 | 同库重扫（size+mtime 未变 → 跳过哈希） | A/B 主指标用**冷**；温作为参考列 |
| DC5 | 新 `/data` 副本 / 清空 cache | 同 `/data` 再扫 | 同上 |
| 链路 | Windows SMB 客户端缓存 | — | 每轮开始前 `net use <盘符> /delete /y` 再重挂，或跑前重启一次 `LanmanWorkstation`（会短暂影响所有 SMB 会话，选低峰） |

- NAS 侧内核 page cache 需要 root 才能 drop；有权限时每轮前 `sync; echo 3 > /proc/sys/vm/drop_caches`，没有就在报告里注明「元数据热」。
- 三轮顺序交错（见 §5）本身就是对缓存效应的兜底。

## 7. 资源采样

| 侧 | 方法 | 指标 |
|---|---|---|
| DC5 | 脚本每 1 s `Get-Process`；前后取 `Get-NetAdapterStatistics` 差值 | 峰值 RSS、累计 CPU 秒、墙钟、网卡收包字节（→ 平均 MB/s） |
| verify | 扫描结束、进程退出前读一次 `/proc/<pid>/status` 的 `VmHWM`、`/proc/<pid>/stat` 的 utime+stime、`/proc/<pid>/io` 的 `read_bytes` | 峰值 RSS、CPU 秒、实际读盘字节 |

跑前测一次链路速率（512 MB 顺序读，`run-dc5.ps1 -LinkProbe`），记入报告——它是 B 档 DC5 耗时的解释变量。

## 8. 结果比对

**数据源**：verify 临时实例的 `verify.db`（拷到本机后只读打开）+ DC5 扫描记录库归档（`dc5_finalize.py` 产出的 `dc5-*.scan.data` 与 `dc5-*.members.csv`，列为 `group_id,size,path`）。**不再依赖 DC5 的 CSV 导出**（本版无效，见 §4.1）。

**路径归一**：两边都换算成「扫描根下的相对路径 + 大小」，再用 `(相对路径, size)` 做集合运算，这样盘符映射、分隔符、根目录写法都不影响结果。

**指标**（`compare.py` 输出 markdown 表 + JSON）：

- 组数、重复文件数、同名组内大小不一致的组数（这类组的「浪费空间」不可直接相加，单列）
- 浪费字节（只统计组内等大的组）
- 文件集合差：verify 有 / DC5 有 / 两边都有，各计数并抽 20 条人工仲裁
- 耗时、吞吐、峰值 RSS、CPU 秒

**判定**：

- A 档：预期 verify 枚举在秒级（生产实测 11 s / 18.7 万文件，冷缓存放宽 3 倍）。若 DC5 的同名扫描在 10 倍以内，说明 SMB 元数据通道比预想的好，结论要按实测写，不许沿用 v2 的「10–60 分钟」。
- B 档：耗时比 ≈ (链路速率⁻¹) vs (本地读 + BLAKE3)；千兆/2.5G 链路下 DC5 受网络支配。若 D 档显示本地盘上 DC5 与 verify 差距明显缩小，则 B 档的差距要归因到链路而非实现。
- C 档：只比量级与抽样合理性，不做组级等价断言。

## 9. 跑前检查单

- [ ] 链路速率实测并记录（MB/s）
- [ ] DC5 便携版副本就位，`name-size.dc` / `content.dc` 已存母版、「自动检查更新」与「使用文件哈希缓存」已关、`/data` 指向本机磁盘
- [ ] 跑前确认 DC5 事件日志目录存在（配置档里 `LogFileName` 指向的本机路径），否则 DC5 静默不记日志
- [ ] verify 临时实例数据目录在 SSD 卷、余量 ≥ 2 GB，端口 18899 未被占用
- [ ] B/C 子集选定（`/api/folder/stats`）并双侧核对字节数；D 样本已拷到本机
- [ ] 生产实例处于空闲（`state.running=false`），本轮不需要访问它
- [ ] 低峰时段；预计总时长（A 各 3 轮 + B 各 3 轮）写在验证单里
- [ ] 磁盘余量确认：临时库约 300–400 MB/轮，DC5 扫描库可能到 GB 级

## 10. 安全红线

1. **不删除任何文件**：DC5 只扫描 + 导出，绝不进入 File Removal 界面；verify 临时实例不调用任何写接口。
2. verify 临时实例扫真实目录 = 只读磁盘；生产实例与其 `verify.db` 零接触。
3. DC5 一律用副本 + 独立 `/data`，不动用户原有的扫描状态与日志。
4. 临时令牌、真实路径、内网地址不进报告；报告只写占位符与相对路径。
5. 跑完清理：临时库、DC5 副本数据、本机 D 档副本，列清单交用户决定，不自行删。

## 11. 产物与脚本

| 产物 | 位置 |
|---|---|
| 本方案 | `docs/DC5性能对比测试方案.md` |
| 本机真实值配置 | `cache/_dc5bench/bench.config.ps1`（不入库） |
| verify 侧跑分 | `cache/_dc5bench/run-verify.ps1` |
| DC5 侧跑分 | `cache/_dc5bench/run-dc5.ps1`（内部注入配置档，不走 `/p`） |
| DC5 结果收官 | `cache/_dc5bench/dc5_finalize.py`（去 WAL + 归档库 + 统计 + 成员表） |
| 结果比对 | `cache/_dc5bench/compare.py` |
| 原始产物 | `cache/_dc5bench/out/dc5-<档位>-<profile>-r<N>.{json,stats.json,members.csv,scan.data}`，`out/verify-<档位>-r<N>/verify.db` |
| 最终报告 | `cache/_dc5bench/报告-<日期>.md` |

## 12. 已知局限

- DC5 不记扫描分阶段耗时，A1 只能单向归因（verify 侧可拆，DC5 不可拆）。
- DC5 的 `/p` 与 `/o` 在本版实测无效（§4.1），所以「换配置档」靠文件覆盖、取结果靠读扫描记录库；这两条是对该版本实现的绕行，不是官方推荐用法，升级 DC5 后必须重新验一遍。
- 两侧「同名」判定细节不完全等价（大小写、大小条件、是否含隐藏文件/重解析点），只能靠集合差 + 人工仲裁兜。首轮全量已见 181,753 与 187,008 的文件数差，须在报告里拆开：一部分来自 verify 的两条 `exclude_paths`、一部分来自 DC5 的 `IgnoreReparse=True` 与 1 kB 下限。
- 31 TB 全量内容哈希不在测试范围，B/D 都用子集，绝对值不可外推到全库。

## 13. verify → DC5 导出兼容性（2026-12-01 实测）

跑分之外还有一条真实用法：把 verify 的结果导出成 DC5 格式，在 Windows 上接着处理。本节记录这条链路的实测结论。

### 13.1 已修缺陷：device_id 没有跟随路径映射

| 项 | 内容 |
|---|---|
| 症状 | 导入 DC5 后列表仍显示 NAS 路径；进入「文件删除」报找不到文件 |
| 根因 | `WriteDC5CSV` 只把 `folder_name` 映射成盘符路径，`device_id` 仍写 NAS 卷（`/volN/...`）。DC5 原生语义是 `device_id` = 设备根（`U:\` 或 `\\host\share\`），`folder_name` = 设备内完整路径。两者不同源时 DC5 拼出的路径不存在 |
| 修复 | 映射命中时用 `deviceRoot()` 从映射结果推导设备根；未命中保持 NAS 卷原值，不猜 |
| 回归 | `internal/export/export_test.go` 的 `TestDC5DeviceID`（盘符 + UNC 两种映射） |
| 验证 | 隔离测试目录 5 个文件（含中文名、含逗号名），导入 → 标记 → 删除：3 个标记文件真实删除，2 个未标记文件完好，路径列显示 `U:\...`、驱动器列显示 `U:\` |

### 13.2 实测通过的兼容点

| 项 | 实测结果 |
|---|---|
| 表头与编码 | 17 列裸列名 + UTF-8 BOM + CRLF，DC5 正常识别 |
| 路径分隔符 | `folder_name` 用 `\` 且末尾带 `\`，与原生一致 |
| 设备标识 | `device_id` 为盘符根；删除页显示「<卷名> (U:)」 |
| 中文与逗号文件名 | 仅在需要时加引号，导入后文件名、路径都正确，删除正常 |
| 标记列 | `chk=1` 的行导入后即为已标记（3 个文件已被标记） |
| 分组 | `groupno` 导入后按组呈现，组内文件顺序与导出一致 |
| 删除行为 | 走 Windows Shell；SMB 位置无回收站，会二次确认「永久删除」 |
| 判据一致性 | 同名 + 等大（容差 0）与 DC5 原生同名模式结果一致（见 §8） |

### 13.3 已知不理想但不阻断

- **表头固定带 `duration`/`width`/`height` 三列**，即使全是普通文件，DC5 仍以「视频模式 (哈希值)」加载。功能不受影响（导入、标记、删除均正常），只是模式标签不对。若要修正，需按「是否存在视频行」动态决定表头列数（12/14 列 vs 17 列），改动前须重新验证 DC5 导入。
- `hash`/`hashquick` 导出为空，`device_type` 为空。DC5 不做校验时无影响；若用户在 DC5 内触发「重新校验」类操作，可能提示文件已变更。
- DC5 的 `/p` 与 `/o` 在本版（5.23.0 便携版）实测无效，且**不是便携版特有的**：`/i` `/a` `/c` `/data` 同一二进制全部正常，说明参数解析框架可用，是该版本对这两个开关的实现/用法问题。未能定性到具体原因（同版本安装版对照实验未做），跑分流程已绕开，不影响结论。

### 13.4 复验步骤（改动导出后必做）

1. 在 NAS 上建隔离目录，放 3 个同名同大小文件 + 1 个中文含逗号名文件（全部为测试专用，可随时删）。
2. 临时实例 `volumes` 只指向该目录，`path_maps` 至少含一条盘符映射；扫描 → `POST /api/export {"format":"dc5","mode":"name"}`。
3. 检查导出：`folder_name` 是盘符路径、`device_id` 是盘符根、中文行有引号。
4. 在 DC5 副本里「CSV 导入」→ 看路径列与驱动器列 → 「文件删除」标签页确认标记数 → 删除。
5. 回 NAS 核对：只剩未标记文件；`find <目录> -type f | wc -l` 与预期一致。

## 14. 完整测试的轮次编排

跑满一轮完整对比的成本与顺序（每档 3 轮，ABBA 交错）：

| 顺序 | 侧 | 档 | 预计耗时 | 前置动作 |
|---|---|---|---|---|
| 1 | verify | A | ~12 s | 删临时数据目录重建 |
| 2 | DC5 | A | ~2 min | 清 `dc5data`、注入 `name-size.dc` |
| 3 | DC5 | A | ~2 min | 同上 |
| 4 | verify | A | ~12 s | 重建 |
| 5 | verify | A | ~12 s | 重建 |
| 6 | DC5 | A | ~2 min | 同上 |
| 7–12 | 两侧 | B | DC5 每轮 6 min 起 | 子集固定，其余同 A |

- A 档 6 步合计约 7 分钟；B 档 6 步合计约 20 分钟起（DC5 侧受 SMB 随机读支配）。
- 每轮开始前按 §6 处理 SMB 缓存（`net use /delete` 重挂）与 NAS page cache（有权限时）。
- 单轮结果全部保留，报告中位数与极差，不隐藏离散度。

## 15. 实测补充：Windows 非法文件名字符（2026-12-01）

- 事实：`" < > | ? *` 是 Windows 文件名非法字符。NAS（Linux）允许，经 SMB 到 Windows 后**长名无法表示**：`Get-ChildItem` 只见 8.3 短名（实测长名 `x,y"z 中文.bin` → 短名 `XU82L6~2.BIN`），`[IO.File]::Exists(长名)` 直接返回 False。
- 后果：DC5 导入此类行能正确显示（CSV 转义无误，列表与驱动器列都正常），但「文件删除」必然失败，单文件重试同样失败。这是 Windows/SMB 的固有约束，**不是导出缺陷**。
- 处置：导出侧继续输出真实长名（信息完整、不臆造短名）；此类文件在 DC5 侧不可删，改在 verify 界面或 NAS 侧处理。`TestDC5CSVCompat` 只保证 CSV 层往返无损，不承诺 Windows 侧可访问。

## 16. 执行环境约束（本轮实测，覆盖 §6 的理想做法）

- NAS `sudo -n true` 返回密码要求 → **不能 drop_caches**。
- 本机 7 个 SMB 映射（T/U/V/W/X/Y/Z）均在占用 → **不能 `net use /delete` 重挂**。
- 结论：冷态不可得。等价严格性 = 严格 ABBA + 每档 3 轮 + 中位数与极差，报告中注明「元数据热」。
- 补充对照档 D：把 B 档子集拷到本机盘（28.62 GiB，robocopy 约 3 分钟），让 DC5 本地扫，把「实现快慢」与「通路快慢」分离。D 档两轮 18.4 s / 18.4 s，极差 0，与 verify 的 16.2 s 相差约 12%。
- 视频档（C）构造方式：NAS 上 ffmpeg 合成三组 30 s / 720p / 带正弦音轨样本（组间色相与音高不同，组内做降码率与裁剪变体），避免触碰用户私密影库；DC5 侧用自带向导 `Compare videos by frames.xml`（`ScanMode=3`、`Check_Video_Setting=vframes1`）与 `Compare videos by audio track.xml`（`asimilarquick`）逐项套用生成配置档。

