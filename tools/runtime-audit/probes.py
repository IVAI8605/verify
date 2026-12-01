#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""运行时审计探针：P0（不变量/幂等/契约/互斥）、P1（故障注入）、P2（三方对账）。

判定口径（每条断言都写明“设计预期”来自哪里）：
- 设计预期：AGENTS.md 硬约束、配置默认值、接口契约表、代码注释里的设计口径；
- 实际：API 返回、数据库快照、磁盘事实三方核对；
- status：PASS（符合）/ FAIL（预期与实现有差距）/ OBSERVE（尚无可判定口径，先记录）/ SKIP。
"""
import json
import os
import posixpath
import re
import shlex
import time

import audit_lib as L


# ---------------------------------------------------------------- 报告

class Report:
    def __init__(self, outdir):
        self.outdir = outdir
        self.items = []
        self.t0 = time.strftime("%Y-%m-%d %H:%M:%S")

    def add(self, stage, sid, title, status, expected="", actual="", evidence="", note=""):
        item = dict(stage=stage, id=sid, title=title, status=status,
                    expected=expected, actual=actual, evidence=evidence, note=note)
        self.items.append(item)
        print("[%s] %-7s %s | 预期=%s | 实际=%s" % (stage, status, title, str(expected)[:120], str(actual)[:120]))
        return item

    def summary(self):
        out = {"started": self.t0, "finished": time.strftime("%Y-%m-%d %H:%M:%S"), "counts": {}, "items": self.items}
        for it in self.items:
            out["counts"][it["status"]] = out["counts"].get(it["status"], 0) + 1
        return out

    def save(self):
        data = self.summary()
        L.dump(data, os.path.join(self.outdir, "report.json"))
        lines = ["# Verify 运行时审计报告", "", "- 开始：%s" % data["started"], "- 结束：%s" % data["finished"],
                 "- 统计：%s" % json.dumps(data["counts"], ensure_ascii=False), ""]
        for stage in ("P0", "P1", "P2"):
            its = [i for i in self.items if i["stage"] == stage]
            if not its:
                continue
            lines += ["## %s" % stage, "", "| 状态 | 编号 | 检查项 | 预期 | 实际 |", "|---|---|---|---|---|"]
            for i in its:
                lines.append("| %s | %s | %s | %s | %s |" % (
                    i["status"], i["id"], i["title"],
                    str(i["expected"]).replace("|", "/")[:160], str(i["actual"]).replace("|", "/")[:160]))
            for i in its:
                if i["status"] in ("FAIL", "OBSERVE") and (i.get("evidence") or i.get("note")):
                    lines += ["", "**%s %s**：%s%s" % (i["status"], i["id"], i.get("note", ""),
                                                     ("\n\n```\n%s\n```" % i["evidence"]) if i.get("evidence") else "")]
            lines.append("")
        path = os.path.join(self.outdir, "report.md")
        with open(path, "w", encoding="utf-8") as f:
            f.write("\n".join(lines))
        print("报告：%s" % path)
        return data


# ---------------------------------------------------------------- 小工具

def nas(cfg, cmd, args, timeout=180):
    return json.loads(L.ssh("python3 %s/run/nasops.py %s %s" % (
        shlex.quote(cfg.root), cmd, shlex.quote(json.dumps(args, ensure_ascii=False))), cfg.host, timeout=timeout))


def groups_of(h, ep):
    st, b = h.get(ep)
    if st != 200:
        return []
    return b.get("groups") or []


def find_group(groups, path):
    for g in groups:
        for f in g.get("files") or []:
            if f["path"] == path:
                return g
    return None


def rel(cfg, p):
    return p.replace(cfg.corpus, "")


def norm(p):
    """把非法 UTF-8 文件名统一成「Go/JSON 视角」的替换字符形式，便于与接口返回对齐。

    库里存的是原始字节；GT 里是 Python 的代理字符转义形式；接口返回是 U+FFFD。
    三方只有归一化之后才能比较，否则会把编码差异误报成索引缺失。
    """
    return p.encode("utf-8", "surrogateescape").decode("utf-8", "replace")


def log_tail(cfg, pattern, n=1):
    q = shlex.quote(pattern)
    out = L.ssh("grep -F %s %s/data/logs/verify.log | tail -n %d" % (q, cfg.root, n), cfg.host)
    return [x for x in out.splitlines() if x.strip()]


def log_mark(cfg):
    """记住当前日志行数，后续只看「这次操作之后」新写的行，避免读到上一轮的记录。"""
    return int(L.ssh("wc -l < %s/data/logs/verify.log" % cfg.root, cfg.host).strip() or 0)


def log_since(cfg, mark, pats):
    out = L.ssh("tail -n +%d %s/data/logs/verify.log" % (mark + 1, cfg.root), cfg.host)
    return [ln for ln in out.splitlines() if any(p in ln for p in pats)]


def scan_strict(cfg, h, mode="full", tries=8):
    """启动扫描并确认真的被接受（闸门忙时 409 要重试，不能把「没启动」当成「已运行」）。"""
    last = None
    for i in range(tries):
        st, b = h.post("/api/scan", {"mode": mode})
        if st == 200:
            return st, b
        last = (st, b)
        L.wait_idle(cfg, timeout=180)
        time.sleep(0.5 * (i + 1))
    return last


def running_kinds(h):
    st, b = h.get("/api/tasks")
    if st != 200:
        return set(), b
    out = b.get("running") or []
    return {x.get("kind") for x in out}, out


def wait_kind(h, kind, timeout=30):
    t0 = time.time()
    while time.time() - t0 < timeout:
        kinds, raw = running_kinds(h)
        if kind in kinds:
            return True, raw
        time.sleep(0.1)
    return False, raw


def idle_all(cfg, h, timeout=180):
    """把环境恢复到「没有长任务」：先取消转码，再等扫描/健康收尾。"""
    h.post("/api/transcode/cancel", {})
    t0 = time.time()
    while time.time() - t0 < timeout:
        kinds, raw = running_kinds(h)
        if not kinds:
            break
        time.sleep(0.5)
    L.wait_idle(cfg, timeout=timeout)


def last_int(text, prefix):
    m = re.search(prefix + r"(\d+)", text)
    return int(m.group(1)) if m else None


def wait_health(cfg, timeout=300):
    h = L.Http(cfg)
    t0 = time.time()
    while time.time() - t0 < timeout:
        st, b = h.get("/api/health/status")
        p = (b or {}).get("progress") or {}
        if p.get("status") in ("done", "idle", "failed", "canceled"):
            return b
        time.sleep(2)
    return b


def fingerprint(cfg, h):
    eps = ["/api/groups?mode=exact&page_size=1000", "/api/groups?mode=name&page_size=1000",
           "/api/groups/video?page_size=1000", "/api/groups/intro?page_size=1000",
           "/api/groups/audio?page_size=1000", "/api/groups/photo?page_size=1000"]
    fp = {}
    for ep in eps:
        fp[ep] = sorted((g["key"], g["count"], g["waste"]) for g in groups_of(h, ep))
    return fp


# ---------------------------------------------------------------- P0

def reset_quarantine(cfg, h):
    """测试前置：把上一轮留在隔离区的文件全部恢复，保证本轮从干净状态开始。

    语料重建只改磁盘内容，不会清空 verify.db；不先回滚隔离区，上一轮的
    quarantine 行会让「文件是否被误移」的断言全部失真。
    """
    st, b = h.get("/api/trash/list")
    ids = [i["id"] for i in ((b or {}).get("items") or [])]
    if ids:
        h.post("/api/trash/restore", {"ids": ids})
        time.sleep(0.3)
    return len(ids)


def p0_prep(cfg):
    reset_quarantine(cfg, L.Http(cfg))
    L.ssh("cd %s && python3 run/gen_corpus.py %s" % (cfg.root, cfg.root), cfg.host, timeout=600)
    L.scan(cfg)
    h = L.Http(cfg)
    h.post("/api/health/scan", {"kind": "all"})
    wait_health(cfg)


def p0_index(cfg, h, gt, r):
    rows = L.dbq(cfg, "SELECT path FROM files WHERE status='active'")["rows"]
    paths = {norm(x["path"]) for x in rows}
    want = {norm(p) for p in gt["indexed"]}
    missing = sorted(want - paths)
    extra = sorted(paths - want)
    banned = sorted(norm(p) for p in gt["not_indexed"] if norm(p) in paths)
    r.add("P0", "IDX-01", "索引集合与磁盘事实一致",
          "FAIL" if (missing or extra or banned) else "PASS",
          "库里 %d 行应只覆盖语料 %d 个文件；排除项（@eaDir、符号链接）不得入库" % (len(paths), len(want)),
          "缺 %d / 多 %d / 不该有 %d" % (len(missing), len(extra), len(banned)),
          json.dumps({"missing": missing[:6], "extra": extra[:6], "banned": banned[:6]}, ensure_ascii=False))
    # 零字节文件：入库但 min_size=1 时不参与内容查重
    zo = gt["zero_files"]
    zero_in = [p for p in zo if p in paths]
    zero_group = [p for p in zo if find_group(groups_of(h, "/api/groups?mode=exact&page_size=1000"), p)]
    r.add("P0", "IDX-02", "零字节文件入库但不参与内容查重（min_size=1）",
          "PASS" if len(zero_in) == len(zo) and not zero_group else "FAIL",
          "两个 0 字节文件应各有一行，且不出现在精确组里",
          "入库 %d/%d，成组 %d 个" % (len(zero_in), len(zo), len(zero_group))
          , "")


def p0_exact(cfg, h, gt, r):
    gs = groups_of(h, "/api/groups?mode=exact&page_size=1000")
    by_path = {norm(f["path"]): g for g in gs for f in g.get("files") or []}
    bad = []
    for i, exp in enumerate(gt["exact_groups"]):
        exp = [norm(p) for p in exp]
        keys = {by_path[p]["key"] for p in exp if p in by_path}
        absent = [rel(cfg, p) for p in exp if p not in by_path]
        if len(keys) != 1 or absent:
            bad.append({"group": i, "paths": [rel(cfg, p) for p in exp], "keys": len(keys), "absent": absent})
            continue
        g = by_path[exp[0]]
        members = {norm(f["path"]) for f in g["files"]}
        if members != set(exp):
            bad.append({"group": i, "paths": [rel(cfg, p) for p in exp],
                        "extra": [rel(cfg, p) for p in members - set(exp)]})
    r.add("P0", "EXACT-01", "构造语料的精确分组结果与预期一致",
          "PASS" if not bad else "FAIL",
          "%d 组预期：同内容文件必须同组、组内成员只能是预期集合" % len(gt["exact_groups"]),
          "不符 %d 组" % len(bad), json.dumps(bad[:4], ensure_ascii=False))

    for pair in gt["no_group"]:
        g1, g2 = find_group(gs, pair[0]), find_group(gs, pair[1])
        same = g1 is not None and g2 is not None and g1["key"] == g2["key"]
        if same:
            r.add("P0", "EXACT-02", "同大小不同内容不得成组", "FAIL",
                  "同大小但内容不同的两个文件不应同组", "被归到同一组",
                  json.dumps([rel(cfg, p) for p in pair], ensure_ascii=False))
            return
    r.add("P0", "EXACT-02", "同大小不同内容不得成组", "PASS",
          "同大小但内容不同的两个文件不应同组", "未成组")

    # 组口径：total_size/waste 按「去重后的实际占用」计算。
    # 硬链接是同一 inode 的两个路径，只能算一份（设计：按 dev+inode 去重）。
    mism = []
    for g in gs:
        uniq = {}
        for f in g["files"]:
            uniq[f.get("inode") or f["path"]] = int(f.get("alloc") or f["size"])
        allocs = list(uniq.values())
        if g["total_size"] != sum(allocs) or g["waste"] != sum(allocs) - max(allocs):
            mism.append({"key": g["key"][:12], "count": g["count"], "total": g["total_size"],
                         "waste": g["waste"], "sum_alloc": sum(allocs)})
    r.add("P0", "EXACT-03", "total_size/waste 与实际占用（alloc）自洽",
          "PASS" if not mism else "FAIL",
          "total=Σalloc、waste=Σalloc-max(alloc)（稀疏文件按块统计才不虚高）",
          "不符 %d 组" % len(mism), json.dumps(mism[:4], ensure_ascii=False))

    g = find_group(gs, gt["hardlink_pair"][0])
    if g is None:
        r.add("P0", "EXACT-04", "硬链接不计可回收空间", "PASS", "同一 inode 的两条路径不应产生浪费", "未成组")
    else:
        r.add("P0", "EXACT-04", "硬链接不计可回收空间",
              "PASS" if g["waste"] == 0 else "FAIL",
              "同一 inode 的两条路径 waste 必须为 0（设计：按 dev+inode 去重）",
              "waste=%d count=%d" % (g["waste"], g["count"]))


def p0_db(cfg, h, gt, r):
    sparse = gt["sparse"]["path"]
    rows = L.dbq(cfg, "SELECT size, alloc, path FROM files WHERE path LIKE '%%/sparse/%%'")["rows"]
    if not rows:
        r.add("P0", "DB-01", "稀疏文件按实际占用统计", "FAIL", "sparse.bin 应有 alloc（st_blocks*512）", "库中无该行")
    else:
        row = rows[0]
        r.add("P0", "DB-01", "稀疏文件按实际占用统计",
              "PASS" if 0 < int(row["alloc"]) <= int(row["size"]) // 10 else "FAIL",
              "逻辑 %d 字节，alloc 应远小于 size" % int(row["size"]),
              "size=%s alloc=%s" % (row["size"], row["alloc"]))

    enc = L.dbq(cfg, "SELECT path FROM files WHERE path LIKE '%%/encoding/%%'")["rows"]
    r.add("P0", "DB-02", "非 UTF-8 文件名照常入库（不丢行）",
          "PASS" if len(enc) == 1 else "FAIL", "encoding 目录下 1 个不合法 UTF-8 文件名应入库 1 行",
          "入库 %d 行；日志：%s" % (len(enc), "; ".join(log_tail(cfg, "文件名不是合法 UTF-8"))[-160:]))

    counts = (L.status(cfg) or {}).get("counts") or {}
    files_active = L.dbq(cfg, "SELECT COUNT(*) AS n FROM files WHERE status='active'")["rows"][0]["n"]
    if isinstance(counts, dict) and "files" in counts:
        r.add("P0", "DB-03", "概览计数与库内实际行数一致",
              "PASS" if counts["files"] == files_active else "FAIL",
              "status.counts.files == count(active)", "api=%s db=%s" % (counts["files"], files_active))
    else:
        r.add("P0", "DB-03", "概览计数与库内实际行数一致", "OBSERVE",
              "status.counts.files == count(active)", "响应中没有 files 字段",
              json.dumps(counts, ensure_ascii=False)[:200])


def p0_health(cfg, h, gt, r):
    got = {}
    for kind in gt["health"]:
        st, b = h.get("/api/health/results?kind=%s" % kind)
        got[kind] = {norm(i["path"]) for i in (b.get("items") or [])} if isinstance(b, dict) else set()
    miss = {}
    for kind, paths in gt["health"].items():
        m = [rel(cfg, p) for p in paths if norm(p) not in got.get(kind, set())]
        if m:
            miss[kind] = m
    r.add("P0", "HEALTH-01", "七类健康检测命中合成语料的预期样本",
          "PASS" if not miss else "FAIL",
          "空文件2/空目录1/扩展名不符1/繁体1/临时文件1 都应命中",
          "未命中：%s" % json.dumps(miss, ensure_ascii=False) if miss else "全部命中")


def p0_protect(cfg, h, gt, r):
    prot = gt["protect_dir"] + "/prot-b.bin"
    st, b = h.post("/api/trash/preview", {"action": "trash", "paths": [prot]})
    blocked = False
    txt = json.dumps(b, ensure_ascii=False)
    if st == 200 and isinstance(b, dict):
        for it in (b.get("items") or []):
            if prot in json.dumps(it, ensure_ascii=False) and (it.get("ok") is False or it.get("blocked")
                                                              or it.get("protected") or "保护" in json.dumps(it, ensure_ascii=False)):
                blocked = True
    else:
        blocked = "保护" in txt
    r.add("P0", "PROT-01", "保护目录在预检阶段被拦截",
          "PASS" if blocked else "FAIL",
          "protect_paths 内文件照常参与查重，但清理必须拦截",
          "preview(%s): %s" % (st, txt[:220]),
          txt[:600])

    st2, b2 = h.post("/api/trash", {"paths": [prot]})
    exists = nas(cfg, "stat", {"paths": [prot]})[0]["exists"]
    r.add("P0", "PROT-02", "保护目录在真正执行时被拦截（文件仍在原处）",
          "PASS" if exists else "FAIL",
          "执行后文件必须仍在原路径，响应应说明被保护拦截",
          "exists=%s resp(%s)=%s" % (exists, st2, json.dumps(b2, ensure_ascii=False)[:200])
          , json.dumps(b2, ensure_ascii=False)[:600])
    if not exists:
        # 交互修复：万一真的被移走，立刻从隔离区恢复，避免污染后续断言
        ids = [i["id"] for i in (h.get("/api/trash/list")[1].get("items") or []) if prot in i.get("orig_path", "")]
        if ids:
            h.post("/api/trash/restore", {"ids": ids})


def p0_intro(cfg, h, r):
    """片头分组的「可回收空间」口径与其他分组是否一致。

    设计没有写死口径，但 exact/video 组都用 alloc 求和（界面同一列「可回收」），
    如果片头组改用逻辑 size，同一块界面上会同时出现两种单位，用户会算不平。
    """
    st, b = h.get("/api/groups/intro?page_size=1000")
    groups = (b or {}).get("groups") or []
    shown_ps = (b or {}).get("page_size")
    r.add("P0", "INTRO-01", "片头分组接口的 page_size 钳制与其它分组一致",
          "PASS" if shown_ps == 1000 else "OBSERVE",
          "exact/video 分组 1000 封顶，片头分组应同口径",
          "请求 1000，返回 page_size=%s" % shown_ps)
    if not groups:
        r.add("P0", "INTRO-02", "片头组 total_size 与占用口径自洽", "SKIP", "需要至少一个片头组", "无片头组")
        return
    g = groups[0]
    sum_size = sum(int(f["size"]) for f in g["files"])
    allocs = {}
    for f in g["files"]:
        allocs[f.get("inode") or f["path"]] = int(f.get("alloc") or f["size"])
    sum_alloc = sum(allocs.values())
    same = g["total_size"] in (sum_size, sum_alloc)
    which = "逻辑 size 求和" if g["total_size"] == sum_size else ("alloc 求和" if g["total_size"] == sum_alloc else "两者都不是")
    r.add("P0", "INTRO-02", "片头组 total_size 与占用口径自洽",
          "PASS" if same else "FAIL", "total_size 必须等于 Σsize 或 Σalloc 之一",
          "total=%s = %s（Σsize=%s，Σalloc=%s，waste=%s）" % (g["total_size"], which, sum_size, sum_alloc, g["waste"]))
    if sum_size != sum_alloc:
        r.add("P0", "INTRO-03", "片头组与 exact 组的空间口径是否一致", "OBSERVE",
              "两组在同一界面展示「可回收空间」，理想上同一单位",
              "片头组走 %s；exact 组走 alloc 求和（Σsize=%d ≠ Σalloc=%d）" % (which, sum_size, sum_alloc))


def p0_idempotent(cfg, h, r):
    before = fingerprint(cfg, h)
    mark = log_mark(cfg)
    L.scan(cfg)
    time.sleep(1.0)  # 日志落盘有毫秒级延迟，等一拍再读，避免读到上一轮的记录
    lines = log_since(cfg, mark, ["预哈希：待计算", "BLAKE3 完整校验：预哈希重复候选", "图片指纹分析完成"])
    after = fingerprint(cfg, h)
    same = before == after
    pick = lambda pat: next((x for x in lines if pat in x), "")
    quick_line = pick("预哈希：待计算")
    full_line = pick("BLAKE3 完整校验：预哈希重复候选")
    n_quick = last_int(quick_line, "待计算 ")
    n_full = last_int(full_line, "候选 ")
    r.add("P0", "IDEM-01", "未改动文件时重扫不重新计算哈希、结果集不变",
          "PASS" if same and n_quick == 0 and n_full == 0 else "FAIL",
          "第二次扫描：预哈希待计算 0、BLAKE3 候选 0、6 类分组指纹完全一致",
          "指纹一致=%s，预哈希待计算=%s，BLAKE3 候选=%s" % (same, n_quick, n_full),
          "\n".join(lines[:6]))

    img_line = pick("图片指纹分析完成")
    n_img = last_int(img_line, "共处理 ")
    if not img_line:
        r.add("P0", "IDEM-02", "重扫不重复计算图片指纹", "PASS", "无图片分析动作即视为跳过", "本轮无该阶段日志")
    else:
        r.add("P0", "IDEM-02", "重扫不重复计算图片指纹",
              "PASS" if n_img == 0 else "OBSERVE",
              "图片指纹已入库（img_size/img_mtime 可判失效），重扫应 0 个",
              "共处理 %s 个" % n_img, img_line)


def unauth_get(cfg, path):
    """完全不带 Cookie / Authorization 的请求，用来验证「未登录不该拿到东西」。"""
    import urllib.error
    import urllib.parse
    import urllib.request
    url = cfg.base + urllib.parse.quote(path, safe="/?=&")
    req = urllib.request.Request(url)
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            return resp.status, resp.read(200).decode("utf-8", "replace")
    except urllib.error.HTTPError as ex:
        return ex.code, ex.read(200).decode("utf-8", "replace")
    except Exception as ex:  # 网络层异常按 0 处理，报告里能看出请求根本没到
        return 0, str(ex)


def p0_contract(cfg, h, r):
    raw_ok = cfg.corpus + "/exact/a1.bin"
    cases = [
        ("TRASH 分页下界", "GET", "/api/trash?limit=abc", 400, "分页参数"),
        ("TRASH 分页上界", "GET", "/api/trash?limit=501", 400, "1–500"),
        ("trash/list 只读分页", "GET", "/api/trash/list?limit=abc", 400, "分页参数"),
        ("groups page_size 钳制", "GET", "/api/groups?page_size=5000", 200, None),
        ("导入会话参数名", "GET", "/api/import/groups?session=2", 400, "会话 ID"),
        ("同名分组走查询参数而非子路径", "GET", "/api/groups/name", 404, None),
        ("隔离区导出未指定条目", "GET", "/api/trash/export", 400, "未指定导出条目"),
        ("扫描必须显式给模式", "POST", "/api/scan", 400, "mode"),
        ("folder_rename 布尔字段", "POST", "/api/folder_rename", 400, "布尔"),
        ("transcode max_res 字符串字段", "POST", "/api/transcode", 400, "字符串"),
        ("retain/score 空分组", "POST", "/api/retain/score", 400, "未选择分组"),
        # SEC-6：除 /api/events 外，查询参数令牌一律无效；未鉴权连文件内容都不该拿到
        ("raw 未鉴权访问卷内文件", "NOAUTH", "/api/raw?path=" + raw_ok, 401, None),
        ("raw 查询参数令牌不被接受", "NOAUTH", "/api/raw?path=" + raw_ok + "&token=" + L.token(cfg), 401, None),
        ("status 未鉴权不泄露扫描路径", "NOAUTH", "/api/status", 200, None),
    ]
    bodies = {
        "/api/scan": {},
        "/api/folder_rename": {"prefix_a": "", "paths": []},
        "/api/transcode": {"paths": [], "max_res": 0},
        "/api/retain/score": {"groups": []},
    }
    fails = []
    for title, method, path, want, sub in cases:
        if method == "NOAUTH":
            st, body = unauth_get(cfg, path)
            body_txt = body
        elif method == "POST":
            st, b = h.post(path, bodies.get(path, {}))
            body_txt = json.dumps(b, ensure_ascii=False) if isinstance(b, dict) else str(b)
        else:
            st, b = h.get(path)
            body_txt = json.dumps(b, ensure_ascii=False) if isinstance(b, dict) else str(b)
        ok = st == want
        if ok and sub:
            ok = sub in body_txt
        if path == "/api/status":
            # 设计：未鉴权也能拿到最小状态（登录页要判断是否需要令牌），
            # 但绝不能带出扫描路径、卷列表或配置。所以断言不是 401，而是「不泄密」。
            ok = st == 200 and '"auth"' in body_txt and '"paths"' not in body_txt and '"config"' not in body_txt
        if path.startswith("/api/groups?page_size"):
            ok = st == 200 and b.get("page_size") == 1000
            body_txt = "page_size=%s" % b.get("page_size")
        if not ok:
            fails.append({"case": title, "want": want, "got": st, "body": body_txt[:160]})
        # 记录到报告（每例一行便于核对）
        r.add("P0", "CT-%-28s" % title, title + "（%s %s）" % (method, path),
              "PASS" if ok else "FAIL", "HTTP %s%s" % (want, (" + 文案含「%s」" % sub) if sub else ""),
              "HTTP %s %s" % (st, body_txt[:100]))
    r.add("P0", "CT-SUM", "接口契约表逐条核对",
          "PASS" if not fails else "FAIL", "%d 条契约全部符合" % len(cases),
          "不符 %d 条" % len(fails), json.dumps(fails, ensure_ascii=False)[:800])


def p0_mutex(cfg, h, r):
    """互斥矩阵：独占任务在跑时，另一类长任务必须被拒（不是排队、不是静默并行）。

    时序要点：本轮语料很小，一次扫描只有几秒，所以不能「sleep 一下再发请求」，
    必须先轮询 /api/tasks 确认占用者真的在跑，再立刻发冲突请求。
    """
    idle_all(cfg, h)

    # 1) 健康检测占槽时，扫描必须被拒。
    #    语料里专门放了 3000 个小文件当「时长基座」，健康检测窗口约 1 秒，
    #    足以在轮询到 health 之后稳定地发一次冲突请求。
    st, b = h.post("/api/health/scan", {"kind": "all"})
    window, raw = wait_kind(h, "health", timeout=10)
    if window:
        st2, b2 = h.post("/api/scan", {"mode": "full"})
        msg = json.dumps(b2, ensure_ascii=False)
        status = "PASS" if st2 == 409 else "FAIL"
        r.add("P0", "MTX-01", "健康检测占槽时拒绝启动扫描", status,
              "HTTP 409 + 中文占用者说明", "HTTP %s %s" % (st2, msg[:160]),
              json.dumps(raw, ensure_ascii=False)[:260])
    else:
        r.add("P0", "MTX-01", "健康检测占槽时拒绝启动扫描", "SKIP",
              "需要「健康检测正在跑」的时间窗", "启动响应 %s，10s 内 /api/tasks 无 health" % st)
    wait_health(cfg)
    idle_all(cfg, h)

    # 2) 扫描占槽时，健康检测 / 转码 / 另一路扫描都必须被拒
    st, b = scan_strict(cfg, h)
    window, raw = wait_kind(h, "scan", timeout=20)
    if not window:
        r.add("P0", "MTX-02", "扫描运行中拒绝健康检测", "SKIP",
              "需要「扫描正在跑」的时间窗", "扫描启动后窗口内 /api/tasks 无 scan（启动响应 %s）" % st)
        r.add("P0", "MTX-03", "扫描运行中拒绝转码", "SKIP", "同上", "同上")
        r.add("P0", "MTX-04", "/api/tasks 能看到占用者", "SKIP", "扫描期间 running 含 scan", "未捕获窗口")
        idle_all(cfg, h)
        return
    occ = json.dumps(raw, ensure_ascii=False)[:260]
    st_h, b_h = h.post("/api/health/scan", {"kind": "all"})
    st_t, b_t = h.post("/api/transcode", {"paths": [cfg.corpus + "/media/v2.mp4"], "quality": "high", "max_res": ""})
    st_s, b_s = h.post("/api/scan", {"mode": "full"})
    r.add("P0", "MTX-02", "扫描运行中拒绝健康检测",
          "PASS" if st_h == 409 else "FAIL", "HTTP 409（同为 io 独占组）",
          "HTTP %s %s" % (st_h, json.dumps(b_h, ensure_ascii=False)[:160]), occ)
    r.add("P0", "MTX-03", "扫描运行中拒绝转码",
          "PASS" if st_t == 409 else "FAIL", "HTTP 409（io 与 ffmpeg 两个独占组互斥）",
          "HTTP %s %s" % (st_t, json.dumps(b_t, ensure_ascii=False)[:160]), occ)
    r.add("P0", "MTX-04", "扫描运行中拒绝再起一次扫描",
          "PASS" if st_s == 409 else "FAIL", "HTTP 409", "HTTP %s %s" % (st_s, json.dumps(b_s, ensure_ascii=False)[:160]))
    r.add("P0", "MTX-05", "/api/tasks 能看到占用者",
          "PASS", "扫描期间 running 至少含 scan", occ)
    if st_t == 200:
        h.post("/api/transcode/cancel", {})
    idle_all(cfg, h)


# ---------------------------------------------------------------- P1

def p1_roundtrip(cfg, h, gt, r):
    src = gt["exact_groups"][0][0]
    before = nas(cfg, "stat", {"paths": [src]})[0]
    st, b = h.post("/api/trash", {"paths": [src]})
    rows = L.dbq(cfg, "SELECT id, orig_path, trash_path FROM quarantine ORDER BY id DESC LIMIT 3")["rows"]
    row = next((x for x in rows if x["orig_path"] == src), None)
    tx = nas(cfg, "stat", {"paths": [row["trash_path"]]})[0] if row else {"exists": False}
    r.add("P1", "RT-01", "移入隔离区：库行与磁盘文件同时存在",
          "PASS" if row and tx.get("exists") else "FAIL",
          "quarantine 行 + .verify-trash 目标文件都应在，且 sha256 不变",
          "row=%s trash_exists=%s sha_same=%s" % (bool(row), tx.get("exists"),
                                                 before.get("sha256") == tx.get("sha256")),
          json.dumps(row, ensure_ascii=False)[:300])
    if row:
        st, b = h.post("/api/trash/restore", {"ids": [row["id"]]})
        after = nas(cfg, "stat", {"paths": [src]})[0]
        r.add("P1", "RT-02", "隔离区恢复后文件回到原路径且内容不变",
              "PASS" if after.get("exists") and after.get("sha256") == before.get("sha256") else "FAIL",
              "恢复后原路径存在，sha256 与移入前一致",
              "exists=%s sha_same=%s resp=%s" % (after.get("exists"), after.get("sha256") == before.get("sha256"),
                                                json.dumps(b, ensure_ascii=False)[:120])
              , json.dumps(b, ensure_ascii=False)[:500])
        L.scan(cfg)


def p1_writefail(cfg, h, gt, r):
    """写失败注入：在隔离区的目标目录位置放一个同名普通文件，MkdirAll 会拿到 ENOTDIR。

    不用 chmod 做注入：本机实测 0500 目录对当前账号仍然可写（NAS 的挂载/ACL 行为），
    权限注入在这里不成立，改用结构性失败才可控。
    """
    tdir = cfg.corpus + "/.verify-trash"
    if not nas(cfg, "stat", {"paths": [tdir]})[0]["exists"]:
        r.add("P1", "WF-00", "隔离区目录存在", "SKIP", "先做一次隔离再建目录", "目录不存在")
        return
    victim = gt["exact_groups"][0][1]
    if not nas(cfg, "stat", {"paths": [victim]})[0]["exists"]:
        L.scan(cfg)
    day = time.strftime("%Y-%m-%d")
    rel_dir = posixpath.relpath(posixpath.dirname(victim), cfg.corpus)
    leaf = cfg.corpus + "/.verify-trash/" + day + "/" + rel_dir
    L.ssh("rm -rf %s && printf x > %s" % (shlex.quote(leaf), shlex.quote(leaf)), cfg.host)
    mw = L.dbq(cfg, "SELECT COALESCE(MAX(id),0) AS m FROM quarantine")["rows"][0]["m"]
    try:
        st, b = h.post("/api/trash", {"paths": [victim]})
    finally:
        L.ssh("rm -f %s && mkdir -p %s" % (shlex.quote(leaf), shlex.quote(leaf)), cfg.host)
    exists = nas(cfg, "stat", {"paths": [victim]})[0]["exists"]
    new_rows = L.dbq(cfg, "SELECT id, orig_path FROM quarantine WHERE id > %d" % mw)["rows"]
    qrows = [x for x in new_rows if x["orig_path"] == victim]
    r.add("P1", "WF-01", "隔离区目标目录不可建时拒绝移动，不留半成品",
          "PASS" if exists and not qrows else "FAIL",
          "文件仍在原路径、无残留 quarantine 行、响应给出失败原因；若行已写入必须回滚",
          "exists=%s 新增行=%d resp(%s)=%s" % (exists, len(qrows), st, json.dumps(b, ensure_ascii=False)[:180])
          , json.dumps(b, ensure_ascii=False)[:600])
    if not exists or qrows:
        ids = [x["id"] for x in new_rows]
        if ids:
            h.post("/api/trash/restore", {"ids": ids})
            L.scan(cfg)


def p1_vanish(cfg, h, gt, r):
    off = cfg.corpus + "-off"
    before = L.dbq(cfg, "SELECT COUNT(*) AS n FROM files WHERE status='active'")["rows"][0]["n"]
    nas(cfg, "rename", {"src": cfg.corpus, "dst": off})
    try:
        st, b = h.post("/api/scan", {"mode": "full"})
        L.wait_idle(cfg, timeout=60)
    finally:
        nas(cfg, "rename", {"src": off, "dst": cfg.corpus})
    after = L.dbq(cfg, "SELECT COUNT(*) AS n FROM files WHERE status='active'")["rows"][0]["n"]
    logs = log_tail(cfg, "跳过失效索引清理") + log_tail(cfg, "未发现可扫描的存储卷")
    r.add("P1", "VN-01", "扫描根消失时不按「这次没看到」清索引",
          "PASS" if after == before else "FAIL",
          "库里 %d 行必须原样保留（卷离线不等于文件被删）" % before,
          "扫描响应(%s)=%s；行数 %d → %d" % (st, json.dumps(b, ensure_ascii=False)[:120], before, after),
          "\n".join(logs[-4:]))
    L.scan(cfg)


def sql_lit(s):
    """dbq.py 只接受一条完整 SQL（不支持参数绑定），字面量在这里转义。"""
    return "'" + str(s).replace("'", "''") + "'"


def wait_up(cfg, timeout=30):
    t0 = time.time()
    while time.time() - t0 < timeout:
        try:
            st, _ = L.Http(cfg).get("/api/status")
            if st == 200:
                return True
        except Exception:
            pass
        time.sleep(0.5)
    return False


def p1_kill9(cfg, h, gt, r):
    import threading
    batch = gt["p1lab"]["batch"]
    idle_all(cfg, h)  # 闸门空闲才开始，否则 trash 先被 409 拒绝，等于没做这个测试
    res = {}

    def do_trash():
        try:
            res["st"], res["b"] = h.post("/api/trash", {"paths": batch})
        except Exception as ex:  # 进程被杀时连接会断，这不是测试失败，是预期现象
            res["err"] = str(ex)

    th = threading.Thread(target=do_trash)
    th.start()
    time.sleep(0.02)  # 让请求真正进入批量移动循环，再硬杀，制造「进行到一半」的现场
    L.ssh("sh %s/run/ctl.sh kill9" % cfg.root, cfg.host)
    th.join(timeout=15)
    time.sleep(0.5)
    L.ssh("sh %s/run/ctl.sh start" % cfg.root, cfg.host)
    wait_up(cfg)
    L.wait_idle(cfg, timeout=60)

    rows = L.dbq(cfg, "SELECT id, orig_path, trash_path FROM quarantine")["rows"]
    qmap = {x["orig_path"]: x for x in rows}
    on_disk = {x["path"] for x in L.dbq(cfg, "SELECT path FROM files WHERE status='active'")["rows"]}
    orig = {p: s for p, s in zip(batch, nas(cfg, "stat", {"paths": batch}))}
    trash_dir = cfg.corpus + "/.verify-trash"
    found_in_trash = L.ssh("find %s -name 'b*.bin' 2>/dev/null | wc -l" % trash_dir, cfg.host).strip()

    orphans_row = [p for p in batch if p in qmap and not nas(cfg, "stat", {"paths": [qmap[p]["trash_path"]]})[0]["exists"]]
    orphans_file = []
    for p in batch:
        if orig[p]["exists"] or p in qmap:
            continue
        # 原路径没有、库也没有记录：再看它是不是已经躺在隔离目录里（这同样是「没记账」）
        base = os.path.basename(p)
        hit = L.ssh("find %s -name %s 2>/dev/null | head -1" % (trash_dir, shlex.quote(base)), cfg.host).strip()
        orphans_file.append({"path": rel(cfg, p), "in_trash_dir": bool(hit), "trash_hit": hit})
    ghost_rows = [p for p in batch if p in qmap and p in on_disk]
    partial = len([p for p in batch if p in qmap])
    if res.get("st") == 200 and partial >= len(batch):
        r.add("P1", "K9-01", "批量隔离中途 kill -9：不留「文件没了但没记账」", "SKIP",
              "需要「批量动作进行到一半」的窗口",
              "整批 %d 个在 kill 生效前就完成（HTTP 200），本轮没命中中途窗口；结论不成立" % len(batch))
        r.add("P1", "K9-02", "隔离行与索引行不同时存在", "SKIP", "同上", "同上")
        ids = [qmap[p]["id"] for p in batch if p in qmap]
        if ids:
            h.post("/api/trash/restore", {"ids": ids})
            L.scan(cfg)
        return
    r.add("P1", "K9-01", "批量隔离中途 kill -9：不留「文件没了但没记账」",
          "PASS" if not orphans_file else "FAIL",
          "每个批次文件要么还在原路径、要么有 quarantine 行（先记账再动手）",
          "已记账 %d/%d；失联 %d 个；行在文件无 %d 个；隔离目录现有 %s 个 b*.bin；请求结局=%s" % (
              partial, len(batch), len(orphans_file), len(orphans_row), found_in_trash,
              res.get("err") and "连接中断（预期）" or res.get("st")),
          json.dumps({"orphans_file": orphans_file[:6], "orphans_row": orphans_row[:6]}, ensure_ascii=False))
    r.add("P1", "K9-02", "崩溃窗口内索引行与隔离行是否自洽",
          "PASS" if not ghost_rows else "OBSERVE",
          "理想：已进隔离区的文件不应仍在 active 索引里（不留指向空路径的条目）",
          "同时存在 %d 个；下一轮扫描后应被 DeleteMissing 清掉" % len(ghost_rows),
          json.dumps(ghost_rows[:5], ensure_ascii=False))
    moved = [p for p in batch if p in qmap]
    if moved:
        ids = [qmap[p]["id"] for p in moved][:120]
        st2, b2 = h.post("/api/trash/restore", {"ids": ids})
        back = [p for p in moved if nas(cfg, "stat", {"paths": [p]})[0]["exists"]]
        r.add("P1", "K9-03", "崩溃后批量恢复可行",
              "PASS" if len(back) == len(moved) else "FAIL",
              "已隔离的 %d 个文件全部可恢复" % len(moved), "恢复 %d/%d" % (len(back), len(moved)),
              json.dumps(b2, ensure_ascii=False)[:300])
    # 测试卫生：孤儿文件没有恢复记录，手工搬回原路径，避免污染下一轮语料
    for o in orphans_file:
        if o.get("trash_hit"):
            dest = cfg.corpus + o["path"]
            if not nas(cfg, "stat", {"paths": [dest]})[0]["exists"]:
                nas(cfg, "rename", {"src": o["trash_hit"], "dst": dest})



def p1_mtime(cfg, h, gt, r):
    victim = gt["exact_groups"][0][1]  # a2.bin
    st0 = nas(cfg, "stat", {"paths": [victim]})[0]
    rows = L.dbq(cfg, "SELECT hash FROM files WHERE path=%s" % sql_lit(victim))["rows"]
    if not rows:
        L.scan(cfg)
        rows = L.dbq(cfg, "SELECT hash FROM files WHERE path=%s" % sql_lit(victim))["rows"]
    if not rows:
        r.add("P1", "MT-01", "同大小改写 + 回拨 mtime 后，索引哈希必须更新", "SKIP",
              "需要目标文件在索引里", "重扫后仍无 %s 的索引行" % rel(cfg, victim))
        return
    old_hash = rows[0]["hash"]
    # 同大小改写 8 字节，再把 mtime 精确回拨到原值（只留 ctime 变化）
    nas(cfg, "modify", {"path": victim, "offset": 1000, "data": "deadbeefdeadbeef"})
    nas(cfg, "utime", {"path": victim, "mtime_ns": st0["mtime_ns"]})
    st1 = nas(cfg, "stat", {"paths": [victim]})[0]
    L.scan(cfg)
    new_hash = L.dbq(cfg, "SELECT hash FROM files WHERE path=%s" % sql_lit(victim))["rows"][0]["hash"]
    r.add("P1", "MT-01", "同大小改写 + 回拨 mtime 后，索引哈希必须更新",
          "PASS" if new_hash != old_hash else "FAIL",
          "ctime 由内核维护不可伪造；重扫不能只凭 size+mtime 判定未变",
          "size 不变=%s，mtime 还原=%s，hash 变=%s" % (
              st1["size"] == st0["size"], st1["mtime_ns"] == st0["mtime_ns"], new_hash != old_hash),
          "old=%s\nnew=%s\nctime %s -> %s" % (old_hash, new_hash, st0["ctime_ns"], st1["ctime_ns"]))


def p1_lost_file(cfg, h, gt, r):
    """文件被外部删除后重扫：索引行应清理。

    DeleteMissing 按「宽限一代」删除（last_seen < gen-1），单次扫描只推进一代，
    所以断言必须连扫两次——一次不删是设计，不是缺陷。
    """
    victim = gt["exact_groups"][1][0]  # s1.txt
    nas(cfg, "rename", {"src": victim, "dst": victim + ".gone"})
    L.scan(cfg)
    still1 = L.dbq(cfg, "SELECT COUNT(*) AS n FROM files WHERE path=%s" % sql_lit(victim))["rows"][0]["n"]
    L.scan(cfg)
    still = L.dbq(cfg, "SELECT COUNT(*) AS n FROM files WHERE path=%s" % sql_lit(victim))["rows"][0]["n"]
    r.add("P1", "LV-01", "文件真实消失后索引行被清理（宽限一代 ×2 扫描）",
          "PASS" if still == 0 else "FAIL", "第一次扫描允许保留（宽限一代），第二次必须删除",
          "第一次后残留 %d 行，第二次后残留 %d 行" % (still1, still))
    nas(cfg, "rename", {"src": victim + ".gone", "dst": victim})
    L.scan(cfg)


# ---------------------------------------------------------------- 入口

def run(cfg, cmd, outdir):
    r = Report(outdir)
    h = L.Http(cfg)
    if cmd in ("p0", "all"):
        p0_prep(cfg)
        gt = L.gt(cfg)
        p0_index(cfg, h, gt, r)
        p0_exact(cfg, h, gt, r)
        p0_intro(cfg, h, r)
        p0_db(cfg, h, gt, r)
        p0_health(cfg, h, gt, r)
        p0_protect(cfg, h, gt, r)
        p0_idempotent(cfg, h, r)
        p0_contract(cfg, h, r)
        p0_mutex(cfg, h, r)
    if cmd in ("p1", "all"):
        if cmd == "p1":
            p0_prep(cfg)
        gt = L.gt(cfg)
        p1_roundtrip(cfg, h, gt, r)
        p1_writefail(cfg, h, gt, r)
        p1_vanish(cfg, h, gt, r)
        p1_kill9(cfg, h, gt, r)
        p1_mtime(cfg, h, gt, r)
        p1_lost_file(cfg, h, gt, r)
    if cmd in ("p2", "all"):
        import ui_reconcile
        ui_reconcile.run(cfg, r, outdir)
    return r.save()
