#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""运行时审计公共库：远程执行、数据库快照查询、HTTP 客户端、扫描等待。

所有涉及机器地址、路径、端口的实际值都从 cache/runtime-audit/config.json 读取，
该目录已被 .gitignore 忽略，因此个人路径不会进版本库。
"""
import json
import os
import shlex
import subprocess
import time
import urllib.error
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", ".."))
DEFAULT_CFG = os.path.join(REPO, "cache", "runtime-audit", "config.json")


class Cfg(dict):
    @property
    def base(self):
        return self["base_url"].rstrip("/")

    @property
    def host(self):
        return self.get("ssh_host", "fnos")

    @property
    def root(self):
        return self["remote_root"]

    @property
    def data(self):
        return self.root + "/data"

    @property
    def corpus(self):
        return self.root + "/corpus"

    @property
    def report(self):
        return self.root + "/report"


def load_cfg(path=None):
    with open(path or DEFAULT_CFG, "r", encoding="utf-8") as f:
        return Cfg(json.load(f))


def ssh(cmd, host="fnos", timeout=180, check=True):
    """执行远程命令，返回 stdout（UTF-8）。失败抛 RuntimeError 并带 stderr。"""
    p = subprocess.run(
        ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", host, cmd],
        capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=timeout,
    )
    if check and p.returncode != 0:
        raise RuntimeError("ssh failed (%d): %s\n%s" % (p.returncode, cmd, p.stderr[-800:]))
    return p.stdout


def scp(local, remote, host="fnos"):
    p = subprocess.run(["scp", "-q", local, "%s:%s" % (host, remote)],
                       capture_output=True, text=True, encoding="utf-8", errors="replace")
    if p.returncode != 0:
        raise RuntimeError("scp failed: %s -> %s\n%s" % (local, remote, p.stderr[-400:]))


def token(cfg):
    if cfg.get("access_token"):
        return cfg["access_token"]
    out = ssh("cat %s/access-token.txt" % cfg.data, cfg.host)
    for line in out.splitlines():
        line = line.strip()
        if line.startswith("v_") and len(line) > 10:
            return line
    raise RuntimeError("未找到访问令牌")


class Http:
    def __init__(self, cfg, tok=None):
        self.cfg = cfg
        self.tok = tok or token(cfg)

    def req(self, method, path, body=None, timeout=20, raw=False):
        url = self.cfg.base + path
        data = None
        headers = {"Authorization": "Bearer " + self.tok, "Accept": "application/json"}
        if body is not None:
            data = json.dumps(body, ensure_ascii=False).encode("utf-8")
            headers["Content-Type"] = "application/json"
        r = urllib.request.Request(url, data=data, headers=headers, method=method)
        try:
            with urllib.request.urlopen(r, timeout=timeout) as resp:
                payload = resp.read()
                if raw:
                    return resp.status, payload
                try:
                    return resp.status, json.loads(payload.decode("utf-8"))
                except Exception:
                    return resp.status, payload.decode("utf-8", "replace")[:500]
        except urllib.error.HTTPError as e:
            payload = e.read()
            try:
                return e.code, json.loads(payload.decode("utf-8"))
            except Exception:
                return e.code, payload.decode("utf-8", "replace")[:500]

    def get(self, path, **kw):
        return self.req("GET", path, **kw)

    def post(self, path, body=None, **kw):
        return self.req("POST", path, body if body is not None else {}, **kw)


def dbq(cfg, sql, timeout=120):
    """在 NAS 上对 verify.db 做一致性快照后查询，返回 list[dict]。"""
    q = "python3 %s/run/dbq.py %s %s" % (shlex.quote(cfg.root), shlex.quote(cfg.root), shlex.quote(sql))
    out = ssh(q, cfg.host, timeout=timeout)
    start = out.find("{")
    if start < 0:
        raise RuntimeError("dbq 无输出：%s" % out[:300])
    return json.loads(out[start:])


def status(cfg):
    st, body = Http(cfg).get("/api/status")
    return body


def wait_idle(cfg, timeout=600, interval=1, allow_phase=()):
    """等待扫描/健康等长任务回到 idle。返回最后一次状态。"""
    t0 = time.time()
    h = Http(cfg)
    while time.time() - t0 < timeout:
        st, body = h.get("/api/status")
        s = body.get("state", {}) if isinstance(body, dict) else {}
        if not s.get("running") and s.get("phase") in ("", "idle"):
            return body
        time.sleep(interval)
    raise RuntimeError("等待 idle 超时：%s" % json.dumps(body, ensure_ascii=False)[:300])


def scan(cfg, mode="full", timeout=900, tries=6):
    """启动扫描并等它结束。闸门忙时 409 会退避重试——否则「上一任务刚结束、
    槽还没释放」的瞬间会被当成失败，后续断言全部失效。"""
    h = Http(cfg)
    last = None
    for i in range(tries):
        st, body = h.post("/api/scan", {"mode": mode})
        if st == 200:
            return wait_idle(cfg, timeout=timeout)
        last = (st, body)
        time.sleep(0.5 * (i + 1))
    raise RuntimeError("启动扫描失败(%s): %s" % last)


def dump(obj, path):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        json.dump(obj, f, ensure_ascii=False, indent=1)
    return path


def gt(cfg):
    out = ssh("cat %s/ground_truth.json" % cfg.report, cfg.host)
    return json.loads(out[out.find("{"):])
