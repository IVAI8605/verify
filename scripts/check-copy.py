#!/usr/bin/env python3
"""门禁 G70：界面文案规范。

缺陷类别（2026-12-14 文案专项审查）：
  1) 内部术语泄漏给用户（受管卷 / 扫描根 / 子树 / trimacl）；
  2) 文案里带内部版本号（「记录从 v3.7.0 起保存」），对用户无意义且会过期；
  3) 同一件事两种说法（密码长度「8 位」vs「8 个字符」）；
  4) 术语表承诺不实（说「只用四个说法」，实际界面大量混用）；
  5) 提示语数目与实际不符（「已添加 N 个」里的 N 是总数）。
判据：扫 UI 源码里的中文文案字面量（跳过注释），命中禁用词/模式即失败。
"""
import os
import re
import sys

UI_DIR = 'internal/web/ui'
FILES = ['helper.js', 'api.js', 'api-files.js', 'settings.js', 'view.js', 'modal.js', 'onboarding.js', 'app.js']

# (规则名, 正则, 说明)
BANNED = [
    ('内部术语·受管卷', r'受管卷', '用户不懂「受管卷」，改「存储卷」'),
    ('内部术语·扫描根', r'扫描根(?!目录)', '统一「扫描目录」'),
    ('内部术语·子树', r'授权目录子树|目录子树', '改「被授权的文件夹及其子文件夹」'),
    ('内部术语·trimacl/fs', r'trimacl|\b/s?fs 探测', '内部实现细节不上界面'),
    ('内部版本号', r'记录从 v\d|从 v\d+\.\d+\.\d+ 起', '文案不要写内部版本号'),
    ('口径不一致·密码长度', r'至少 8 位(?!个)', '统一「8 个字符」'),
    ('旧称·垃圾箱', r'垃圾箱', '旧称统一叫「隔离区」'),
    ('数目语义', r'已添加 \$\{[^}]*length\} 个', '「已添加」应写总数或新增数，别含糊'),
]

STR = re.compile(r"""(['"`])((?:\\.|(?!\1).)*?)\1""", re.S)
CN = re.compile(r'[\u4e00-\u9fff]')


def strip_comments(src):
    out, i, n = [], 0, len(src)
    while i < n:
        c = src[i]
        if c == '/' and i + 1 < n and src[i + 1] == '/':
            j = src.find('\n', i)
            i = n if j < 0 else j
        elif c == '/' and i + 1 < n and src[i + 1] == '*':
            j = src.find('*/', i + 2)
            i = n if j < 0 else j + 2
        else:
            out.append(c)
            i += 1
    return ''.join(out)


def main():
    bad = []
    for name in FILES:
        path = os.path.join(UI_DIR, name)
        if not os.path.exists(path):
            continue
        src = strip_comments(open(path, encoding='utf-8').read())
        for m in STR.finditer(src):
            text = re.sub(r'\$\{[^}]*\}', '', m.group(2))
            if not CN.search(text):
                continue
            line = src[:m.start()].count('\n') + 1
            for rule, pat, why in BANNED:
                if re.search(pat, text):
                    bad.append((name, line, rule, why, text.strip()[:60]))
                    break

    # 术语表必须解释「扫描目录 = 文件夹」，否则用户永远分不清两个词
    modal = open(os.path.join(UI_DIR, 'modal.js'), encoding='utf-8').read()
    if not re.search(r'文件夹\s*=\s*目录|目录\s*=\s*文件夹', modal):
        bad.append(('modal.js', 0, '术语表缺对照', '术语表要写清「扫描目录 = 文件夹」', ''))

    for name, line, rule, why, txt in bad:
        print(f'  违规  {name}:{line} {rule} — {why}｜{txt}')
    print(f'--- 文案规范：违规 {len(bad)} 处')
    return 1 if bad else 0


if __name__ == '__main__':
    raise SystemExit(main())
