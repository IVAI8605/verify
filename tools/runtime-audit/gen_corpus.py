#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""在 NAS 上生成运行时审计用的合成语料，并输出 ground_truth.json。

设计原则：
- 语料全部合成，不碰用户的真实媒体库；
- 期望结果由生成器直接写下（谁和谁应当成一组、哪些必须不入索引），
  这样 P0 断言不需要人工判断；
- 幂等：每次先清空 corpus 再重建。
"""
import json
import os
import sys
import shutil
import subprocess
import sys

# 根目录必须由调用方传入（run_audit.py 会传 config 里的 remote_root）：
# 写死个人测试路径既会在公开仓库里泄露本机布局，也容易误清真实目录。
if len(sys.argv) < 2:
    raise SystemExit("用法：gen_corpus.py <测试根目录>（会重建 <根>/corpus 与 <根>/report，勿指向真实媒体库）")
BASE = sys.argv[1]
ROOT = os.path.join(BASE, "corpus")
GT_PATH = os.path.join(BASE, "report", "ground_truth.json")


def run(cmd):
    r = subprocess.run(cmd, shell=True, capture_output=True, text=True)
    if r.returncode != 0:
        print("FFMPEG FAILED:", cmd, r.stderr[-300:], file=sys.stderr)
        raise SystemExit(1)


def w(path, data):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "wb") as f:
        f.write(data)
    return path


def p(*parts):
    return os.path.join(ROOT, *parts)


def clean():
    # v4.6.30：ROOT 来自命令行参数，rmtree 前必须确认它是「测试语料根」——
    # 传错根即永久删除且不进隔离区。仅在语料根存在时才允许删。
    if not os.path.isdir(ROOT):
        os.makedirs(ROOT)
        return
    if not os.path.basename(ROOT) == "corpus" and "--yes" not in sys.argv:
        print("拒绝删除 %s：不是标准语料根（basename 非 corpus）。"
             "确需删除请追加 --yes。" % ROOT)
        sys.exit(2)
    # 先把可能存在的不可读目录放开，再整体删
    for dirpath, dirnames, _ in os.walk(ROOT, topdown=True, onerror=lambda e: None):
        for d in dirnames:
            try:
                os.chmod(os.path.join(dirpath, d), 0o700)
            except OSError:
                pass
    shutil.rmtree(ROOT)
    os.makedirs(ROOT)


def main():
    clean()
    exact_groups = []
    no_group = []
    name_groups = []
    indexed = []
    not_indexed = []

    # 1) 精确重复：三份 1MiB 相同内容，分处三个目录
    blob = bytes((i * 7 + 11) % 251 for i in range(1024)) * 1024  # 1 MiB
    a1 = w(p("exact", "a1.bin"), blob)
    a2 = w(p("exact", "deep", "a2.bin"), blob)
    a3 = w(p("exact", "other", "a3.bin"), blob)
    exact_groups.append([a1, a2, a3])
    indexed += [a1, a2, a3]

    # 2) 小文件精确重复（200B）
    small = b"duplicate-audit-small-file\n" * 7
    s1 = w(p("exact-small", "s1.txt"), small)
    s2 = w(p("exact-small", "s2.txt"), small)
    exact_groups.append([s1, s2])
    indexed += [s1, s2]

    # 3) 同大小不同内容：绝不应成组，也不能与 exact 组撞哈希
    x = bytearray(blob)
    y = bytearray(blob)
    x[1] = (x[1] + 1) % 256
    y[0] = (y[0] + 1) % 256
    xs = w(p("same-size", "x.bin"), bytes(x))
    ys = w(p("same-size", "y.bin"), bytes(y))
    no_group.append([xs, ys])
    indexed += [xs, ys]

    # 4) 硬链接：同一 inode 两条路径（设计口径：按 dev+inode 去重，不应计浪费）
    hl1 = w(p("hardlink", "hl-a.bin"), blob[: 512 * 1024])
    hl2 = p("hardlink", "hl-b.bin")
    if os.path.exists(hl2):
        os.unlink(hl2)
    os.link(hl1, hl2)
    indexed += [hl1, hl2]

    # 5) 稀疏文件：逻辑 64MiB，实际占用极小
    sparse = p("sparse", "sparse.bin")
    os.makedirs(os.path.dirname(sparse), exist_ok=True)
    with open(sparse, "wb") as f:
        f.write(b"SPARSE" * 8)
        f.seek(64 * 1024 * 1024 - 1)
        f.write(b"\0")
    indexed.append(sparse)

    # 6) 超长文件名 / emoji / 前后空格
    long_name = ("L" * 240) + ".bin"
    l1 = w(p("longname", long_name), blob[: 300 * 1024])
    l2 = w(p("longname", "copy-" + long_name), blob[: 300 * 1024])
    exact_groups.append([l1, l2])
    indexed += [l1, l2]

    e1 = w(p("emoji", "🎬影片.bin"), blob[: 100 * 1024])
    e2 = w(p("emoji", "🎬影片-副本.bin"), blob[: 100 * 1024])
    exact_groups.append([e1, e2])
    indexed += [e1, e2]

    sp1 = w(p("spaces", " lead space .bin"), blob[: 90 * 1024])
    sp2 = w(p("spaces", " lead space - copy.bin"), blob[: 90 * 1024])
    exact_groups.append([sp1, sp2])
    indexed += [sp1, sp2]

    # 7) 同名不同内容：同名分组应成组，精确组绝不应成组
    n1 = w(p("names", "dir1", "same.txt"), b"content-one\n" * 10)
    n2 = w(p("names", "dir2", "same.txt"), b"content-two-different\n" * 10)
    name_groups.append([n1, n2])
    no_group.append([n1, n2])
    indexed += [n1, n2]

    # 8) 零字节文件：min_size=1 时入库但不应参与内容查重
    z1 = w(p("zero", "empty1.bin"), b"")
    z2 = w(p("zero", "empty2.bin"), b"")
    indexed += [z1, z2]

    # 9) 非 UTF-8 文件名（GB18030 字节，绕过 Python 的 UTF-8 编码）
    enc_dir = os.path.join(ROOT, "encoding").encode("utf-8")
    os.makedirs(enc_dir, exist_ok=True)
    enc_path = os.path.join(enc_dir, b"\xc4\xe3\xba\xc3.txt")  # “你好”
    with open(enc_path, "wb") as f:
        f.write(b"gb18030-name-content\n" * 5)
    # 原始字节名放不进 JSON；换成「接口视角」（非法字节替换为 U+FFFD）后记录，
    # 探针也在同一视角下比对，才能既纳入断言又不把编码差异误报成索引缺失。
    enc_display = enc_path.decode("utf-8", "surrogateescape").encode("utf-8", "surrogateescape").decode("utf-8", "replace")
    indexed.append(enc_display)

    # 10) 繁体名 + 扩展名与内容不符 + 临时文件
    trad = w(p("trad", "繁體名稱檔案.txt"), b"traditional-name\n")
    indexed.append(trad)
    extmis = w(p("extmis", "actually-png.txt"), b"\x89PNG\r\n\x1a\n" + b"\0" * 20)
    indexed.append(extmis)
    temp = w(p("temp", "leftover.tmp"), b"temp-file\n")
    indexed.append(temp)

    # 11) 空目录
    os.makedirs(p("empty_dir", "inner"), exist_ok=True)

    # 12) 保护目录里的重复对（可扫、不可删）
    prot1 = w(p("protect", "prot-a.bin"), blob[: 64 * 1024])
    prot2 = w(p("protect", "prot-b.bin"), blob[: 64 * 1024])
    exact_groups.append([prot1, prot2])
    indexed += [prot1, prot2]

    # 13) 深层目录
    deep = p("deepnest", *["d%d" % i for i in range(1, 11)])
    df = w(os.path.join(deep, "deep.bin"), blob[: 40 * 1024])
    indexed.append(df)
    deep_copy = w(p("deepnest", "deep-copy.bin"), blob[: 40 * 1024])
    exact_groups.append([df, deep_copy])
    indexed.append(deep_copy)

    # 14) 符号链接：普通文件链接不应入索引；目录环不应导致死循环
    os.makedirs(p("link"), exist_ok=True)
    os.symlink(a1, p("link", "to-a1.bin"))
    os.symlink("../", p("link", "loopdir"))
    not_indexed.append(p("link", "to-a1.bin"))

    # 15) 默认排除目录（@eaDir 属 health/默认 exclude 列表）
    ea = w(p("video_meta", "@eaDir", "thumb.bin"), b"metadata\n")
    not_indexed.append(ea)

    # 16) 批处理实验区：120 个 4KiB 相同文件（供 P1 批量隔离 / kill -9 用）
    lab_batch = []
    lab_blob = b"P1-BATCH-UNIT\n" * 300
    for i in range(120):
        lab_batch.append(w(p("p1lab", "batch", "b%03d.bin" % i), lab_blob))
    exact_groups.append(lab_batch)
    indexed += lab_batch

    # 17) 批处理改名实验区：120 个待改名文件（内容互不相同）
    lab_rename = []
    for i in range(120):
        lab_rename.append(w(p("p1lab", "ren", "photo %03d IMG.JPG" % i), ("unique-%03d\n" % i).encode() * 20))
    indexed += lab_rename

    # 17b) 健康检测的时长基座：3000 个互不相同的小文件。
    # 只有 282 个文件时健康检测 80ms 就结束，互斥窗口根本抓不住；加基座把窗口拉到约 1 秒，
    # 让「健康检测占槽时扫描被拒」变成可重复的断言，而不是靠 sleep 赌时序。
    for i in range(3000):
        indexed.append(w(p("bulk", "f%04d.bin" % i), ("f%04d-%s\n" % (i, "x" * (i % 5))).encode()))

    # 18) 媒体：视频 / 音频 / 图片
    media = p("media")
    os.makedirs(media, exist_ok=True)
    v1 = p("media", "v1.mp4")
    run("ffmpeg -y -hide_banner -loglevel error -f lavfi -i testsrc2=size=640x360:rate=25 "
        "-f lavfi -i sine=frequency=440:sample_rate=44100 -t 12 -c:v libx264 -preset veryfast "
        "-pix_fmt yuv420p -c:a aac -b:a 96k -shortest '%s'" % v1)
    v1c = p("media", "v1-copy.mp4")
    shutil.copyfile(v1, v1c)
    v1i = p("media", "v1-intro.mp4")  # 前 6 秒同片头
    run("ffmpeg -y -hide_banner -loglevel error -i '%s' -t 6 -c copy '%s'" % (v1, v1i))
    v2 = p("media", "v2.mp4")
    run("ffmpeg -y -hide_banner -loglevel error -f lavfi -i smptebars=size=640x360:rate=25 "
        "-f lavfi -i sine=frequency=880:sample_rate=44100 -t 12 -c:v libx264 -preset veryfast "
        "-pix_fmt yuv420p -c:a aac -b:a 96k -shortest '%s'" % v2)
    trunc = p("media", "clip-truncated.mp4")
    with open(v1, "rb") as f:
        data = f.read(100 * 1024)
    with open(trunc, "wb") as f:
        f.write(data)
    exact_groups.append([v1, v1c])
    indexed += [v1, v1c, v1i, v2, trunc]

    t1 = p("audio", "tone1.mp3")
    os.makedirs(p("audio"), exist_ok=True)
    run("ffmpeg -y -hide_banner -loglevel error -f lavfi -i sine=frequency=440:duration=30 "
        "-c:a libmp3lame -b:a 128k '%s'" % t1)
    t1c = p("audio", "tone1-copy.mp3")
    shutil.copyfile(t1, t1c)
    t2 = p("audio", "tone2.mp3")
    run("ffmpeg -y -hide_banner -loglevel error -f lavfi -i sine=frequency=660:duration=30 "
        "-c:a libmp3lame -b:a 128k '%s'" % t2)
    exact_groups.append([t1, t1c])
    indexed += [t1, t1c, t2]

    p1 = p("photo", "p1.jpg")
    os.makedirs(p("photo"), exist_ok=True)
    run("ffmpeg -y -hide_banner -loglevel error -f lavfi -i testsrc2=size=800x600 -frames:v 1 -q:v 3 '%s'" % p1)
    p1c = p("photo", "p1-copy.jpg")
    shutil.copyfile(p1, p1c)
    p1s = p("photo", "p1-small.jpg")
    run("ffmpeg -y -hide_banner -loglevel error -i '%s' -vf scale=400:300 -q:v 3 '%s'" % (p1, p1s))
    exact_groups.append([p1, p1c])
    indexed += [p1, p1c, p1s]

    # 19) 卷消失测试用的哨兵目录（P1 会整目录改名再改回）
    sentinel = w(p("p1lab", "volsentinel", "keep.bin"), b"sentinel\n")
    indexed.append(sentinel)

    gt = {
        "root": ROOT,
        "indexed": indexed,
        "not_indexed": not_indexed,
        "exact_groups": exact_groups,
        "no_group": no_group,
        "name_groups": name_groups,
        "media": {
            "video_pair": [v1, v1c],
            "intro_trio": [v1, v1c, v1i],
            "video_other": [v2],
            "audio_pair": [t1, t1c],
            "audio_other": [t2],
            "photo_pair": [p1, p1c],
            "photo_similar": p1s,
            "truncated": trunc,
        },
        "hardlink_pair": [hl1, hl2],
        "sparse": {"path": sparse, "logical": 64 * 1024 * 1024},
        "zero_files": [z1, z2],
        "encoding_file": enc_display,
        "encoding_dir": p("encoding"),
        "health": {
            "empty": [z1, z2],
            "empty_dir": [p("empty_dir", "inner")],
            "ext": [extmis],
            "traditional": [trad],
            "temp": [temp],
        },
        "protect_dir": p("protect"),
        "p1lab": {"batch": lab_batch, "rename": lab_rename, "sentinel": sentinel},
    }
    os.makedirs(os.path.dirname(GT_PATH), exist_ok=True)
    with open(GT_PATH, "w", encoding="utf-8") as f:
        json.dump(gt, f, ensure_ascii=False, indent=1)
    total = sum(len(x) for x in exact_groups)
    print("corpus ready: %d indexed, %d exact groups, gt=%s" % (len(indexed), len(exact_groups), GT_PATH))


if __name__ == "__main__":
    main()
