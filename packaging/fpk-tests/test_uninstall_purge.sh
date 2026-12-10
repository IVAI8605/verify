#!/bin/bash
# uninstall_init 的「可选删除应用数据」回归：
#   1) 未勾选（默认）→ 数据目录必须保留；
#   2) 勾选 true/1/yes/on → 删除 @appdata/verify；
#   3) TRIM_PKGVAR 路径不含 /@appdata/ → 拒绝删除（安全边界）。
set -uo pipefail
cd "$(dirname "$0")" || exit 1
SCRIPT=../fpk/cmd/uninstall_init
fail=0; pass=0
ok(){ printf '  PASS  %s\n' "$1"; pass=$((pass+1)); }
bad(){ printf '  FAIL  %s\n' "$1"; fail=$((fail+1)); }

# 造一个假的卷根：$base/vol1/@appdata/verify/{data,var}
setup(){
    base=$(mktemp -d)
    mkdir -p "$base/vol1/@appdata/verify/data" "$base/vol1/@appdata/verify/var"
    echo x > "$base/vol1/@appdata/verify/data/verify.db"
}

run(){ TRIM_PKGVAR="$1" wizard_purge_data="$2" TRIM_TEMP_LOGFILE=/dev/null bash "$SCRIPT" >/dev/null 2>&1; }

echo "[A：默认不勾选 → 保留]"
setup; run "$base/vol1/@appdata/verify/var" ""
[ -d "$base/vol1/@appdata/verify/data" ] && ok "未勾选保留数据目录" || bad "未勾选却删了数据"
run "$base/vol1/@appdata/verify/var" "false"
[ -d "$base/vol1/@appdata/verify/data" ] && ok "false 保留数据目录" || bad "false 却删了数据"
rm -rf "$base"

echo "[B：勾选 → 删除]"
for v in true 1 yes on TRUE; do
    setup; run "$base/vol1/@appdata/verify/var" "$v"
    # v4.9.1：删的是「应用数据」而不是目录本身。
    # 目录 @appdata/verify 归应用用户，父目录 @appdata 归 root，
    # 应用用户删不掉这个子目录；强行删会让飞牛判定卸载不干净（UI 报「未知错误」）。
    # 所以断言改成「内容清空」，目录本身保留是预期行为。
    if [ -z "$(ls -A "$base/vol1/@appdata/verify" 2>/dev/null)" ]; then
        ok "勾选 '$v' 已清空应用数据"
    else
        bad "勾选 '$v' 未清空（残留：$(ls -A "$base/vol1/@appdata/verify" 2>/dev/null | head -3 | tr '\n' ' ')）"
    fi
    rm -rf "$base"
done

echo "[B2：删前记账（路径+字节数+文件数）写进 TRIM_TEMP_LOGFILE]"
setup; logf="$base/ulog.txt"; echo -n > "$logf"
TRIM_PKGVAR="$base/vol1/@appdata/verify/var" wizard_purge_data=true TRIM_TEMP_LOGFILE="$logf" bash "$SCRIPT" >/dev/null 2>&1
grep -q "即将删除应用数据" "$logf" && grep -q "字节" "$logf" && ok "删前写入路径/字节数/文件数" || bad "缺删前记账（实际：$(tr '\n' ' ' < "$logf" | head -c 120)）"
rm -rf "$base"

echo "[C：路径非法 → 拒绝]"
base=$(mktemp -d); mkdir -p "$base/other/verify/data"; echo x > "$base/other/verify/data/f"
run "$base/other/verify" "true"
[ -d "$base/other/verify/data" ] && ok "非 @appdata 路径拒绝删除" || bad "非法路径被删了（越界！）"
rm -rf "$base"

echo "[D：TRIM_PKGVAR 为空 → 不崩、不删]"
run "" "true"
[ $? -eq 0 ] && ok "空 TRIM_PKGVAR 安静退出" || bad "空 TRIM_PKGVAR 异常"

printf '\nuninstall purge 回归：%d 项通过，%d 项失败\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
