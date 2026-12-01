#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""在 NAS 上对 verify.db 做一致性快照并执行只读 SQL，输出 JSON。

用法：python3 dbq.py <base> <sql>
- 通过 sqlite3 的 backup API 复制到 /tmp，避免直接读 WAL 库拿到撕裂状态；
- 只读查询，不修改源库；
- 输出 {"ok":true,"rows":[...]}。
"""
import json
import os
import sqlite3
import sys

base = sys.argv[1]
sql = sys.argv[2]
src = os.path.join(base, "data", "verify.db")
tmp = "/tmp/audit-snapshot-%d.db" % os.getpid()

try:
    con = sqlite3.connect("file:%s?mode=ro" % src, uri=True, timeout=10)
except sqlite3.Error:
    con = sqlite3.connect(src, timeout=10)
dst = sqlite3.connect(tmp)
con.backup(dst)
# 库里可能存着非法 UTF-8 的文件名（原始字节），必须先按 bytes 取回再自行替换，
# 否则 sqlite3 会在 fetch 时直接抛 "Could not decode to UTF-8"。
dst.text_factory = bytes
dst.row_factory = sqlite3.Row
cur = dst.cursor()
cur.execute(sql)

def clean(v):
    # 非法 UTF-8 文件名在 Python 里是代理字符，无法直接 JSON 序列化；替换后再输出。
    if isinstance(v, str):
        return v.encode("utf-8", "surrogateescape").decode("utf-8", "replace")
    if isinstance(v, bytes):
        return v.decode("utf-8", "replace")
    return v

rows = [{k: clean(v) for k, v in dict(r).items()} for r in cur.fetchall()]
dst.close()
con.close()
os.unlink(tmp)
print(json.dumps({"ok": True, "rows": rows}, ensure_ascii=False))
