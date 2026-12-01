# runtime-audit —— 运行时审计（设计预期 vs 实现）

在**独立测试实例**上对 Verify 做「不变量 / 幂等 / 契约 / 互斥 / 故障注入 / 界面三方对账」的黑盒审计。
断言口径来自代码与文档，不来自测试自身；每条都写清「预期」与「实际」，便于判断是 bug 还是设计。

## 前置条件

1. NAS 上有独立实例（端口与生产不同），语料目录独立，且**不碰真实媒体库**；
2. 本机 `cache/runtime-audit/config.json`（已被 `.gitignore` 忽略）填写连接信息：

```json
{"base_url":"http://<nas>:<port>","ssh_host":"<ssh 别名>","remote_root":"<测试根目录>","prod_base_url":"http://<nas>:8898"}
```

3. 本机需要 Go（交叉编译 linux/amd64）、Python 3；P2 的 DOM 部分需要本机有 chromium
   （默认读 `AUDIT_CHROME`，未设置时用 ms-playwright 的 chromium）。

## 用法

```powershell
python tools/runtime-audit\run_audit.py deploy   # 交叉编译 + 上传 + 重启测试实例
python tools/runtime-audit\run_audit.py corpus   # 重建语料与 ground_truth
python tools/runtime-audit\run_audit.py p0       # 不变量 / 幂等 / 契约 / 互斥
python tools/runtime-audit\run_audit.py p1       # 故障注入（隔离区、扫描根消失、kill -9、mtime 伪造）
python tools/runtime-audit\run_audit.py p2       # 界面 / 接口 / 数据库三方对账
python tools/runtime-audit\run_audit.py all      # 从重建语料开始全套
```

报告写在 `cache/runtime-audit/reports/<YYYYmmdd-HHMMSS>/`：`report.json`（机读）+ `report.md`（人读，
按 P0/P1/P2 分组，FAIL/OBSERVE 附证据块）。状态取值 `PASS / FAIL / OBSERVE / SKIP`。

## 文件

| 文件 | 位置 | 作用 |
|---|---|---|
| `audit_lib.py` | 本机 | ssh/scp、带令牌的 HTTP、`dbq` 快照查库、`scan`/`wait_idle` 编排 |
| `probes.py` | 本机 | P0/P1 断言实现 |
| `ui_reconcile.py` | 本机 | P2 断言实现（静态路由比对 + 无头浏览器 dump-dom） |
| `run_audit.py` | 本机 | 子命令入口与报告落盘 |
| `dbq.py` | NAS | sqlite3 backup API 复制后只读查询（`text_factory=bytes`，非法 UTF-8 文件名必须如此） |
| `nasops.py` | NAS | stat/utime/modify/rename/chmod/sha256 |
| `gen_corpus.py` | NAS | 幂等重建语料 + `ground_truth.json`（含健康检测时长基座） |
| `ctl.sh` | NAS | start/stop/kill9/status（setsid + pidfile；根目录由脚本位置反推，不写死路径） |

## 已知口径（别当成 bug）

- 隔离是「先搬文件后记账」，kill -9 落在两者之间会产生「文件已在隔离区但列表里没有」的孤儿；
  因此 K9-01 属**间歇性**观察项，复跑可能通过。
- 索引清理宽限一代（`last_seen < gen-1`），单次扫描不删残留行属设计。
- 硬链接组 `waste=0`、`total_size` 按 dev+inode 去重求和属设计。
- `/api/status` 未鉴权可读（只回 version/auth/state）属设计；`/api/raw`、`/api/thumb` 带 `?token=` 一律 401 属 SEC-6 有意收紧。
- `transcode` 在未占槽时是排队语义（`{"queued":1}`），只有占槽才 409。
