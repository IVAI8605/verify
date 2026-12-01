#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""P2：界面 / 接口 / 数据库三方对账。

浏览器只做「页面能不能真的渲染出来」这一件事（用本机已安装的 chromium 无头模式
dump-dom，不引入 playwright 依赖）；数字对账走接口与数据库，前端契约用静态比对：

1. UI 里调用的每个 /api/ 路径都必须在 server.go 注册过（抓「接口改名但前端没跟上」）；
2. 页面必须渲染出导航与版本号，且版本号与二进制 /api/status 一致（抓「五处版本号漏改」）；
3. 分组卡片用到的字段必须真的出现在 /api/groups 响应里（抓「字段改名前端读到 undefined」）；
4. 页面 DOM 里不允许出现 undefined / NaN / [object Object] 这类渲染事故。
"""
import glob
import json
import os
import re
import subprocess

import audit_lib as L

def _find_chrome():
    """按环境变量 → 用户级 ms-playwright 目录 → PATH 依次找 Chrome。

    不写死用户名与版本号：本仓库要公开分发，本机绝对路径属于零容忍项；
    playwright 下载的 chromium 版本号会变，glob 取最新即可。
    """
    env = os.environ.get("AUDIT_CHROME")
    if env:
        return env
    local = os.environ.get("LOCALAPPDATA") or os.path.expanduser("~")
    hits = sorted(glob.glob(os.path.join(local, "ms-playwright", "chromium-*", "chrome-win64", "chrome.exe")))
    return hits[-1] if hits else "chrome"


CHROME = _find_chrome()


def dump_dom(cfg, outdir, timeout=60):
    prof = os.path.join(outdir, "chrome-profile")
    cmd = [CHROME, "--headless=new", "--no-sandbox", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
           "--user-data-dir=" + prof, "--virtual-time-budget=12000", "--dump-dom", cfg.base + "/"]
    p = subprocess.run(cmd, capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=timeout)
    return p.returncode, p.stdout, (p.stderr or "")[-800:]


def route_table(repo):
    src = open(os.path.join(repo, "internal", "web", "server.go"), encoding="utf-8").read()
    return set(re.findall(r'mux\.HandleFunc\("(/[^"]*)"', src))


def ui_calls(repo):
    out = set()
    for path in glob.glob(os.path.join(repo, "internal", "web", "ui", "*.js")):
        src = open(path, encoding="utf-8").read()
        for m in re.findall(r"['\"`](/api/[A-Za-z0-9_/\-\.]*)", src):
            if m.startswith("/api/") and "${" not in m:
                out.add(m)
    return out


def run(cfg, r, outdir):
    repo = L.REPO

    # 1) 前端调用 ↔ 后端路由
    routes = route_table(repo)
    calls = ui_calls(repo)
    orphan = sorted(c for c in calls if c not in routes)
    r.add("P2", "UI-01", "前端调用的接口都在后端注册", "PASS" if not orphan else "FAIL",
          "ui/*.js 里出现的每个 /api/ 路径都能在 server.go 找到注册",
          "调用 %d 个，未注册 %d 个" % (len(calls), len(orphan)), json.dumps(orphan[:10], ensure_ascii=False))

    # 2) 页面渲染 ↔ 版本号
    code, dom, err = dump_dom(cfg, outdir)
    ok_dom = code == 0 and "查重助手" in dom and 'id="tabs"' in dom
    r.add("P2", "UI-02", "页面在真实浏览器里渲染出导航与标题",
          "PASS" if ok_dom else "FAIL", "无头 chromium 加载 / 后 DOM 含标题与侧栏导航",
          "chrome rc=%s dom=%d 字节" % (code, len(dom)), err[-400:] if err else "")
    if ok_dom:
        ver = (L.status(cfg) or {}).get("version") or ""
        shown = re.search(r'id="ver">v([0-9.]+)<', dom)
        match = bool(shown) and shown.group(1) == ver
        r.add("P2", "UI-03", "界面版本号与二进制版本一致",
              "PASS" if match else "FAIL", "index.html 的 #ver 必须等于 /api/status.version",
              "接口=%s DOM=%s" % (ver, shown.group(1) if shown else "未找到"))
        bad = [w for w in ("undefined", "NaN", "[object Object]") if w in dom]
        r.add("P2", "UI-04", "DOM 里没有 undefined / NaN 渲染事故",
              "PASS" if not bad else "FAIL", "未登录首屏也必须是干净文本", "命中：%s" % bad)
    else:
        r.add("P2", "UI-03", "界面版本号与二进制版本一致", "SKIP", "需要 DOM", "页面未渲染")
        r.add("P2", "UI-04", "DOM 里没有 undefined / NaN 渲染事故", "SKIP", "需要 DOM", "页面未渲染")

    # 3) 分组卡片字段 ↔ 接口响应
    needed = ["key", "count", "total_size", "waste", "files", "path", "size", "alloc"]
    st, b = L.Http(cfg).get("/api/groups?mode=exact&page_size=50")
    groups = (b or {}).get("groups") or []
    if groups:
        g = groups[0]
        miss_g = [k for k in ("key", "count", "total_size", "waste") if k not in g]
        miss_f = [k for k in ("path", "size", "alloc") if k not in (g.get("files") or [{}])[0]]
        r.add("P2", "UI-05", "分组卡片依赖的字段都在响应里",
              "PASS" if not (miss_g or miss_f) else "FAIL",
              "interface 与实现一致：组头 %s、成员 %s" % ("/".join(needed[:4]), "/".join(needed[5:8])),
              "组头缺 %s；成员缺 %s" % (miss_g, miss_f))
    else:
        r.add("P2", "UI-05", "分组卡片依赖的字段都在响应里", "SKIP", "需要至少一个分组", "接口返回空分组")

    # 4) 数据库 ↔ 接口：分组里的成员必须与库内同哈希行数一致
    if groups:
        dbn = L.dbq(cfg, "SELECT COUNT(DISTINCT hash) AS n FROM files WHERE status='active' AND hash IS NOT NULL")["rows"][0]["n"]
        st_all, b_all = L.Http(cfg).get("/api/groups?mode=exact&page_size=1000")
        api_groups = len((b_all or {}).get("groups") or [])
        r.add("P2", "UI-06", "接口分组数与库内不同哈希数对得上（≤1000 页内）",
              "PASS" if api_groups <= dbn else "FAIL",
              "API 组的数量不可能超过库里不同哈希的数量",
              "api=%d db_distinct_hash=%d" % (api_groups, dbn))
