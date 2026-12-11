#!/usr/bin/env python3
# Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
# SPDX-License-Identifier: MIT
"""代码体量门禁（C75）：单文件与单函数不得继续变大。

为什么需要：单文件 2700 行、单函数 436 行时，改动的"影响面"无法靠阅读判断，
维护成本随体量超线性上升（见 docs/2026-12-11_代码精简与可维护性评估.md）。

规则（只降不升）：
  - 文件 > FILE_FAIL 行、函数 > FUNC_FAIL 行 → 必须在基线清单里，且不得超过基线值
  - 基线内条目变小直接通过；想清理基线用 --update-baseline 重写
  - 超过 WARN 阈值只提示，不阻断（避免噪音）

用法：
  python3 scripts/check-size.py                    # 检查（CI / quick-check 调用）
  python3 scripts/check-size.py --update-baseline  # 重写基线（拆分完成后执行）
"""

import argparse
import os
import subprocess
import sys

FILE_WARN, FILE_FAIL = 1200, 2000
FUNC_WARN, FUNC_FAIL = 200, 300
BASELINE = os.path.join("scripts", "size-baseline.txt")


def repo_go_files():
    out = subprocess.run(["git", "ls-files", "*.go"], capture_output=True, text=True)
    if out.returncode != 0:
        print("读取 git 文件清单失败：" + out.stderr.strip())
        sys.exit(2)
    return [f for f in out.stdout.split() if f and not f.endswith("_test.go")]


def func_name(sig):
    """从 func 声明里取函数名（含方法接收者时取方法名）。"""
    rest = sig[len("func "):]
    if rest.startswith("("):
        close = rest.find(")")
        rest = rest[close + 1:].lstrip()
    name = rest.split("(", 1)[0].strip()
    return name


def scan_funcs(path):
    """粗解析函数体行数：按大括号深度回零判定函数结束。"""
    try:
        lines = open(path, encoding="utf-8", errors="ignore").read().splitlines()
    except OSError:
        return []
    out = []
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
                out.append((i - start + 1, func_name(cur), path))
                cur = None
    return out


def load_baseline():
    files, funcs = {}, {}
    if not os.path.exists(BASELINE):
        return files, funcs
    for raw in open(BASELINE, encoding="utf-8"):
        raw = raw.strip()
        if not raw or raw.startswith("#"):
            continue
        parts = raw.split("\t")
        if len(parts) != 3:
            continue
        kind, key, val = parts
        try:
            n = int(val)
        except ValueError:
            continue
        if kind == "file":
            files[key] = n
        elif kind == "func":
            funcs[key] = n
    return files, funcs


def write_baseline(file_items, func_items):
    os.makedirs(os.path.dirname(BASELINE), exist_ok=True)
    with open(BASELINE, "w", encoding="utf-8") as f:
        f.write("# 体量基线（只降不升）。拆分/精简后跑 python3 scripts/check-size.py --update-baseline 重写。\n")
        f.write("# 格式：kind<TAB>key<TAB>行数\n")
        for path, n in sorted(file_items.items()):
            f.write("file\t%s\t%d\n" % (path, n))
        for key, n in sorted(func_items.items()):
            f.write("func\t%s\t%d\n" % (key, n))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--update-baseline", action="store_true")
    args = ap.parse_args()

    files = repo_go_files()
    file_lines = {}
    func_items = []
    for p in files:
        try:
            n = sum(1 for _ in open(p, encoding="utf-8", errors="ignore"))
        except OSError:
            continue
        file_lines[p] = n
        func_items.extend(scan_funcs(p))

    big_files = {p: n for p, n in file_lines.items() if n > FILE_FAIL}
    big_funcs = {f"{p}:{name}": n for n, name, p in func_items if n > FUNC_FAIL}

    if args.update_baseline:
        write_baseline(big_files, big_funcs)
        print("体量基线已重写：文件 %d 条、函数 %d 条 → %s" % (len(big_files), len(big_funcs), BASELINE))
        return 0

    base_files, base_funcs = load_baseline()
    fails, warns = [], []

    for p, n in sorted(big_files.items(), key=lambda kv: -kv[1]):
        if p not in base_files:
            fails.append("新增超大文件 %s（%d 行 > %d），请先拆文件" % (p, n, FILE_FAIL))
        elif n > base_files[p]:
            fails.append("%s 变大了：%d → %d 行（基线 %d，只允许下降）" % (p, base_files[p], n, base_files[p]))

    for key, n in sorted(big_funcs.items(), key=lambda kv: -kv[1]):
        if key not in base_funcs:
            fails.append("新增超大函数 %s（%d 行 > %d），请先拆函数" % (key, n, FUNC_FAIL))
        elif n > base_funcs[key]:
            fails.append("%s 变大了：%d → %d 行（基线 %d，只允许下降）" % (key, base_funcs[key], n, base_funcs[key]))

    warn_files = [p for p, n in file_lines.items() if FILE_WARN < n <= FILE_FAIL]
    warn_funcs = [k for k, n in ((f"{p}:{name}", n) for n, name, p in func_items) if FUNC_WARN < n <= FUNC_FAIL]

    if fails:
        print("体量门禁 FAIL：")
        for f in fails[:12]:
            print("  - " + f)
        print("提示：拆文件/拆函数后跑 --update-baseline 重写基线；新增代码不要继续堆进大文件。")
        return 1

    print("体量门禁 PASS：超大文件 %d 个、超大函数 %d 个，均在基线内且未增长"
          % (len(big_files), len(big_funcs)))
    if warn_files:
        print("  提示：%d 个文件超过 %d 行（未阻断）：%s" % (len(warn_files), FILE_WARN, ", ".join(sorted(warn_files)[:5])))
    if warn_funcs:
        print("  提示：%d 个函数超过 %d 行（未阻断）" % (len(warn_funcs), FUNC_WARN))
    return 0


if __name__ == "__main__":
    sys.exit(main())