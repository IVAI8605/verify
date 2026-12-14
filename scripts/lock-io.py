#!/usr/bin/env python3
"""门禁：持锁期间不得做慢操作（网络 / 磁盘 / 外部进程 / 睡眠）。

缺陷类别（2026-12-14 自检）：锁内做 I/O 会把并发请求串行阻塞。
当天两处实例：
  1) 授权清单查询把宿主 API 调用放在 discoverMu 锁内 —— 缓存一过期，状态栏、
     目录树、概览、每次路径校验全排在锁后面等网络超时；
  2) 转码编码器探测在 tq.mu 锁内跑 ffmpeg（最长 45 秒）—— 探测期间转码进度不更新。
判据：Lock()/RLock() 到对应 Unlock() 之间（defer 解锁则到函数结束）出现慢操作即违规。

用法：
  python3 scripts/lock-io.py            # 门禁模式，有违规退出码 1
  python3 scripts/lock-io.py --list     # 只打印，不判失败
"""
import os
import re
import sys

SLOW = [
    (r'querySharedAccessibleFolders\s*\(', '查询宿主 API'),
    (r'http\.(Client|Get|Head|Post|Do|NewRequest|DefaultClient)', 'HTTP 调用'),
    (r'\.Do\s*\(', '发起 HTTP 请求'),
    (r'net\.Dial', '建立网络连接'),
    (r'time\.Sleep\s*\(', '睡眠'),
    (r'os\.ReadFile\s*\(', '读文件'),
    (r'os\.WriteFile\s*\(', '写文件'),
    (r'os\.Stat\s*\(', 'stat 文件'),
    (r'os\.Open\s*\(', '打开文件'),
    (r'exec\.Command', '起外部进程'),
    # 已知的「会跑 ffmpeg / 遍历磁盘」的封装：挪进锁里等于把慢操作搬进临界区
    (r'\.detectGPU\s*\(', '显卡探测（内部跑 ffmpeg）'),
    (r'\.probeTranscodeEncoder\s*\(', '编码器探测（内部跑 ffmpeg）'),
    (r'\.probeDecodeBackend\s*\(', '解码后端探测（内部跑 ffmpeg）'),
    (r'\bdoRefreshAuthorized\s*\(', '授权清单刷新（内部查宿主 API）'),
    (r'\.refreshAuthorized\s*\(', '授权清单后台刷新'),
]

# 白名单：确认过「有界且必要」的少数几处。每项都要写理由，新增必须说明为什么不能挪出锁。
ALLOW = {
    ('internal/fsbrowse/discover.go', 'refreshMu'):
        'refreshMu 是「单飞」闸门，不是数据锁：它只在冷启动时让并发请求共用一次查询，'
        '持锁等 I/O 正是它的用途；真正的数据字段由 discoverMu 保护，那里必须锁外查询',
    ('internal/video/video.go', 'probeMu'):
        'DetectHW 就是用 ffmpeg 探测显卡；整体上限 5 秒，只在启动/设置页保存时跑，'
        '且探测结果本身就是被保护的字段（未做快照，挪出锁需重构 detectGPU）',
}


def strip_code(line: str) -> str:
    """去掉行内字符串与注释，避免把日志文案里的 http. 之类算进去。"""
    line = re.sub(r'//.*$', '', line)
    line = re.sub(r'"(\\.|[^"\\])*"', '""', line)
    line = re.sub(r'`[^`]*`', '``', line)
    return line


def function_end(lines, start):
    """从 start 所在函数的「func 行」开始数大括号，返回函数结束行。

    不能从 Lock 那一行开始数：Lock 常在 if/for 里，遇到第一个右侧大括号
    就会误判成函数结束（实测漏报：锁内调用就在那之后）。
    """
    head = start
    while head > 0 and not re.match(r'^func', lines[head]):
        head -= 1
    depth = 0
    seen = False
    for i in range(head, len(lines)):
        code = strip_code(lines[i])
        depth += code.count('{') - code.count('}')
        if '{' in code:
            seen = True
        if seen and depth <= 0:
            return i
    return len(lines) - 1


def scan(path):
    """按「锁的实际生命周期」划定临界区，再查慢调用。

    规则（实测踩过三种误判后定下来的）：
      * 锁所在行的嵌套深度记为 d；
      * 同一深度上出现 Unlock → 临界区结束；
      * 更深层的 Unlock（if 分支里提前解锁）忽略——它不保证所有路径都放锁，
        忽略才会保守（宁多报不漏报）；
      * `defer X.Unlock()` 视为「函数结束才放锁」→ 临界区到函数末尾。
    """
    lines = open(path, encoding='utf-8').read().split('\n')
    hits = []
    for i, raw in enumerate(lines):
        code = strip_code(raw)
        m = re.search(r'([A-Za-z_]\w*)\s*\.\s*(R?Lock)\(\)', code)
        if not m or 'defer' in code:
            continue
        name = m.group(1)
        lock_depth = 0
        for k in range(0, i + 1):
            ck = strip_code(lines[k])
            lock_depth += ck.count('{') - ck.count('}')
        lock_depth -= 0  # 锁所在行本身通常不含大括号

        end = function_end(lines, i)
        depth = lock_depth
        deferred = False
        for j in range(i + 1, len(lines)):
            cj = strip_code(lines[j])
            depth += cj.count('{') - cj.count('}')
            if re.search(r'%s\s*\.\s*R?Unlock\(\)' % re.escape(name), cj):
                if 'defer' in cj:
                    deferred = True  # 函数结束才放锁，继续扫
                elif depth <= lock_depth:
                    end = j
                    break
        if deferred:
            end = function_end(lines, i)

        for j in range(i + 1, end):
            cj = strip_code(lines[j])
            for pat, why in SLOW:
                if re.search(pat, cj):
                    hits.append((path, i + 1, name, why, raw.strip()[:80]))
                    break
    return hits


def main():
    files = []
    for root in ('internal', 'cmd'):
        for dp, _, fns in os.walk(root):
            for fn in fns:
                if fn.endswith('.go') and not fn.endswith('_test.go'):
                    files.append(os.path.join(dp, fn))

    bad, allowed = [], []
    for f in sorted(files):
        for path, lock_line, var, why, snippet in scan(f):
            if (path, var) in ALLOW:
                allowed.append((path, lock_line, var))
            else:
                bad.append((path, lock_line, var, why, snippet))

    for path, line, var in allowed:
        print('  放行  %s:%d（%s）— %s' % (path, line, var, ALLOW[(path, var)]))
    for path, line, var, why, snippet in bad:
        print('  违规  %s:%d 持 %s 期间%s：%s' % (path, line, var, why, snippet))
    print('--- 锁内慢操作：违规 %d 处，放行 %d 处' % (len(bad), len(allowed)))
    if bad and '--list' not in sys.argv:
        return 1
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
