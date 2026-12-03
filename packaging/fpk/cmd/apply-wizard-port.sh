#!/bin/bash
# v4.7.0：按安装向导收集的端口重写 ui/config 的 port 字段。
#
# 背景：manifest.service_port 的 ${wizard_port} 平台替换需要 fnOS >= 1.2.1200，
# 而本应用 os_min_version=1.2.1000——老系统上平台不替换，ui/config 里会留着
# ${wizard_port} 字面量。故 manifest 保持固定 18898 兜底，由本脚本在安装/升级时
# 把向导实际收集的端口（$wizard_port，通用向导能力、无版本限制）写进 ui/config。
# 1.2.1200+ 上平台已替换时本脚本幂等（值相同）。
#
# 用法：apply-wizard-port.sh <ui-config 路径>。wizard_port 为空/非法时不动文件
# （保持包内默认 18898）。
set -u

UI_CFG="$1"
WIZARD_PORT="${wizard_port:-}"

[ -n "${UI_CFG:-}" ] || exit 0
[ -f "$UI_CFG" ] || exit 0
case "$WIZARD_PORT" in
    ''|*[!0-9]*) exit 0 ;;
esac
if [ "${#WIZARD_PORT}" -gt 5 ]; then
    exit 0
fi
if [ "$WIZARD_PORT" -lt 1024 ] || [ "$WIZARD_PORT" -gt 65535 ] 2>/dev/null; then
    exit 0
fi

# 只替换 "port": "…" 里的值，其余字节不动（jq 不一定有，用 sed 精确替换）。
# 必须同时处理两种形态：包内默认是 ${wizard_port} 字面量（老系统平台不替换，
# 留的就是这个字符串），重装/升级时也可能已是具体数字。
# 用 awk 按字段替换，避免 sed 里 ${...} 与 / 的转义地狱。
tmp="$(mktemp)"
awk -v p="$WIZARD_PORT" '
    /"port"[ \t]*:/ {
        sub(/"port"[ \t]*:[ \t]*"[^"]*"/, "\"port\": \"" p "\"")
    }
    { print }
' "$UI_CFG" > "$tmp" && mv -f "$tmp" "$UI_CFG"
echo "$(date '+%Y-%m-%d %H:%M:%S') - 按向导端口重写 ui/config：${WIZARD_PORT}" >> "${TRIM_PKGVAR:-/tmp}/info.log" 2>/dev/null
exit 0
