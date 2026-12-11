#!/usr/bin/env python3
# Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
# SPDX-License-Identifier: MIT
"""重复实现检测（C75）：包内相似函数组数只降不升。

为什么需要：同一段流程骨架被复制到多个入口（撤销 5 个 handler 相似度 96–99%、
限流 4 个函数 100% 相同），改一处漏一处就是线上 bug。体量门禁管不了这个，
必须单独量"复制粘贴"的规模。

口径：同一包内、两者都 ≥18 行的函数，归一化（去注释/字符串/数字/小写标识符）后
difflib 相似度 ≥75% 记为一组。指标是"组数"，基线见 scripts/dup-baseline.txt。

为什么不在 quick-check 里跑：全仓两两比较约 1–2 分钟，日常门禁嫌慢。它属于
"发版前 + 阶段重构后"的检查，写进验证单的必跑项。

用法：
  python3 scripts/check-duplication.py                 # 对比基线
  python3 scripts/check-duplication.py --update-baseline
  python3 scripts/check-duplication.py --top 15        # 顺便打印最像的几组
"""

import argparse
import difflib
import os
import re
import sys
from collections import defaultdict

BASELINE = os.path.join("scripts", "dup-baseline.txt")
MIN_LINES = 18
THRESHOLD = 0.75


def normalize(body):
    body = re.sub(r"//.*", "", body)
    body = re.sub(r'"[^"]*"', '"S"', body)
    body = re.sub(r"\b\d+\b", "N", body)
    body = re.sub(r"\b[a-z][A-Za-z0-9_]*\b", "v", body)
    return body


def collect():
    funcs = defaultdict(list)
    for root, dirs, files in os.walk("internal"):
        for f in files:
            if not f.endswith(".go") or f.endswith("_test.go"):
                continue
            path = os.path.join(root, f)
            lines = open(path, encoding="utf-8", errors="ignore").read().splitlines()
            cur = None
            start = 0
            depth = 0
            for i, line in enumerate(lines):
                if cur is None and line.startswith("func "):
                    cur = line
                    start = i
                    depth = line.count("{") - line.count("}")
                elif cur is not None:
                    depth += line.count("{") - line.count("}")
                    if depth <= 0:
                        body = "\n".join(lines[start:i + 1])
                        if i + 1 - start >= MIN_LINES:
                            funcs[root].append((path, start + 1, cur, body))
                        cur = None
    return funcs


def groups(funcs):
    out = []
    for pkg, items in funcs.items():
        for a in range(len(items)):
            for b in range(a + 1, len(items)):
                fa, fb = items[a], items[b]
                na, nb = normalize(fa[3]), normalize(fb[3])
                if abs(len(na) - len(nb)) > len(na) * 0.5:
                    continue
                if difflib.SequenceMatcher(None, na, nb).quick_ratio() < THRESHOLD:
                    continue
                r = difflib.SequenceMatcher(None, na, nb).ratio()
                if r >= THRESHOLD:
                    out.append((r, fa, fb))
    out.sort(reverse=True)
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--update-baseline", action="store_true")
    ap.add_argument("--top", type=int, default=0)
    args = ap.parse_args()

    found = groups(collect())
    current = len(found)

    if args.update_baseline:
        with open(BASELINE, "w", encoding="utf-8") as f:
            f.write("# 重复实现组数基线（只降不升）。抽公共层后跑 --update-baseline 重写。\n")
            f.write("GROUPS=%d\n" % current)
        print("重复度基线已更新：%d 组 → %s" % (current, BASELINE))
        return 0

    base = None
    if os.path.exists(BASELINE):
        for raw in open(BASELINE, encoding="utf-8"):
            m = re.match(r"GROUPS=(\d+)", raw.strip())
            if m:
                base = int(m.group(1))

    if args.top:
        for r, fa, fb in found[: args.top]:
            print("%3.0f%%  %s:%d  %s" % (r * 100, fa[0], fa[1], fa[2][:64]))
            print("       %s:%d  %s" % (fb[0], fb[1], fb[2][:64]))

    if base is None:
        print("重复度检测：%d 组（无基线，建议先 --update-baseline）" % current)
        return 0
    if current > base:
        print("重复度检测 FAIL：%d 组 > 基线 %d（复制粘贴在增长，先抽公共层再提交）" % (current, base))
        for r, fa, fb in found[:8]:
            print("  %3.0f%%  %s:%d ↔ %s:%d" % (r * 100, fa[0], fa[1], fb[0], fb[1]))
        return 1
    print("重复度检测 PASS：%d 组（基线 %d，未增长）" % (current, base))
    return 0


if __name__ == "__main__":
    sys.exit(main())