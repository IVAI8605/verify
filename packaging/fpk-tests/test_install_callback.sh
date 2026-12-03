#!/bin/bash
# install_callback 回归（I3）：
#   1) update-grub 退出码非 0 时，回调必须判失败：日志含「失败」、不含「生效」、退出码非 0；
#   2) 已有 GRUB_CMDLINE_LINUX_DEFAULT 行（非标准双引号格式）时，兜底改写后文件里
#      仍只有一条该变量，且保留原有 quiet/console 等参数并追加 i915.enable_guc=3。
#
# 做法：用环境变量把 i915 / 渲染节点 / grub 文件指向临时目录，再用一个假 update-grub 控制退出码，
# 从而在不碰真实 /etc/default/grub 与不改动生产逻辑的前提下跑回调。
set -uo pipefail

cd "$(dirname "$0")" || exit 1
CB=../fpk/cmd/install_callback
fail=0
pass=0
ok()  { printf '  PASS  %s\n' "$1"; pass=$((pass + 1)); }
bad() { printf '  FAIL  %s\n' "$1"; fail=$((fail + 1)); }

# 构造一套假的运行环境；导出到当前 shell，供回调读取。
setup_env() {
    base=$(mktemp -d)
    TRIM_PKGVAR="$base/pkg"
    TRIM_TEMP_LOGFILE="$base/temp.log"
    mkdir -p "$TRIM_PKGVAR" "$base/i915" "$base/dri" "$base/bin"
    : > "$base/dri/renderD128"      # 假渲染节点
    printf '0' > "$base/guc"        # enable_guc 当前值 0（非 3，才会继续写 grub）
    GRUB_FILE="$base/grub"
    I915_MODULE_DIR="$base/i915"
    DRI_DIR="$base/dri"
    I915_GUC_PARAM="$base/guc"
    wizard_enable_guc=true
    : > "$TRIM_TEMP_LOGFILE"
    export TRIM_PKGVAR TRIM_TEMP_LOGFILE I915_MODULE_DIR DRI_DIR I915_GUC_PARAM GRUB_FILE wizard_enable_guc
}

# 放一个假的 update-grub，退出码由参数决定。
make_fake_update_grub() {
    local rc="$1"
    cat > "$base/bin/update-grub" <<EOF
#!/bin/bash
exit $rc
EOF
    chmod +x "$base/bin/update-grub"
}

echo "[测试 A：update-grub 返回 1 必须判失败]"
setup_env
printf 'GRUB_CMDLINE_LINUX_DEFAULT="quiet splash"\n' > "$GRUB_FILE"
make_fake_update_grub 1
PATH="$base/bin:$PATH" bash "$CB"
rc=$?
log=$(cat "$TRIM_PKGVAR/info.log" 2>/dev/null)
if [ "$rc" -ne 0 ]; then ok "回调返回非 0（rc=$rc）"; else bad "update-grub 返回 1，回调却返回 0"; fi
if printf '%s' "$log" | grep -q '失败'; then ok "日志含「失败」"; else bad "日志未记录「失败」：$log"; fi
if printf '%s' "$log" | grep -q '生效'; then bad "日志错误地出现「生效」：$log"; else ok "日志不含「生效」"; fi
rm -rf "$base"

echo "[测试 B：已有 DEFAULT 行（单引号）避免重复变量]"
setup_env
printf "GRUB_TIMEOUT=5\nGRUB_CMDLINE_LINUX_DEFAULT='quiet console'\n" > "$GRUB_FILE"
make_fake_update_grub 0
PATH="$base/bin:$PATH" bash "$CB"
rc=$?
cnt=$(grep -c '^GRUB_CMDLINE_LINUX_DEFAULT=' "$GRUB_FILE")
line=$(grep '^GRUB_CMDLINE_LINUX_DEFAULT=' "$GRUB_FILE")
log=$(cat "$TRIM_PKGVAR/info.log" 2>/dev/null)
if [ "$rc" -eq 0 ]; then ok "正常路径退出 0"; else bad "正常路径应退出 0，实际 $rc（日志：$log）"; fi
if [ "$cnt" -eq 1 ]; then ok "文件里只有一条 GRUB_CMDLINE_LINUX_DEFAULT"; else bad "文件里有 $cnt 条 GRUB_CMDLINE_LINUX_DEFAULT（同名变量重复）"; fi
if printf '%s' "$line" | grep -q 'quiet console' && printf '%s' "$line" | grep -q 'i915.enable_guc=3'; then
    ok "保留原参数并追加 i915.enable_guc=3：$line"
else
    bad "改写后丢失原参数或未追加 i915：$line"
fi
if printf '%s' "$log" | grep -q '生效'; then ok "成功时日志含「生效」"; else bad "成功时日志未出现「生效」：$log"; fi
rm -rf "$base"

echo "[测试 C：已有 DEFAULT 行（无引号单值）必须改写成带引号的合法 shell]"
setup_env
printf 'GRUB_CMDLINE_LINUX_DEFAULT=quiet\n' > "$GRUB_FILE"
make_fake_update_grub 0
PATH="$base/bin:$PATH" bash "$CB"
rc=$?
cnt=$(grep -c '^GRUB_CMDLINE_LINUX_DEFAULT=' "$GRUB_FILE")
line=$(grep '^GRUB_CMDLINE_LINUX_DEFAULT=' "$GRUB_FILE")
if [ "$rc" -eq 0 ]; then ok "正常路径退出 0"; else bad "正常路径应退出 0，实际 $rc"; fi
if [ "$cnt" -eq 1 ]; then ok "文件里只有一条 GRUB_CMDLINE_LINUX_DEFAULT"; else bad "文件里有 $cnt 条 GRUB_CMDLINE_LINUX_DEFAULT"; fi
# I3 核心：旧实现直接追加成 `GRUB_CMDLINE_LINUX_DEFAULT=quiet i915.enable_guc=3`（无引号），
# source 时 bash 把 i915.enable_guc=3 当命令执行 → 变量变空、用户原参数全废。
# 必须产出 bash -n 能解析的行，且 source 后变量同时含原参数与 i915.enable_guc=3。
if bash -n "$GRUB_FILE" 2>/dev/null; then ok "改写后 grub 文件 bash -n 通过"; else bad "改写后 grub 文件语法非法：$line"; fi
sourced=$( ( . "$GRUB_FILE" >/dev/null 2>&1; printf "%s" "${GRUB_CMDLINE_LINUX_DEFAULT:-}" ) )
if printf '%s' "$sourced" | grep -q 'quiet' && printf '%s' "$sourced" | grep -q 'i915.enable_guc=3'; then
    ok "source 后变量同时含 quiet 与 i915.enable_guc=3：$sourced"
else
    bad "source 后变量丢了原参数或 i915（当前值「$sourced」，文件行：$line）"
fi
# 幂等：再跑一次不能产生第二行、也不能把参数弄乱。
PATH="$base/bin:$PATH" bash "$CB"
rc2=$?
cnt2=$(grep -c '^GRUB_CMDLINE_LINUX_DEFAULT=' "$GRUB_FILE")
sourced2=$( ( . "$GRUB_FILE" >/dev/null 2>&1; printf "%s" "${GRUB_CMDLINE_LINUX_DEFAULT:-}" ) )
if [ "$rc2" -eq 0 ] && [ "$cnt2" -eq 1 ]; then ok "幂等：再跑一次仍只有一条 GRUB_CMDLINE_LINUX_DEFAULT"; else bad "幂等失败：rc=$rc2 条数=$cnt2"; fi
if printf '%s' "$sourced2" | grep -q 'quiet' && printf '%s' "$sourced2" | grep -q 'i915.enable_guc=3'; then
    ok "幂等：source 后变量仍含原参数与 i915.enable_guc=3：$sourced2"
else
    bad "幂等后变量丢失参数：$sourced2"
fi
rm -rf "$base"

printf '\ninstall_callback 回归：%d 项通过，%d 项失败\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
