#!/bin/bash
# cmd/main 回归（Minor）：
#   1) 进程启动后立刻退出（或二进制缺失）时，start 必须返回非 0，不能「写个 pid 就当成功」；
#   2) pidfile 里的 PID 被无关进程复用时，stop 不得向它发信号（用 /proc/<pid>/cmdline 判别）；
#   3) 正常路径：start → status 0 → stop → status 3，且 pidfile 被清理。
#
# 全部在临时目录里跑，用 TRIM_PKGVAR / TRIM_APPDEST 指向假安装目录，不碰真实数据。
set -uo pipefail

cd "$(dirname "$0")" || exit 1
MAIN=../fpk/cmd/main
fail=0
pass=0
ok()  { printf '  PASS  %s\n' "$1"; pass=$((pass + 1)); }
bad() { printf '  FAIL  %s\n' "$1"; fail=$((fail + 1)); }

# v4.7.0：退出兜底——测试里起的假 verify 若中途异常没被 stop 杀掉，会以
# `bash .../verify --addr :18898` 常驻，反复跑门禁会累积泄漏进程。
cleanup_procs() {
    if [ -n "${pkg:-}" ] && [ -f "$pkg/app.pid" ]; then
        _p=$(head -n 1 "$pkg/app.pid" 2>/dev/null | tr -d '[:space:]')
        if [ -n "$_p" ] && kill -0 "$_p" 2>/dev/null; then
            kill -TERM "$_p" 2>/dev/null
        fi
    fi
    if [ -n "${base:-}" ]; then rm -rf "$base" 2>/dev/null; fi
}
trap cleanup_procs EXIT

# 建一套假的安装目录：$base/{pkg,app/bin}，verify 由调用方写入。
setup_env() {
    base=$(mktemp -d)
    pkg="$base/pkg"
    app="$base/app"
    mkdir -p "$pkg" "$app/bin"
}

run_main() { TRIM_PKGVAR="$pkg" TRIM_APPDEST="$app" TRIM_SERVICE_PORT=18898 bash "$MAIN" "$@"; }

echo "[测试 A：verify 启动即退出，start 必须判失败]"
setup_env
printf '#!/bin/bash\nexit 3\n' > "$app/bin/verify"
chmod +x "$app/bin/verify"
run_main start >/dev/null 2>&1
rc=$?
if [ "$rc" -ne 0 ]; then ok "start 返回非 0（rc=$rc）"; else bad "verify 启动即退出，start 却返回 0"; fi
if [ -f "$pkg/app.pid" ]; then bad "失败后仍留下 pidfile"; else ok "失败后 pidfile 已清理"; fi
rm -rf "$base"

echo "[测试 B：verify 二进制缺失，start 必须判失败]"
setup_env
run_main start >/dev/null 2>&1
rc=$?
if [ "$rc" -ne 0 ]; then ok "start 返回非 0（rc=$rc）"; else bad "二进制缺失时 start 却返回 0"; fi
rm -rf "$base"

echo "[测试 C：正常路径 start/status/stop]"
setup_env
cat > "$app/bin/verify" <<'EOF'
#!/bin/bash
trap 'exit 0' TERM
while :; do sleep 0.2; done
EOF
chmod +x "$app/bin/verify"
run_main start >/dev/null 2>&1
rc=$?
if [ "$rc" -eq 0 ]; then ok "start 返回 0"; else bad "正常启动却返回 $rc"; fi
run_main status >/dev/null 2>&1
[ $? -eq 0 ] && ok "status 返回 0（运行中）" || bad "status 未返回 0"
run_main stop >/dev/null 2>&1
[ $? -eq 0 ] && ok "stop 返回 0" || bad "stop 未返回 0"
if [ -f "$pkg/app.pid" ]; then bad "stop 后 pidfile 未清理"; else ok "stop 后 pidfile 已清理"; fi
run_main status >/dev/null 2>&1
[ $? -eq 3 ] && ok "stop 后 status 返回 3（未运行）" || bad "stop 后 status 未返回 3"
rm -rf "$base"

echo "[测试 D：pidfile 指向无关进程时不得误杀（PID 复用保护）]"
setup_env
sleep 30 &
victim=$!
echo "$victim" > "$pkg/app.pid"
run_main stop >/dev/null 2>&1
if kill -0 "$victim" 2>/dev/null; then
    ok "无关进程 $victim 未被误杀"
else
    bad "无关进程 $victim 被误杀（PID 复用保护失效）"
fi
kill "$victim" 2>/dev/null
rm -rf "$base"

printf '\ncmd/main 回归：%d 项通过，%d 项失败\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
