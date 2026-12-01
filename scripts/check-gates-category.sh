#!/usr/bin/env bash
# 按类别门禁（Category Gates）
#
# 设计依据：docs/开发门禁-按类别.md。
# 核心思想（借鉴通传的质量评估）：开放式「找 bug」是启发式抽样、长尾无穷；
# 能收敛的是把「已发现的缺陷类别」固化成可自动判定的门禁 + 回归测试，让同类缺陷
# 不再复现，指标只降不升。
#
# 本脚本只做「读代码就能判定」的类别检查，需要联网/真机/产品判断的不在此范围。
# 任何一条 FAIL 都以非 0 退出，CI / quick-check 直接卡住。
#
# 用法：
#   bash scripts/check-gates-category.sh                  # 跑全部门禁
#   bash scripts/check-gates-category.sh --update-baseline # 更新指标基线（只降不升时一般不需要）
set -uo pipefail

cd "$(dirname "$0")/.." || exit 1

# 保证 Go 构建缓存/TMPDIR 落在本机大盘（AI/_tool），绝不落到 32G 系统盘 /tmp。
# DSH 会话已由 BASH_ENV 加载 env.sh；此处兜底「裸 shell / 直接调用」的情况。CI 由 setup-go 设 GOCACHE，不受影响。
if [ -z "${GOCACHE:-}" ]; then
	for _e in "${AI_TOOL:+$AI_TOOL/env.sh}" "$(pwd)/../_tool/env.sh" "$(pwd)/../../_tool/env.sh"; do
		if [ -n "$_e" ] && [ -f "$_e" ]; then . "$_e"; break; fi
	done
	unset _e
fi

BUILD="${BUILD:-internal/web}"
BASELINE=scripts/gate-baseline.env
UPDATE=0
[ "${1:-}" = "--update-baseline" ] && UPDATE=1

fail=0
pass=0
ok()   { printf '  PASS  %s\n' "$1"; pass=$((pass + 1)); }
bad()  { printf '  FAIL  %s\n' "$1"; fail=$((fail + 1)); }
skip() { printf '  SKIP  %s\n' "$1"; }

# 读基线值：KEY=数字
baseline_of() {
	[ -f "$BASELINE" ] || { echo ""; return; }
	awk -F= -v k="$1" '$1==k{print $2; exit}' "$BASELINE"
}
write_baseline() {
	if [ "$UPDATE" -eq 1 ]; then
		printf '# 按类别门禁基线（只降不升）。用 bash scripts/check-gates-category.sh --update-baseline 更新。\n' >"$BASELINE"
		printf 'GO_SWALLOW_DISCARDS=%s\n' "$1" >>"$BASELINE"
		printf 'JS_EMPTY_CATCH=%s\n' "$2" >>"$BASELINE"
		printf '  INFO  已更新基线：GO_SWALLOW_DISCARDS=%s JS_EMPTY_CATCH=%s\n' "$1" "$2"
	fi
}

printf '[类别门禁 G1 契约·响应体具名 struct]\n'
# v4.0.0 规则：writeJSON 的第三个参数（响应体）必须是具名 struct，
# 不能直接塞 map[...] / []byte / []T 字面量——否则字段名只有字面量知道，编译器查不出来。
# 只匹配「第三个参数以 map[ 或 [ 开头」，字段内部的 map 不算。
g1=$(grep -rnE "writeJSON\([^,]+,[^,]+,[[:space:]]*(map\[|\[\])" "$BUILD" --include='*.go' 2>/dev/null | grep -v '_test.go' || true)
if [ -z "$g1" ]; then
	ok "writeJSON 响应体全部为具名 struct"
else
	bad "有 writeJSON 直接用 map/切片字面量当响应体（应改为 contracts*.go 里的具名 struct）："
	printf '%s\n' "$g1" | head -10
fi

printf '[类别门禁 G2 契约·解码错误文案统一]\n'
# 请求体解码错误必须走 friendlyDecodeError(err)（字段级「字段 'x' 类型不对，期望 布尔值」）。
# 禁止沿用笼统文案——它会让 AGENTS.md 接口契约表的精确文案变成空话。
# 历史：v4.6.0 终审发现 /api/health/rename 与 /api/health/trash 仍用笼统文案，与文档不符；
# 2026-12-01 又发现「请求格式错误」「请求体格式错误」两种变体混入（search/selection、video_tags）。
# M10：匹配前先剔除 Go 注释（整行 // 与行尾 //），注释里出现这些词不算违规——避免为了
#   躲门禁去改写正常注释（folder_rename.go 曾被迫改注释文案）。/* */ 块注释暂不处理。
# 确属正当（如 friendlyDecodeError 自身兜底）的代码命中，行尾加 `// allow-generic-decode: 原因` 放行。
g2=$(grep -rnE '请求体解析失败|请求格式错误|请求体格式错误|解析请求失败' internal --include='*.go' 2>/dev/null \
	| grep -v '_test.go' \
	| awk '{ line=$0; sub(/\/\/.*/, "", line); if (line ~ /请求体解析失败|请求格式错误|请求体格式错误|解析请求失败/) print $0 }' \
	| grep -v 'allow-generic-decode' || true)
if [ -z "$g2" ]; then
	ok "所有请求体解码错误统一用 friendlyDecodeError"
else
	bad "仍有解码错误用笼统文案（改用 friendlyDecodeError(err)，或加 // allow-generic-decode 说明）："
	printf '%s\n' "$g2" | head -10
fi

printf '[类别门禁 G3 吞错·Go 丢弃返回值指标（只降不升）]\n'
# `_ = expr` 会静默丢弃错误/返回值。历史上「吞错」「错误当成功」是最反复的一类。
# 不逐条判定（许多 `_ =` 是刻意的，如 `_ = st.Close()`），改为数字基线：只降不升。
# 需要新增一个合理 `_ =` 时，跑 --update-baseline 更新并在提交说明里写原因。
go_swallow=$(grep -rn '_ = ' internal --include='*.go' 2>/dev/null | grep -v '_test.go' | wc -l | tr -d ' ')
go_base=$(baseline_of GO_SWALLOW_DISCARDS)
if [ -z "$go_base" ]; then
	skip "未找到 G3 基线（先跑 --update-baseline）；当前 GO_SWALLOW_DISCARDS=$go_swallow"
elif [ "$go_swallow" -le "$go_base" ]; then
	ok "Go 丢弃返回值 $go_swallow ≤ 基线 $go_base"
else
	bad "Go 丢弃返回值由 $go_base 升到 $go_swallow（只降不升；确属必要的请 --update-baseline 并说明）"
fi

printf '[类别门禁 G4 吞错·JS 空 catch 指标（只降不升）]\n'
# 空 catch / .catch(()=>{}) 等于把前端错误吞掉；历史同类缺陷会造成「界面无反应/假成功」。
js_catch=$(grep -rE "catch[[:space:]]*\([^)]*\)[[:space:]]*\{[[:space:]]*\}|\.catch\([[:space:]]*\([[:space:]]*\)[[:space:]]*=>[[:space:]]*\{[[:space:]]*\}[[:space:]]*\)" "$BUILD"/ui/*.js 2>/dev/null | wc -l | tr -d ' ')
js_base=$(baseline_of JS_EMPTY_CATCH)
if [ -z "$js_base" ]; then
	skip "未找到 G4 基线（先跑 --update-baseline）；当前 JS_EMPTY_CATCH=$js_catch"
elif [ "$js_catch" -le "$js_base" ]; then
	ok "JS 空 catch $js_catch ≤ 基线 $js_base"
else
	bad "JS 空 catch 由 $js_base 升到 $js_catch（只降不升；确属必要的请 --update-baseline 并说明）"
fi

write_baseline "$go_swallow" "$js_catch"

printf '[类别门禁 G5 配置·状态视图覆盖全部字段]\n'
# 新增 Config 字段却忘了在 /api/status 的 config view 里下发 → 设置页回显为空、保存回环断。
# 历史：v4.6.0 的 HardlinkPolicy 漏进 config view 直接让既有测试变红。
# internal/web 依赖 syscall.Stat_t，只能在 linux 上编译并执行；在 Windows/macOS 上
# 交叉编译出的测试二进制无法 fork（报「not a valid Win32 application」），
# 旧写法会让 G5 在所有非 linux 主机上必然 FAIL，把 quick-check 整体卡红（2026-12-01 实测）。
# 与 quick-check「Linux-only 包交 CI」的口径一致：非 linux 主机明确 SKIP，不伪装成失败。
if ! command -v go >/dev/null 2>&1; then
	skip "未找到 go，配置字段覆盖未检查"
elif [ "$(go env GOOS 2>/dev/null)" != "linux" ]; then
	skip "本机 GOOS=$(go env GOOS 2>/dev/null)，无法执行 linux 测试二进制；G5 交 CI（ubuntu）"
elif out=$(go test ./internal/web -run '^TestStatusConfigViewCoversConfig$' -count=1 2>&1); then
	ok "Config 每个字段都在 /api/status config view 中（TestStatusConfigViewCoversConfig）"
else
	bad "配置字段未全部暴露到 /api/status config view："
	printf '%s\n' "$out" | tail -10
fi

printf '[类别门禁 G6 并发·数据竞争]\n'
# 长任务/并发读写竞态交给 CI 的 go test -race 覆盖（本机未装 race 依赖时不重复跑，避免拖慢 quick-check）。
skip "数据竞争由 CI 的 go test -race 覆盖（本地 quick-check 不重复跑）"

printf '[类别门禁 G7 版本·五处一致]\n'
v_server=$(sed -n 's/^const Version = "\([0-9][0-9.]*\)".*/\1/p' internal/web/server.go | head -1)
v_manifest=$(sed -n 's/^version=//p' packaging/fpk/manifest | head -1)
v_index=$(sed -n 's/.*id="ver">v\([0-9][0-9.]*\)<.*/\1/p' internal/web/ui/index.html | head -1)
v_readme=$(sed -n 's/.*当前版本 \*\*v\([0-9][0-9.]*\)\*\*.*/\1/p' README.md | head -1)
v_changelog=$(awk '/^## v[0-9]/{gsub(/^## v/,"");gsub(/（.*/,"");gsub(/[[:space:]]/,"");print;exit}' CHANGELOG.md)
# manifest 的 changelog=vX.Y.Z 前缀必须与版本同步：应用中心「本次更新」直接读这里，
# 前缀落后会让用户看到旧版本文案（I9 同类缺陷）。
v_manifest_changelog=$(sed -n 's/^changelog=v\([0-9][0-9.]*\).*/\1/p' packaging/fpk/manifest | head -1)
vs="$v_server $v_manifest $v_index $v_readme $v_changelog $v_manifest_changelog"
uniq=$(printf '%s\n' $vs | sort -u | wc -l | tr -d ' ')
if [ -z "$v_server" ] || [ "$uniq" != "1" ]; then
	bad "版本号不一致：server=$v_server manifest=$v_manifest index=$v_index readme=$v_readme changelog=$v_changelog manifest.changelog=$v_manifest_changelog"
else
	ok "版本号多处一致：v$v_server（含 manifest.changelog 前缀）"
fi

printf '[类别门禁 G8 契约·api() 返回值误用]\n'
# 前端 api()（helper.js）在 application/json 时已 await r.json() 返回对象；调用方再对它调
# r.json()/r.blob() 会 `r.json is not a function`。只有 api(...,{raw:true}) 才返回原始 Response，
# 才能 .blob()。历史：b122a35 修的两个 Critical 正是「api() 后仍 .json()/.blob()」回潮。
# 判定（M9）：
#   1) 用括号配对找出 api( 调用的「结束行」，窗口 = 结束行之后 6 行——调用本身跨多行时，
#      只看 api( 所在行后 6 行会漏掉更后面的 .blob()（第 7 行）；这里按语句真实结束行算。
#   2) raw:true 只要出现在 api( 调用内任意一行都放行，不要求与 api( 同行。
g8=""
for f in "$BUILD"/ui/*.js; do
	[ -f "$f" ] || continue
	hit=$(awk '
		{ lines[FNR] = $0 }
		END {
			sq = sprintf("%c", 39)
			for (i = 1; i <= FNR; i++) {
				line = lines[i]
				if (line ~ /^[[:space:]]*\/\//) continue
				# 只认「右侧是 api( 调用」的赋值；允许 =api( 与 = await api(
				if (line !~ /=[[:space:]]*(await[[:space:]]+)?api\(/ && line !~ /=.*[^A-Za-z0-9_.$]api\(/) continue
				eq = index(line, "=")
				lhs = substr(line, 1, eq - 1)
				n = split(lhs, arr, /[^A-Za-z0-9_$]+/)
				var = ""
				for (k = n; k >= 1; k--) { if (arr[k] != "") { var = arr[k]; break } }
				if (var == "") continue
				startCol = index(line, "api(")
				if (startCol == 0) startCol = 1
				depth = 0; started = 0; closed = 0; instr = ""; esc = 0
				callText = ""
				for (j = i; j <= FNR && !closed; j++) {
					seg = lines[j]
					if (j == i) seg = substr(seg, startCol)
					callText = callText " " seg
					for (p = 1; p <= length(seg); p++) {
						c = substr(seg, p, 1)
						if (instr != "") {
							if (esc) { esc = 0; continue }
							if (c == "\\") { esc = 1; continue }
							if (c == instr) instr = ""
							continue
						}
						if (c == "\"" || c == sq || c == "`") { instr = c; continue }
						if (c == "/" && substr(seg, p + 1, 1) == "/") break
						if (c == "(") { depth++; started = 1; continue }
						if (c == ")") { if (started) { depth--; if (depth == 0) { endLine = j; closed = 1; break } } }
					}
				}
				if (!closed) endLine = i
				if (callText ~ /raw[[:space:]]*:[[:space:]]*true/) continue
				for (j = endLine + 1; j <= endLine + 6 && j <= FNR; j++) {
					if (lines[j] ~ ("(^|[^A-Za-z0-9_.$])" var "\\.(json|blob)[[:space:]]*\\(")) {
						printf "%s:%d: 变量 %s 来自 api() 却仍调用 .json()/.blob()：%s\n", FILENAME, j, var, lines[j]
						break
					}
				}
			}
		}' "$f")
	[ -n "$hit" ] && g8="${g8}${hit}"$'\n'
done
if [ -z "$g8" ]; then
	ok "api() 返回值未被误当 Response 再解析（无 .json()/.blob() 误用）"
else
	bad "有 api() 返回值又被 .json()/.blob()（应改 api(...,{raw:true}) 拿 Response，或直接用返回对象）："
	printf '%s' "$g8" | head -10
fi

printf '\n按类别门禁：%d 项通过，%d 项失败\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
