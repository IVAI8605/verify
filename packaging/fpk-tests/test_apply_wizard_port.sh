#!/bin/bash
# apply-wizard-port.sh 回归：
#   1) 合法端口 → 只改 port 值，其余字节不动；
#   2) 空/非数字/越界/超长 → 不动文件（保持包内默认）；
#   3) 幂等：同端口重复执行结果一致。
set -uo pipefail
cd "$(dirname "$0")" || exit 1
SCRIPT=../fpk/cmd/apply-wizard-port.sh
fail=0; pass=0
ok()  { printf '  PASS  %s\n' "$1"; pass=$((pass + 1)); }
bad() { printf '  FAIL  %s\n' "$1"; fail=$((fail + 1)); }

mkcfg() {
    cat > "$1" <<'JSON'
{
    ".url": {
        "verify.Application": {
            "port": "18898",
            "type": "url"
        }
    }
}
JSON
}
getport() { sed -nE 's/.*"port": *"([^"]*)".*/\1/p' "$1" | head -1; }

tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT

echo "[测试 A：合法端口 19999 写入]"
mkcfg "$tmp/c1"; wizard_port=19999 bash "$SCRIPT" "$tmp/c1" >/dev/null 2>&1
[ "$(getport "$tmp/c1")" = "19999" ] && ok "端口改为 19999" || bad "端口未改为 19999（实际 $(getport "$tmp/c1")）"
grep -q '"type": "url"' "$tmp/c1" && ok "其余字段未被破坏" || bad "其余字段被破坏"

echo "[测试 B：幂等]"
wizard_port=19999 bash "$SCRIPT" "$tmp/c1" >/dev/null 2>&1
[ "$(getport "$tmp/c1")" = "19999" ] && ok "重复执行结果一致" || bad "重复执行结果漂移"

echo "[测试 C：非法值不动文件]"
for v in "" "abc" "80" "70000" "123456" "18898x"; do
    mkcfg "$tmp/c2"
    wizard_port="$v" bash "$SCRIPT" "$tmp/c2" >/dev/null 2>&1
    if [ "$(getport "$tmp/c2")" = "18898" ]; then
        ok "非法值 '$v' 未改动（保持 18898）"
    else
        bad "非法值 '$v' 被写入（实际 $(getport "$tmp/c2")）"
    fi
done

echo "[测试 D：ui/config 里是未替换的 \${wizard_port} 字面量（老系统包内默认形态）]"
# 这是关键路径：老系统平台不替换 manifest/ui 里的向导变量，包内留的就是字面量，
# 脚本必须能把它换成具体端口，否则「自选端口」在老系统上根本不生效。
mkcfg "$tmp/c3"; sed -i 's/"18898"/"${wizard_port}"/' "$tmp/c3"
wizard_port=20001 bash "$SCRIPT" "$tmp/c3" >/dev/null 2>&1
[ "$(getport "$tmp/c3")" = "20001" ] && ok "字面量被替换为 20001" || bad "字面量未被替换（实际 $(getport "$tmp/c3")）"

echo "[测试 E：文件不存在不报错]"
wizard_port=19999 bash "$SCRIPT" "$tmp/nope" >/dev/null 2>&1
[ $? -eq 0 ] && ok "缺文件时安静退出 0" || bad "缺文件时非零退出"

printf '\napply-wizard-port 回归：%d 项通过，%d 项失败\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
