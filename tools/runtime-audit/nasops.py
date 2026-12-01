#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""NAS 侧文件操作助手，供探针做事实核对（避免复杂 shell 引号）。

用法：python3 nasops.py <cmd> '<json args>'
cmd:
  stat   {paths:[...]}                  -> [{path,exists,size,mtime_ns,ctime_ns,nlink,alloc,sha256}]
  utime  {path,mtime_ns}                -> {ok}
  modify {path,offset,data}             -> {ok}    # data 为 hex
  rename {src,dst}                      -> {ok}
  chmod  {path,mode}                    -> {ok}
  sha256 {paths:[...]}                  -> {path:hex}
"""
import hashlib
import json
import os
import sys


def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def main():
    cmd = sys.argv[1]
    a = json.loads(sys.argv[2])
    out = None
    if cmd == "stat":
        out = []
        for p in a["paths"]:
            try:
                st = os.lstat(p)
                out.append({
                    "path": p, "exists": True, "size": st.st_size,
                    "mtime_ns": st.st_mtime_ns, "ctime_ns": st.st_ctime_ns,
                    "nlink": st.st_nlink, "alloc": st.st_blocks * 512,
                    "sha256": sha256(p) if os.path.isfile(p) and st.st_size <= (64 << 20) else None,
                })
            except OSError:
                out.append({"path": p, "exists": False})
    elif cmd == "utime":
        os.utime(a["path"], ns=(a["mtime_ns"], a["mtime_ns"]))
        out = {"ok": True}
    elif cmd == "modify":
        data = bytes.fromhex(a["data"])
        with open(a["path"], "r+b") as f:
            f.seek(a["offset"])
            f.write(data)
        out = {"ok": True}
    elif cmd == "rename":
        os.rename(a["src"], a["dst"])
        out = {"ok": True}
    elif cmd == "chmod":
        os.chmod(a["path"], a["mode"])
        out = {"ok": True}
    elif cmd == "sha256":
        out = {p: sha256(p) for p in a["paths"]}
    else:
        raise SystemExit("unknown cmd " + cmd)
    print(json.dumps(out, ensure_ascii=False))


if __name__ == "__main__":
    main()
