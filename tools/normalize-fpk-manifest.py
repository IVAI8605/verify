#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""normalize-fpk-manifest — 把 .fpk 包内 manifest 的 CRLF 改成 LF，其余成员原样保留。

背景：Windows 版 fnpack 1.3.3 打包时会把 manifest 重写成 CRLF，哪怕源文件是 LF
（2026-12-02 实测：源 CR=0，包内 CR=18）。飞牛用 shell 解析 manifest，CRLF 会解析错
甚至装不上。签名包带 checksums 与证书指纹，不能事后改；此工具只用于未签名包。

只替换 manifest 这一个成员：用 TarInfo 原样搬运其余成员的 mode/mtime/uid/gid，
重打包后成员数量与顺序不变（不是解包再 tar，避免丢可执行位）。

用法:
    normalize-fpk-manifest <源.fpk> <目标.fpk>

退出码:
    0  正常（已改写，或本来就没有 CRLF）
    1  参数错误 / 包里没有 manifest / 读写失败
"""

import io
import sys
import tarfile


def main(argv):
    if len(argv) != 3:
        print("用法: normalize-fpk-manifest <源.fpk> <目标.fpk>", file=sys.stderr)
        return 1
    src_path, dst_path = argv[1], argv[2]
    changed = False
    seen = False
    try:
        with tarfile.open(src_path, "r:gz") as src:
            with tarfile.open(dst_path, "w:gz", format=src.format) as dst:
                for member in src.getmembers():
                    if member.isfile():
                        data = src.extractfile(member).read()
                        if member.name.lstrip("./") == "manifest":
                            seen = True
                            fixed = data.replace(b"\r\n", b"\n").replace(b"\r", b"\n")
                            if fixed != data:
                                changed = True
                                data = fixed
                                member.size = len(data)
                        dst.addfile(member, io.BytesIO(data))
                    else:
                        dst.addfile(member)
    except (OSError, tarfile.TarError) as exc:
        print("读写包失败：%s" % exc, file=sys.stderr)
        return 1
    if not seen:
        print("包里没有 manifest 成员", file=sys.stderr)
        return 1
    print("manifest 行尾：%s" % ("已改为 LF" if changed else "本来就是 LF"))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
