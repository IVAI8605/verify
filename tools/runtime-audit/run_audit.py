#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""运行时审计入口。

用法（在仓库根目录执行）：
  python tools/runtime-audit/run_audit.py deploy    # 上传二进制/脚本（可选，需先本地构建 dist/verify-audit）
  python tools/runtime-audit/run_audit.py corpus    # 重建合成语料 + ground_truth.json
  python tools/runtime-audit/run_audit.py scan      # 触发一次全量扫描并等待完成
  python tools/runtime-audit/run_audit.py dump      # 打印各结果接口的形状（调试用）
  python tools/runtime-audit/run_audit.py p0        # 不变量 / 幂等 / 契约 / 互斥
  python tools/runtime-audit/run_audit.py p1        # 故障注入
  python tools/runtime-audit/run_audit.py p2        # 界面/API/DB 三方对账
  python tools/runtime-audit/run_audit.py all       # P0→P1→P2 全量，输出汇总报告

实际地址、SSH 主机、语料路径全部来自 cache/runtime-audit/config.json（不进版本库）。
"""
import json
import os
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import audit_lib as L  # noqa: E402


def out_dir(cfg):
    d = os.path.join(L.REPO, "cache", "runtime-audit", "reports", time.strftime("%Y%m%d-%H%M%S"))
    os.makedirs(d, exist_ok=True)
    return d


def cmd_deploy(cfg):
    binp = os.path.join(L.REPO, "dist", "verify-audit")
    if not os.path.exists(binp):
        raise SystemExit("先构建：go build -o dist/verify-audit .")
    L.ssh("mkdir -p %s/bin %s/run %s/data %s/report; rm -f %s/bin/verify.new" % ((cfg.root,) * 5), cfg.host)
    # 先传 .new 再 mv：目标文件正在运行时直接覆盖会 ETXTBSY，rename 则不受影响。
    L.scp(binp, cfg.root + "/bin/verify.new", cfg.host)
    L.ssh("chmod +x %s/bin/verify.new && mv -f %s/bin/verify.new %s/bin/verify" % ((cfg.root,) * 3), cfg.host)
    for name in ("dbq.py", "gen_corpus.py", "ctl.sh", "nasops.py"):
        src = os.path.join(L.HERE, name)
        if not os.path.exists(src):
            src = os.path.join(L.REPO, "cache", "runtime-audit", name)
        L.scp(src, "%s/run/%s" % (cfg.root, name), cfg.host)
    L.ssh("chmod +x %s/bin/verify %s/run/ctl.sh" % (cfg.root, cfg.root), cfg.host)
    print("deploy ok -> %s/bin/verify" % cfg.root)


def cmd_corpus(cfg):
    out = L.ssh("cd %s && python3 run/gen_corpus.py %s" % (cfg.root, cfg.root), cfg.host, timeout=600)
    print(out.strip())


def cmd_scan(cfg, mode="full"):
    t0 = time.time()
    L.scan(cfg, mode=mode)
    st = L.status(cfg)
    print(json.dumps({"elapsed": round(time.time() - t0, 1), "state": st.get("state", {})}, ensure_ascii=False))


def cmd_dump(cfg):
    h = L.Http(cfg)
    eps = ["/api/status", "/api/groups?mode=exact&page_size=1000", "/api/groups?mode=name&page_size=1000",
           "/api/groups/video?page_size=1000", "/api/groups/intro?page_size=1000",
           "/api/groups/audio?page_size=1000", "/api/groups/photo?page_size=1000",
           "/api/health/results?kind=empty", "/api/trash/list"]
    for ep in eps:
        st, body = h.get(ep)
        if isinstance(body, dict):
            keys = list(body.keys())
            snap = {k: (len(v) if isinstance(v, (list, dict)) else v) for k, v in body.items()}
            print(ep, st, json.dumps(snap, ensure_ascii=False)[:600])
            for k, v in body.items():
                if isinstance(v, list) and v and isinstance(v[0], dict):
                    print("   sample[%s]=" % k, json.dumps(v[0], ensure_ascii=False)[:400])
        else:
            print(ep, st, str(body)[:200])


def main():
    cfg = L.load_cfg()
    cmd = sys.argv[1] if len(sys.argv) > 1 else "help"
    if cmd == "deploy":
        cmd_deploy(cfg)
    elif cmd == "corpus":
        cmd_corpus(cfg)
    elif cmd == "scan":
        cmd_scan(cfg, sys.argv[2] if len(sys.argv) > 2 else "full")
    elif cmd == "dump":
        cmd_dump(cfg)
    elif cmd in ("p0", "p1", "p2", "all"):
        import probes  # 延迟导入，避免 deploy/corpus 依赖探针模块
        probes.run(cfg, cmd, out_dir(cfg))
    else:
        print(__doc__)


if __name__ == "__main__":
    main()
