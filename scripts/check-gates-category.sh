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
js_catch=$(grep -rE "catch[[:space:]]*\([^)]*\)[[:space:]]*\{[[:space:]]*\}|\.catch\([[:space:]]*\([[:space:]]*\)[[:space:]]*=>[[:space:]]*\{[[:space:]]*\}[[:space:]]*\)|catch[[:space:]]*\{[[:space:]]*\}" "$BUILD"/ui/*.js 2>/dev/null | wc -l | tr -d ' ')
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

printf '[类别门禁 G9 写文件·非测试代码禁止直接 os.WriteFile]\n'
# 类别：持久化/中间文件直接覆盖写（C10 待补项，2026-12-01 收口）。
# 直接 os.WriteFile 在断电/中断时会留下半截文件；统一走 engine.WriteFileAtomic
# 或 config.writeFileAtomic（唯一临时名 + fsync + rename）。注释里提到这些函数不算违规。
g9=$(grep -rnE '(os|ioutil)\.WriteFile\(' internal cmd main.go --include='*.go' 2>/dev/null \
	| grep -v '_test.go' \
	| awk '{ line=$0; sub(/^[^:]*:[0-9]+:/, "", line); sub(/\/\/.*/, "", line); if (line ~ /(os|ioutil)\.WriteFile\(/) print $0 }' || true)
if [ -z "$g9" ]; then
	ok "非测试代码未直接 os.WriteFile（落盘统一走原子写）"
else
	bad "有非测试代码直接 os.WriteFile（改走 engine.WriteFileAtomic / config.writeFileAtomic）："
	printf '%s\n' "$g9" | head -10
fi

printf '[类别门禁 G10 平台差异·Windows 专属失败清单有效]\n'
# 类别：把「产品只跑 linux，Windows 测试失败属平台差异」的判定固化下来。
# 清单条目必须是真实存在的测试且写明原因，台账必须记录判定口径，
# 否则每轮都会重新判一遍、还有人会把平台差异当 bug 去改（2026-12-01 实测）。
NOISE_FILE=scripts/platform-noise.txt
NOISE_DOC=docs/开发门禁-按类别.md
if [ ! -f "$NOISE_FILE" ]; then
	bad "缺少 $NOISE_FILE：非 linux 主机的平台差异测试必须登记"
else
	g10_bad=""
	g10_n=0
	while IFS=$'\t' read -r tname treason; do
		case "$tname" in ""|'#'*) continue ;; esac
		g10_n=$((g10_n + 1))
		# 原因不能只有空白：只写空格/制表符等于没写（2026-12-01 自测踩到）。
		if ! printf '%s' "$treason" | grep -q '[^[:space:]]'; then
			g10_bad="$g10_bad $tname(缺原因)"
			continue
		fi
		if ! grep -rqE "^func ${tname}\(t \*testing\.T\)" internal --include='*_test.go'; then
			g10_bad="$g10_bad $tname(测试不存在)"
		fi
	done <"$NOISE_FILE"
	if [ "$g10_n" -eq 0 ]; then
		bad "$NOISE_FILE 没有有效条目（格式应为「测试名<TAB>原因」）"
	elif [ -n "$g10_bad" ]; then
		bad "平台差异清单有无效条目：$g10_bad"
	elif ! grep -q '平台差异' "$NOISE_DOC" 2>/dev/null; then
		bad "$NOISE_DOC 缺少「平台差异」判定口径段落"
	else
		ok "平台差异清单 $g10_n 条，条目均真实存在且有原因，台账已记录口径"
	fi
fi

printf '[类别门禁 G11 外部工具·多可执行名探测]\n'
# 类别：只认单一可执行名。Windows 上通常只有 python 没有 python3，
# 只探测 python3 会让检查静默 SKIP，等于没跑（2026-12-01 实测）。
# 只认真正的探测语句（`command -v python3 >/dev/null` 或 `&&` 接续），并剔除注释行，
# 免得匹配到本门禁自己的说明文字与 grep 模式字符串。
strip_hash_comments() { awk '$0 !~ /^[[:space:]]*#/ { print }' "$1"; }
g11=""
for f in scripts/*.sh; do
	[ -f "$f" ] || continue
	if strip_hash_comments "$f" | grep -qE 'command -v python3[[:space:]]*(>|2>|&&)' \
		&& ! strip_hash_comments "$f" | grep -qE 'command -v python[[:space:]]*(>|2>|&&)'; then
		g11="$g11 $f"
	fi
done
if [ -z "$g11" ]; then
	ok "探测 python3 的脚本同时探测了 python 备选名"
else
	bad "以下脚本只探测 python3、没有 python 备选（会在 Windows 上静默 SKIP）：$g11"
fi

printf '[类别门禁 G12 门禁脚本·禁止无条件交叉执行测试]\n'
# 类别：门禁脚本把平台相关命令写成无条件执行 → 非 linux 主机恒红（G5 的历史形态）。
# GOOS=linux go test/run 会产出 linux 二进制，在 Windows/macOS 无法执行；
# 跨平台检查要先用 go env GOOS 判断宿主并显式 SKIP 交 CI。
# 剔除注释行，否则「说明这条规则」的注释本身会被当成违规（2026-12-01 自测踩到）。
g12=$(grep -rnE 'GOOS=linux[[:space:]]+go[[:space:]]+(test|run)' scripts/*.sh 2>/dev/null \
	| awk '{ line=$0; sub(/^[^:]*:[0-9]+:/, "", line); if (line ~ /^[[:space:]]*#/) next; print $0 }' || true)
if [ -z "$g12" ]; then
	ok "门禁脚本未无条件交叉执行 go test/run"
else
	bad "门禁脚本无条件用 GOOS=linux 跑 test/run（应加宿主 GOOS 判断并显式 SKIP）："
	printf '%s\n' "$g12" | head -10
fi

printf '[类别门禁 G13 打包脚本·退出码检查与旧产物清理]\n'
# 类别：打包命令失败被静默忽略 → 后续 mv 把上一轮残留的 dist/verify.fpk 改名成本轮
# 版本号，产出「看起来成功、实则是旧包」的假产物（2026-12-02 审查发现，v4.6.9 修）。
# 断言两条：
#   1) 每一处真正的打包调用（带 -d 的那次；探测 --help、查询 cert 不算）都必须包在
#      `if ! fnpack build ...` 里显式检查退出码；
#   2) 打包前必须删除无版本号的 dist/verify.fpk 残留。
# 先剔除整行注释，否则说明文字本身会被匹配（与 G11/G12 同一处理）。
bf=scripts/build-fpk.sh
if [ ! -f "$bf" ]; then
	skip "未找到 $bf"
else
	g13_unchecked=$(strip_hash_comments "$bf" | grep -nE '^[[:space:]]*fnpack[[:space:]]+build.*[[:space:]]-d[[:space:]]' || true)
	g13_clean=$(strip_hash_comments "$bf" | grep -cE '^[[:space:]]*rm[[:space:]]+-f[[:space:]]+verify\.fpk' || true)
	# 3) fpk 自检不能靠 shebang 直接执行：fpk-verify 是 `#!/usr/bin/env python3`，
	#    Windows 的 Git bash 只有 python，直接跑会整轮 FAIL。必须显式探测解释器。
	g13_shebang=$(strip_hash_comments "$bf" | grep -cE '^[[:space:]]*"\$FPK_VERIFY"' || true)
	g13_py=$(strip_hash_comments "$bf" | grep -cE 'command[[:space:]]+-v[[:space:]]+python3' || true)
	g13_py2=$(strip_hash_comments "$bf" | grep -cE 'command[[:space:]]+-v[[:space:]]+python[[:space:]]' || true)
	# 4) 包内 manifest 行尾：Windows 版 fnpack 会写成 CRLF，未签名包必须只替换该成员改回
	#    LF；签名包改不了，必须明确拒绝而不是发出 CRLF 包。
	g13_norm=$(strip_hash_comments "$bf" | grep -cE 'normalize-fpk-manifest\.py' || true)
	g13_signed_refuse=$(strip_hash_comments "$bf" | grep -cE '签名包请在 Linux 上打包' || true)
	if [ -z "$g13_unchecked" ] && [ "${g13_clean:-0}" -ge 1 ] && [ "${g13_shebang:-0}" -eq 0 ] \
		&& [ "${g13_py:-0}" -ge 1 ] && [ "${g13_py2:-0}" -ge 1 ] \
		&& [ "${g13_norm:-0}" -ge 1 ] && [ "${g13_signed_refuse:-0}" -ge 1 ]; then
		ok "打包调用都检查了退出码、清理了旧产物，且 manifest 行尾与解释器都有兜底"
	else
		if [ -n "$g13_unchecked" ]; then
			bad "打包命令未检查退出码（应写成 if ! fnpack build …）："
			printf '%s\n' "$g13_unchecked" | head -5
		fi
		if [ "${g13_clean:-0}" -lt 1 ]; then
			bad "打包前没有清理无版本号的 verify.fpk 残留（缺少 rm -f verify.fpk）"
		fi
		if [ "${g13_shebang:-0}" -ge 1 ]; then
			bad "fpk-verify 被直接执行（依赖 python3 shebang，Windows 下必挂）：应改为 \"\$FPK_PY\" \"\$FPK_VERIFY\""
		fi
		if [ "${g13_py:-0}" -lt 1 ] || [ "${g13_py2:-0}" -lt 1 ]; then
			bad "打包脚本没有同时探测 python3 与 python 备选"
		fi
		if [ "${g13_norm:-0}" -lt 1 ]; then
			bad "打包脚本没有调用 tools/normalize-fpk-manifest.py（包内 manifest 会被 Windows fnpack 写成 CRLF）"
		fi
		if [ "${g13_signed_refuse:-0}" -lt 1 ]; then
			bad "签名包遇到 CRLF manifest 时没有明确拒绝（会在 Windows 上发出不合规签名包）"
		fi
	fi
fi


printf '[类别门禁 G14 写锁 defer 不得写在循环体内]\n'
# 类别（第十四轮审计，高危）：defer 的作用域是函数不是循环——锁的 defer 写在 for
# 循环里，第一个任务解锁不了、第二个任务 lockWrites() 直接自锁（opMu 不可重入），
# 全应用写操作假死（v4.6.14 引入、v4.6.24 修）。
# 判定：internal/engine 的 .go 里，for 循环体内出现「defer …unlock…」即违规。
# 做法：找含 lockWrites() 的行，再找其后最近的 defer 行（同行函数内），
# 二者之间若无函数收尾（}() 或 } 缩进回到 for 之前）即违规。
# 简化可靠口径：defer 行缩进深于 for 行，且 defer 行含 unlock/defer func(string)/defer done，
# 且中间没有更深缩进的函数定义 —— 直接按「defer unlock」+「循环」共现报提示。
# 用块栈判定：defer 的作用域是最近的函数字面量；若最近的非 block 祖先块是 for，
# 说明 defer 落在循环体里（第一个任务解锁不了，第二个任务自锁）。
g14_hits=""
for f in internal/engine/*.go; do
	awk '
	/^[[:space:]]*\/\// { next }
	{
		l = $0
		if (l ~ /\{[[:space:]]*$/) {
			if (l ~ /^[[:space:]]*for[[:space:]]/) kind = "for"
			else if (l ~ /func[[:space:]]*\(/) kind = "func"
			else kind = "block"
			depth++; stack[depth] = kind
		}
		if (l ~ /^[[:space:]]*\}/) { if (depth > 0) { delete stack[depth]; depth-- } }
		if (l ~ /^[[:space:]]*defer .*unlock/) {
			v = 0
			for (i = depth; i >= 1; i--) {
				if (stack[i] == "func") break
				if (stack[i] == "for") { v = 1; break }
			}
			if (v) print FILENAME ":" NR ":" $0
		}
	}
	' "$f"
done > /tmp/g14.out 2>/dev/null
g14_hits=$(cat /tmp/g14.out 2>/dev/null || true)
if [ -z "$g14_hits" ]; then
	ok "写锁的 defer 均不在循环体内"
else
	bad "循环体内出现「defer …unlock…」（defer 作用域是整个函数，第二个任务会自锁 opMu）："
	printf '%s\n' "$g14_hits" | head -5
fi

printf '[类别门禁 G15 后台任务不得用请求 ctx]\n'
# 类别（第十三轮审计，中危）：go 起的后台重建用 r.Context()，handler 一返回
# ctx 即取消，后台任务第一行查询就失败——「改名后搜索命中旧路径」依旧存在。
g15=$(grep -rnE 'go [a-z][a-zA-Z]*\([^)]*r\.Context\(\)' internal/web/*.go 2>/dev/null \
	| grep -v '_test.go' || true)
if [ -z "$g15" ]; then
	ok "后台任务未使用请求 ctx"
else
	bad "后台任务（go 调用）使用了请求 r.Context()，handler 返回即取消："
	printf '%s\n' "$g15" | head -5
fi

printf '[类别门禁 G16 测试 helper 的 Engine 必须 Close]\n'
# 类别（第十二轮审计，低危→flake 源）：New() 起的 videoWorker/startupRecover
# 在测试结束后仍写库，WAL/SHM 被重建 → t.TempDir 清理报「directory not empty」。
# 判定：_test.go 里调用 engine.New( 的文件必须同时含 t.Cleanup(...Close)。
g16_bad=""
for f in $(grep -rl 'engine\.New(\|New(st, cfg' internal/engine/*_test.go internal/web/*_test.go 2>/dev/null); do
	grep -q 't\.Cleanup(' "$f" && grep -qE '\.Close\(\)' "$f" || g16_bad+="$f "
done
if [ -z "$g16_bad" ]; then
	ok "创建 Engine 的测试 helper 均注册了 Close"
else
	bad "以下测试文件创建 Engine 但没注册 Close（后台协程会在用例结束后写库）："
	printf '%s\n' "$g16_bad" | tr ' ' '\n' | grep -v '^$' | head -10
fi

printf '[类别门禁 G17 前端 finally 不得传实时 S.tab]\n'
# 类别（第十三轮审计，中危）：finally 里传 S.tab 恒等于当前页，守卫是死代码；
# 必须用发起时的快照。判定：finally 块内出现 (S.tab) 即违规。
g17=$(grep -rnE 'finally \{[^}]*\(S\.tab\)' internal/web/ui/*.js 2>/dev/null || true)
if [ -z "$g17" ]; then
	ok "前端 finally 未传实时 S.tab"
else
	bad "finally 里传 S.tab（死代码守卫，应传发起时快照）："
	printf '%s\n' "$g17" | head -5
fi

printf '[类别门禁 G18 数值/时段配置回显禁用 || 兜底]\n'
# 类别（第十三轮审计，低危）：c.phash_hamming||10 把合法的 0 回显成 10；
# c.wake_window||'04:00-08:00' 让「留空=不启用」变成「有默认值」的假成功。
# 只盯「配置字段回显」：模板里的 ${c.x||N} 与 value="${c.x||N}"。
# Number(t.progress)||0 这类数值兜底是合法的（progress 不会是 NaN 语义冲突），不算。
# 只盯「0/空是合法值」的字段（历史踩过：phash_hamming、wake_window）。
# hash_workers/intro_seconds 这类有 min 约束的字段用 || 兜底无害，不算。
g18=$(grep -rnE '\\$\{c\.(phash_hamming|img_hamming|audio_threshold|wake_window|quiet_hours)\|\|' internal/web/ui/*.js 2>/dev/null || true)
if [ -z "$g18" ]; then
	ok "数值配置回显未用 || 兜底（0/空是合法值）"
else
	bad "用 || 兜底数值配置（0/空会被回显成默认值）："
	printf '%s\n' "$g18" | head -5
fi

printf '[类别门禁 G19 隔离区删除入口必须同过保护目录与硬链接判定]\n'
# 类别（第十一轮审计，中危）：清空隔离区曾完全绕过保护目录与硬链接策略——
# 同一批条目走 /api/trash/delete 会被拒/跳过，走 /empty 却直接删掉（v4.6.20 引入，v4.6.23 修）。
# 三个删除/恢复入口的函数体必须同时含 protectedReasonResolved 与 hardlinkBlocked。
g19_bad=""
for fn in DeletePermanent EmptyTrashErr restoreNoLock; do
	body=$(awk -v fn="$fn" '
		$0 ~ ("func \\(e \\*Engine\\) " fn "\\(") { ininfn=1 }
		ininfn && /^\\}/ { ininfn=0 }
		ininfn { print }
	' internal/engine/trash.go)
	# 用 here-string 而不是管道：脚本开了 set -o pipefail，grep -q 命中即退出会让
	# echo 收到 SIGPIPE，管道返回非零 → 「其实找到了」被误判成「缺」。
	# 实测这一处在同一份代码上间歇性 FAIL（2026-12-14 排查：连跑 5 次才复现 1 次）。
	grep -q 'protectedReasonResolved' <<<"$body" || g19_bad+="$fn 缺保护目录判定 "
	grep -q 'hardlinkBlocked' <<<"$body" || g19_bad+="$fn 缺硬链接判定 "
done
if [ -z "$g19_bad" ]; then
	ok "隔离区删除/恢复入口均同时过保护目录与硬链接判定"
else
	bad "隔离区删除入口缺判定（同一策略在不同入口必须一致）：$g19_bad"
fi

printf '[类别门禁 G20 隔离区删除路径必须判卷可信]\n'
# 类别（第十一轮审计，中危）：卷卸载后挂载点残留空目录，隔离文件全部 ENOENT，
# 旧实现直接把 ENOENT 当成功删掉 quarantine 行，卷回来后文件还在却无恢复线索。
# 判定：DeletePermanent/EmptyTrashErr 两个函数体内，每处 os.Remove(t.TrashPath)
# 之前必须出现 trashVolumeUnsafe 或 trashvol. 判定。
g20_bad=""
for fn in DeletePermanent EmptyTrashErr; do
	awk -v fn="$fn" '
		index($0, "func (e *Engine) " fn "(") { ininfn=1; guarded=0 }
		ininfn && /trashVolumeUnsafe|trashvol\./ { guarded=1 }
		ininfn && /^}/ { ininfn=0 }
		ininfn && /os\.Remove\(t\.TrashPath\)/ && guarded==0 { print fn ":" NR ":" $0 }
	' internal/engine/trash.go || true
done > /tmp/g20.out
g20_bad=$(cat /tmp/g20.out 2>/dev/null || true)
g20_bad=$(cat /tmp/g20.out 2>/dev/null || true)
if [ -z "$g20_bad" ]; then
	ok "隔离区删除路径在 os.Remove 前判卷可信"
else
	bad "隔离区删除路径存在未判卷可信的 os.Remove（卷卸载时会误删恢复线索）："
	printf '%s\n' "$g20_bad" | head -5
fi

printf '[类别门禁 G21 引擎 Close 必须幂等且等待后台协程]\n'
# 类别（第十二轮审计，低危→flake 源）：Close 不等 New() 起的协程，重复调用 panic。
g21_hits=$(grep -nE 'close\\(e\\.workerStop\\)' internal/engine/engine.go || true)
if [ -z "$g21_hits" ]; then
	ok "引擎 Close 幂等且等待后台协程"
else
	bad "Close 直接 close(workerStop)（应 closeOnce + bgWG.Wait，否则重复调用 panic、协程仍在写库）："
	printf '%s\n' "$g21_hits" | head -5
fi

printf '[类别门禁 G22 engine 结果字段必须同步到契约层]\n'
# 类别（第十八轮审计，中危）：engine.TrimResult 新增 Unprocessed，web 契约 struct
# 却没加、转换函数也没转发——CHANGELOG 承诺在对外层等于没做（DD2）。
# 判定：TrimResult 的 json 字段名必须逐一出现在 web 契约层。
g22_bad=""
engine_tags=$(awk '
	/^type TrimResult struct/ { infn=1 }
	infn && /json:"/ {
		line=$0
		sub(/.*json:"/, "", line); sub(/".*/, "", line)
		if (line != "") print line
	}
	infn && /^}/ { infn=0 }
' internal/engine/trim.go)
for tag in $engine_tags; do
	grep -q "json:\"$tag" internal/web/contracts_engine_ops.go || g22_bad+="$tag "
done
if [ -z "$g22_bad" ]; then
	ok "TrimResult 的字段已全部同步到契约层"
else
	bad "TrimResult 有字段没进契约层（对外接口会丢字段）：$g22_bad"
fi

printf '[类别门禁 G23 finally 里 loading 复位不得被渲染守卫短路]\n'
# 类别（第十八轮审计，低危→卡死）：finally 守卫不通过时 loadingMore 不复位，
# 按钮永远「加载中」（DD5）。复位与守卫必须分离。
g23_hits=$(awk '
	/finally[[:space:]]*\{/ { inblock=1; hasreset=0; hasguard=0; depth=1; next }
	inblock {
		if ($0 ~ /= false/) hasreset=1
		if ($0 ~ /if \(S\.tab/ || $0 ~ /if \(!stale/) hasguard=1
		if ($0 ~ /\} else/) { }
		if ($0 ~ /^[[:space:]]*\}[[:space:]]*$/) { inblock=0; if (hasguard && !hasreset) print FILENAME ":" FNR }
	}
' internal/web/ui/settings.js || true)
if [ -z "$g23_hits" ]; then
	ok "finally 里 loading 复位未被渲染守卫短路"
else
	bad "finally 有渲染守卫但缺 loading 复位（切类别后按钮卡死）："
	printf '%s\n' "$g23_hits" | head -5
fi

printf '[类别门禁 G24 监控协程必须被 Close 等待]\n'
# 类别（第十九轮审计，中危）：watch.New 起的 4 个协程不受 Engine.Close 管理，
# Close 只关 inotify 句柄不等协程——关闭后 debounceLoop/periodicLoop 仍写库。
g24_bad=""
if ! grep -q 'wg sync.WaitGroup' internal/watch/watch.go; then
	g24_bad="Watcher 缺 wg"
elif ! awk '/func \(w \*Watcher\) Close\(\)/,/^}/' internal/watch/watch.go | grep -q 'wg.Wait'; then
	g24_bad="Close 不等 wg"
elif ! grep -q 'w.wg.Add' internal/watch/watch.go; then
	g24_bad="协程没登记 wg"
fi
if [ -z "$g24_bad" ]; then
	ok "监控协程登记进 wg 且 Close 等待"
else
	bad "监控协程未被 Close 等待：$g24_bad"
fi

printf '[类别门禁 G25 GetFileByPath 必须同时判 err 与 nil]\n'
# 类别（第十九轮审计，中危）：GetFileByPath 对「不在索引」返回 (nil, nil)，
# 只判 err != nil 会把「查无此行」当成功——retain 打分收进伪造路径、
# 改名修补把失败报成功（v4.6.23 引入两处、v4.6.28 引入一处）。
# 只看调用点；判定「同一行或紧随其后 3 行内出现对返回值的 nil 判定」
# （`err != nil` 不算——它正是要防的那个写法）。上一行写 allow-nil-later 可豁免。
g25_hits=""
for f in $(grep -rlE 'GetFileByPath\(' internal/ --include='*.go' | grep -v '_test.go'); do
	awk -v file="$f" '
		{
			if (prev_raw ~ /allow-nil-later/ && $0 ~ /GetFileByPath\(/) {
				prev_raw = $0
				next
			}
			prev_raw = $0
			if ($0 ~ /^[[:space:]]*func .*GetFileByPath\(/) next
			if ($0 ~ /GetFileByPath\(/) { line=NR; text=$0; window=$0; got=1; next }
			if (got && NR<=line+3) {
				window = window " " $0
				if (NR == line+3) {
					ok = 0
					n = split(window, parts, " ")
					for (i = 1; i < n; i++) {
						if ((parts[i+1] == "==" || parts[i+1] == "!=") && parts[i+2] ~ /^nil/) {
							if (parts[i] != "err") ok = 1
						}
					}
					if (!ok) print file ":" line ":" text
					got = 0
				}
			}
		}
	' "$f"
done > /tmp/g25.out 2>/dev/null
g25_hits=$(cat /tmp/g25.out 2>/dev/null || true)
if [ -z "$g25_hits" ]; then
	ok "GetFileByPath 的调用点都判了 nil"
else
	bad "GetFileByPath 只判 err 不判 nil（查无此行会被当成功）："
	printf '%s\n' "$g25_hits" | head -5
fi

printf '[类别门禁 G26 applog 写路径不得用 log 包]\n'
# 类别（第十九轮审计，中危）：flushLocked 持 mu 时 log.Printf 会经 main 的
# SetOutput(applog.Out()) 回到 Writer.Write 再抢同一把锁——非重入 mutex 死锁。
g26_hits=$(awk '
	/^func \(w \*Writer\) (flush|rotate|Write)/ { infn=1 }
	infn && /^}/ { infn=0 }
	infn && /log\.Printf/ { print FILENAME ":" NR ":" $0 }
' internal/applog/applog.go || true)
if [ -z "$g26_hits" ]; then
	ok "applog 写路径未用 log 包（避免重入死锁）"
else
	bad "applog 持锁路径里出现 log.Printf（会重入 Writer 死锁）："
	printf '%s\n' "$g26_hits" | head -5
fi

printf '[类别门禁 G27 外部脚本参数必须按数组传参]\n'
# 类别（第二十轮审计，中危）：scan_files $list 直接展开会在空格处按词拆分，
# 含空格路径静默跳过——门禁绿但没扫（check-public-safety.sh 两处）。
g27_hits=$(grep -nE 'scan_files \$[a-z_]+' scripts/check-public-safety.sh || true)
# PowerShell 侧同口径：Invoke-Git 不得对参数串 Split(" ")（v4.6.31 在
# release-sheet.ps1 复发——含空格 pathspec 被按词拆分，改动文件清单漏项）。
g27_ps=$(grep -nE 'GitArgs\.Split\(" "' scripts/release-sheet.ps1 || true)
if [ -z "$g27_hits" ] && [ -z "$g27_ps" ]; then
	ok "外部脚本的命令/清单参数按数组传参（bash + PowerShell）"
else
	bad "命令/清单参数直接按空格拆分（空格路径会漏检）："
	[ -n "$g27_hits" ] && printf '%s\n' "$g27_hits" | head -3
	[ -n "$g27_ps" ] && printf '%s\n' "$g27_ps" | head -3
fi

printf '[类别门禁 G28 后台等待的 select 必须含关闭分支]\n'
# 类别（第二十一轮审计，高危）：videoWorker 的暂停 select 只有 pauseDone 与
# 30 分钟定时器，没有 baseCtx.Done——关闭时 bgWG.Wait 会 park 满 30 分钟。
g28_hits=$(awk '
	/select \{/ { sel=NR; hasdone=0; ctx=0 }
	sel && /e\.baseCtx\.Done\(\)|workerStop|ctx\.Done\(\)|isClosed\(\)/ { hasdone=1 }
	sel && /time\.After\(/ { hastimer=1 }
	sel && /^\t\t\}/ {
		if (hastimer && !hasdone) print FILENAME ":" sel
		sel=0; hastimer=0
	}
' internal/engine/engine.go || true)
if [ -z "$g28_hits" ]; then
	ok "引擎后台等待的 select 含关闭分支"
else
	bad "后台 select 只有定时器没有关闭分支（关闭时会 park 到定时器到期）："
	printf '%s\n' "$g28_hits" | head -5
fi

printf '[类别门禁 G29 关闭分支必须真的退出]\n'
# 类别（第二十二轮审计，中危）：select 里补了关闭分支但只打日志不 return，
# 关闭命中后照样往下跑（v4.6.32 的修法等于没修）。
# 判定：每个 `case <-...Done()/workerStop:` 之后 8 行内必须出现 return。
# 例外（2026-12-04 C72）：以 `...Done:` 结尾的「等待完成」信号（如 workerStopDone）
# 是 WaitGroup 等待的完成通道，不是关闭信号，命中后无需 return——用 grep -v Done: 排除。
g29_hits=""
for f in internal/engine/*.go internal/watch/*.go; do
	while IFS=: read -r ln rest; do
		# 剔除注释行——「必须 return」这类说明文字会误匹配
		hasret=$(sed -n "$((ln+1)),$((ln+8))p" "$f" | sed 's://.*$::' | grep -c 'return' || true)
		[ "${hasret:-0}" -eq 0 ] && g29_hits+="$f:$ln\n"
	done < <(grep -nE 'case <-.*(baseCtx[.]Done[(][)]|workerStop|isClosed[(][)])' "$f" \
		| grep -vE 'Done:' || true)
done
if [ -z "$g29_hits" ]; then
	ok "关闭分支都有 return"
else
	bad "关闭分支只打日志不退出（关闭后仍会继续干活）："
	printf '%s\n' "$g29_hits" | head -5
fi

printf '[类别门禁 G30 响应头必须在落盘成功后才发]\n'
# 类别（第二十三轮审计，高危）：handleExport 先写 Content-Type/Disposition 再落盘，
# 写失败回 JSON 500 就成了「头部已发 + JSON」的坏响应，浏览器既拿不到 CSV 也拿不到干净错误。
# 判定：handleExport 函数体内，Content-* 头设置行号必须大于 CSV 写入行号。
g30_body=$(awk '/^func \(s \*Server\) handleExport\(/,/^}/' internal/web/server.go || true)
hdr_line=$(printf '%s\n' "$g30_body" | grep -nE 'w\.Header\(\)\.Set\("Content-' | head -1 | cut -d: -f1)
csv_line=$(printf '%s\n' "$g30_body" | grep -nE 'Write(DC5|Readable)CSV' | head -1 | cut -d: -f1)
if [ -n "$hdr_line" ] && [ -n "$csv_line" ] && [ "$hdr_line" -gt "$csv_line" ]; then
	ok "handleExport 的响应头在 CSV 落盘之后设置"
else
	bad "handleExport 的响应头早于 CSV 落盘（失败时返回坏响应）：头行=$hdr_line 写行=$csv_line"
fi

printf '[类别门禁 G31 兜底轮询必须门控在降级状态]\n'
# 类别（第二十四轮审计，中危）：pollTicker 分支此前无条件 compensate——
# inotify 健康时每 pollEvery（默认 10 分钟）就全量扫一遍，与「仅监控失效时兜底」相反。
g31_body=$(awk '/^func \(w \*Watcher\) periodicLoop/,/^}/' internal/watch/watch.go || true)
g31_poll=$(printf '%s\n' "$g31_body" | grep -n 'pollOnly :=' | head -1 | cut -d: -f1)
g31_comp=$(printf '%s\n' "$g31_body" | grep -n 'w.compensate()' | head -1 | cut -d: -f1)
# pollOnly 读取之后、compensate 之前必须出现 !pollOnly 门控。
g31_guard=$(printf '%s\n' "$g31_body" | sed -n "$((g31_poll + 1)),${g31_comp}p" | grep -c '!pollOnly' || true)
if [ -n "$g31_poll" ] && [ -n "$g31_comp" ] && [ "$g31_poll" -lt "$g31_comp" ] && [ "${g31_guard:-0}" -ge 1 ]; then
	ok "periodicLoop 的 compensate 门控在 pollOnly 降级状态"
else
	bad "periodicLoop 的 compensate 未门控 pollOnly（inotify 健康时也会全量扫）：guard=$g31_guard"
fi

printf '[类别门禁 G32 改名目标占用表必须先查冲突再登记]\n'
# 类别（第二十五轮审计，中危回归）：EqualFold 放行分支只登记不查冲突就 continue，
# 两个仅大小写不同的源算出同一目标时后者 os.Rename 静默覆盖前者（丢文件）。
g32_body=$(awk '/^func .*planHealthRenames/,/^}/' internal/engine/health_ops.go || true)
g32_fold=$(printf '%s\n' "$g32_body" | grep -n 'EqualFold(j.target, j.path)' | head -1 | cut -d: -f1)
if [ -z "$g32_fold" ]; then
	ok "planHealthRenames 无 EqualFold 提前放行分支"
else
	# EqualFold 分支体内必须出现 UniquePath 避让（只有查冲突才会调用它）。
	g32_seg=$(printf '%s\n' "$g32_body" | sed -n "$((g32_fold + 1)),$((g32_fold + 20))p" | sed '/^\t\t}/q')
	if printf '%s\n' "$g32_seg" | grep -q 'UniquePath'; then
		ok "EqualFold 放行分支先查冲突再登记"
	else
		bad "EqualFold 放行分支跳过冲突判定（两个仅大小写不同的源会互相覆盖）"
	fi
fi

printf '[类别门禁 G33 请求封装必须有超时]\n'
# 类别（第二十六轮审计，中危）：api() 无超时/AbortController——服务端 hang 住时
# Promise 永不 settle，按钮永远「保存中…」、modalBusy 锁死弹窗。
g33_body=$(awk '/^async function api\(/,/^}/' internal/web/ui/helper.js || true)
if printf '%s\n' "$g33_body" | grep -q 'AbortController' && printf '%s\n' "$g33_body" | grep -q 'setTimeout'; then
	ok "api() 有超时兜底（AbortController + setTimeout）"
else
	bad "api() 无超时兜底（服务端 hang 住时 Promise 永不 settle）"
fi

printf '[类别门禁 G34 闸门持有标志释放后必须复位]\n'
# 类别（第三十轮审计，中危）：transcode worker 的 acquired 置位后从不复位——
# release 之后任意 panic，recover 会释放一个已经不持有的名额（偷别人的闸门计数）。
g34_body=$(awk '/^func \(e \*Engine\) TranscodeStartEx/,0' internal/engine/transcode.go || true)
g34_rel=$(printf '%s\n' "$g34_body" | grep -n 'e.releaseFFmpegTask()' | head -1 | cut -d: -f1)
g34_res=$(printf '%s\n' "$g34_body" | grep -n 'acquired = false' | head -1 | cut -d: -f1)
if [ -n "$g34_rel" ] && [ -n "$g34_res" ] && [ "$g34_res" -gt "$g34_rel" ]; then
	ok "releaseFFmpegTask 之后 acquired 复位"
else
	bad "releaseFFmpegTask 之后缺 acquired = false（panic 时会偷别人的闸门名额）：release 行=$g34_rel 复位行=$g34_res"
fi

printf '[类别门禁 G35 撤销路径必须逐条同步索引]\n'
# 类别（第三十一轮审计，中危）：UndoMove 批量 syncMovedIndex 失败只 Warn，
# 条目照样 done++——「文件已搬回、索引仍指旧路径」报成功（假成功）。
g35_body=$(awk '/^func \(e \*Engine\) UndoMove\(/,/^}/' internal/engine/move.go || true)
if printf '%s\n' "$g35_body" | grep -q 'RenameFilePathsBatch' && \
   printf '%s\n' "$g35_body" | grep -q 'failed++'; then
	# 必须逐条同步（pairs 批量收集后统一同步=假成功形状）
	if printf '%s\n' "$g35_body" | grep -q 'pairs = append'; then
		bad "UndoMove 仍用批量 pairs + 统一同步（索引失败会报成功）"
	else
		ok "UndoMove 逐条同步索引，失败计入 failed"
	fi
else
	bad "UndoMove 缺索引同步或失败计数"
fi

printf '[类别门禁 G36 镜像哈希必须含整体取反]\n'
# 类别（第三十二轮审计，中危）：MirrorBits 只做逐行反转、漏了整体取反——
# 「原图 vs 水平翻转图」的汉明距离实测 13–19 而非恒 0，翻转图判不成相似组。
g36_body=$(awk '/^func MirrorBits/,/^}/' internal/phash/phash.go || true)
if printf '%s\n' "$g36_body" | grep -qE '\^ 0x[0-9A-Fa-f_]{8,}'; then
	ok "MirrorBits 含整体取反（翻转图距离应为 0）"
else
	bad "MirrorBits 缺整体取反（水平翻转图判不成相似）"
fi

printf '[类别门禁 G37 审计写失败必须回滚或标记问题]\n'
# 类别（第三十四轮审计，中危）：RenameGroupTo 的审计写失败只 Warn 后继续——
# 索引成功就把该条计入 Done，条目无任何审计行（假成功）。
# 必须按分支作用域检查：AddAudit 的 if err != nil 块内必须有回滚或问题标记
# （固定行窗口会扫到同函数别的分支的 res.Failed，门禁假绿）。
g37_bad=$(python3 - <<'PYEOF'
import re, glob
files = ["internal/engine/group_rename.go", "internal/engine/rename_folder.go",
         "internal/engine/move.go", "internal/engine/relink.go",
         "internal/engine/emptydir.go"]
pat = re.compile(r'if [a-z]+ := .*?; [a-z]+ != nil \{')
mark = re.compile(r'renameNoOverwrite|moveFileAcross|item\.OK = false|res\.Failed = append|res\.Errors\[|snap\.MarkProblem|applog\.Error')
bad = []
for f in files:
    try:
        src = open(f, encoding='utf-8').read()
    except OSError:
        continue
    for m in re.finditer(r'\.AddAudit(Batch)?\(', src):
        # 单行形态 if err := e.st.AddAudit(...); err != nil { —— if 在前；
        # 多行形态 AddAudit(...) 换行 }); err != nil { —— if 在后。双向找，
        # 并验证抽出的块真的包含本次 AddAudit（否则会抓到同函数的别的 if）。
        blk = None
        bm = pat.search(src, max(0, m.start() - 300), m.end())
        if bm:
            j, depth = bm.end(), 1
            while j < len(src) and depth > 0:
                if src[j] == '{':
                    depth += 1
                elif src[j] == '}':
                    depth -= 1
                j += 1
            if '.AddAudit(' in src[bm.start():j]:
                blk = src[bm.start():j]
        if blk is None:
            fm = re.compile(r'err != nil \{').search(src, m.end(), m.end() + 200)
            if fm:
                j, depth = fm.end(), 1
                while j < len(src) and depth > 0:
                    if src[j] == '{':
                        depth += 1
                    elif src[j] == '}':
                        depth -= 1
                    j += 1
                blk = src[fm.start():j]
        if blk is None or not mark.search(blk):
            bad.append("%s:%d" % (f, src[:m.start()].count('\n') + 1))
print('\n'.join(bad))
PYEOF
)
if [ -z "$g37_bad" ]; then
	ok "审计写失败都有回滚或问题标记（按分支作用域）"
else
	bad "审计写失败只 Warn（条目失去撤销入口）："
	printf '%s\n' "$g37_bad" | head -5
fi

printf '[类别门禁 G38 类型生成器必须覆盖全部登记类型]\n'
# 类别（第三十三轮审计，中危）：gen_types.py 的 EXTRA_SOURCES 把类型登记在错的
# 文件名下，生成器找不到就静默降级成 any[]——tsc 永远绿，契约漂移无人拦。
g38_missing=""
for pair in "internal/store/import_session.go:ImportSession" "internal/store/import_session.go:ImportGroup" \
            "internal/store/rename_batch.go:RenameBatchItem" "internal/store/sync_peer.go:SyncPeer" \
            "internal/store/store.go:TrimLogEntry"; do
	f="${pair%%:*}"; n="${pair##*:}"
	if ! grep -q "Store$n" webtypes/types.d.ts 2>/dev/null; then
		g38_missing+="$n "
	fi
	if ! grep -q "\"$n\"" tools/gen_types.py 2>/dev/null; then
		g38_missing+="$n(未登记) "
	fi
done
if [ -z "$g38_missing" ]; then
	ok "类型生成器覆盖全部登记类型（无 any[] 静默降级）"
else
	bad "类型生成器漏登记或产物缺类型：$g38_missing"
fi

printf '[类别门禁 G39 分页参数 page_size=0 必须拒绝]\n'
# 类别（第三十五轮审计，中危）：import 接口 page_size=0 放行——store 层
# paged := page>0 && pageSize>0 为假走「未分页」分支，整会话全量返回（数百 MB）。
if grep -q 'pageSize <= 0' internal/web/import.go 2>/dev/null; then
	ok "import 分页拒绝 page_size=0/负数"
else
	bad "import 分页放行 page_size=0（store 会走未分页分支整会话返回）"
fi

printf '[类别门禁 G40 清理计划更新/删除必须检查 RowsAffected]\n'
# 类别（第三十五轮审计，中危）：UPDATE/DELETE 影响 0 行（id 不存在）时 err 为 nil，
# 回 200 假成功——界面提示「已保存/已删除」而计划列表里没有这条。
g40_bad=""
for f in internal/store/cleanup.go; do
	[ -f "$f" ] || continue
	# SaveCleanupPlan 的 UPDATE 后必须有 RowsAffected 检查
	if ! sed -n '/UPDATE cleanup_plans SET/,/^}/p' "$f" | grep -q 'RowsAffected'; then
		g40_bad+="SaveCleanupPlan "
	fi
	# DeleteCleanupPlan 必须返回行数
	if ! grep -A6 'DELETE FROM cleanup_plans' "$f" | grep -q 'RowsAffected'; then
		g40_bad+="DeleteCleanupPlan "
	fi
done
if [ -z "$g40_bad" ]; then
	ok "清理计划更新/删除检查 RowsAffected"
else
	bad "清理计划路径缺 RowsAffected 检查：$g40_bad"
fi

printf '[类别门禁 G41 数据目录创建必须先于改名迁移]\n'
# 类别（第三十六轮审计，中危）：migrateLegacyDataDir 的 os.Rename 要求新目录父级
# 已存在；跑在 MkdirAll 之前时新目录不存在，rename 必 ENOENT，迁移中止且
# 二次启动判「已初始化」永久跳过。
g41_mk=$(grep -n 'os.MkdirAll(\*dataDir' main.go | head -1 | cut -d: -f1)
g41_mig=$(grep -n 'migrateLegacyDataDir(\*dataDir)' main.go | head -1 | cut -d: -f1)
if [ -n "$g41_mk" ] && [ -n "$g41_mig" ] && [ "$g41_mk" -lt "$g41_mig" ]; then
	ok "MkdirAll(dataDir) 在 migrateLegacyDataDir 之前"
else
	bad "迁移跑在目录创建之前（rename 会 ENOENT，旧数据永久滞留）：MkdirAll=$g41_mk migrate=$g41_mig"
fi

printf '[类别门禁 G42 隔离区目录迁移必须同步 DB 路径（且必须可达）]\n'
# 类别（第三十六轮审计，中危）：目录 mv 成 .verify-trash 但 quarantine.trash_path
# 仍指旧路径——恢复接口必失败，条目永久「已丢失」。
# v4.6.45：门禁必须验证「可达」——上一版只 grep SQL 字符串，放行了一条死代码
# （rewrite 在迁移协程启动前执行，切片恒为空，UPDATE 从未运行）。
g42_sql=$(grep -n 'UPDATE quarantine SET trash_path' main.go | head -1 | cut -d: -f1)
g42_call=$(grep -n 'rewriteMigratedTrashPaths(st)' main.go | head -1 | cut -d: -f1)
g42_mig=$(grep -n '^	migrateLegacyTrashDirs(' main.go | head -1 | cut -d: -f1)
g42_mig_go=$(grep -n 'go migrateLegacyTrashDirs(' main.go | head -1 | cut -d: -f1)
if [ -z "$g42_sql" ]; then
	bad "缺隔离区迁移后的 DB 路径改写"
elif [ -n "$g42_mig_go" ]; then
	bad "隔离区迁移是异步 go 调用（rewrite 会在迁移前执行，UPDATE 成死代码）"
elif [ -z "$g42_call" ] || [ -z "$g42_mig" ] || [ "$g42_call" -lt "$g42_mig" ]; then
	bad "rewriteMigratedTrashPaths 调用位置不对（必须在同步迁移之后）：call=$g42_call mig=$g42_mig"
else
	ok "隔离区迁移同步执行且其后改写 DB 路径"
fi

printf '[类别门禁 G43 结果排序必须覆盖全部 UI 可选键]\n'
# 类别（第三十七轮审计，中危）：选择助手 UI 提供「路径（同目录凑堆）」排序，
# 但 sortGroupsForResults 的 switch 缺 path——落 default 按 Waste 排，
# 用户选了路径排序、列表静默按可节省空间排（v1.42 修过组级白名单同款遗漏）。
g43_bad=""
for key in total_size count name type path; do
	if ! grep -q "case \"$key\":" internal/web/snapshot.go 2>/dev/null; then
		g43_bad+="$key "
	fi
done
if [ -z "$g43_bad" ]; then
	ok "结果排序覆盖全部 UI 可选键"
else
	bad "结果排序缺 case（会静默回退 Waste）：$g43_bad"
fi

printf '[类别门禁 G44 SQL 字符串长度必须由 SQLite 计算]\n'
# 类别（第三十七轮审计，中危）：substr(trash_path,1,?) 传 Go 的 len(old)+1——
# Go len() 是字节数、SQLite substr 按字符数截取，中文卷名（/vol1/媒体）截错、
# 前缀比较必失败，DB 改写静默不生效。
if grep -q 'substr(trash_path, 1, length(?)' main.go 2>/dev/null; then
	ok "substr 长度由 SQLite length() 计算（中文路径安全）"
elif grep -q 'substr(trash_path, 1, ?)' main.go 2>/dev/null; then
	bad "substr 长度用 Go 的 len()（字节数）——中文卷名会截错，DB 改写静默失效"
else
	bad "找不到隔离区路径改写的 substr 判断"
fi

printf '[类别门禁 G45 结果排序方向必须与 UI 标签一致]\n'
# 类别（第三十八轮审计，低危修复）：数值键的 less 写成降序形（>）、字符串键写成
# 升序形（<），desc 透传 less(i,j)——path/name/type 的「降序」实际给升序。
# 全部 less 必须是升序形（<），desc 时由外层翻转。
g45_bad=""
in_sort=$(sed -n '/^func sortGroupsForResults/,/^}/p' internal/web/snapshot.go 2>/dev/null)
if printf '%s\n' "$in_sort" | grep -qE 'less = func\(i, j int\) bool \{ return [^}]* > '; then
	g45_bad="数值键仍用降序形（>）"
fi
if [ -n "$g45_bad" ]; then
	bad "排序方向口径混用（desc 会与 UI 标签相反）：$g45_bad"
else
	ok "结果排序全部 less 为升序形（desc 由外层翻转）"
fi

printf '[类别门禁 G46 后台刷新必须按 tab 分发]\n'
# 类别（第三十八轮审计，中危）：refreshView 的兜底分支落 loadGroups(S.tab)——
# 媒体页（photo/audio/folder/fuzzy/semantic）被 SSE update 刷新时 S.groups 被
# 精确组占据，renderGroups 对非 results tab 返回 undefined，整页渲染成空行。
g46_bad=""
for tab in results photo audio folder fuzzy semantic; do
	if ! grep -q "S.tab === '$tab'" internal/web/ui/app.js 2>/dev/null; then
		g46_bad+="$tab "
	fi
done
if [ -z "$g46_bad" ]; then
	ok "后台刷新按 tab 分发（媒体页不会被清空）"
else
	bad "refreshView 缺 tab 分支（会落 loadGroups 清空媒体页）：$g46_bad"
fi

printf '[类别门禁 G47 异步请求必须防旧响应覆盖]\n'
# 类别（第三十八轮审计，中危）：目录选择器 loadDir 无请求序号——快速连点两个
# 文件夹时旧响应晚到，d.path/d.listing 被覆盖成旧目录，确认与预检都基于旧数据。
if grep -q 'd.seq !== seq' internal/web/ui/modal.js 2>/dev/null; then
	ok "目录选择器有请求序号防旧响应"
else
	bad "loadDir 无请求序号（旧响应会覆盖当前目录）"
fi

printf '[类别门禁 G48 管道 grep -q 不得在 pipefail 下判存在性]\n'
# 类别（第三十九轮审计，中危）：`tar tzf x | grep -qx y` 在 set -o pipefail 下
# 是 SIGPIPE 假阴性——grep 命中即退出，tar 收 141，管道非零，误判「未签名」。
if grep -qE 'tar tzf [^|]*\| *grep -q' scripts/build-fpk.sh 2>/dev/null; then
	bad "build-fpk.sh 用 tar|grep -q 判存在性（pipefail 下 SIGPIPE 假阴性）"
else
	ok "build-fpk.sh 不用 tar|grep -q 判存在性"
fi
# v4.10.2 扩口径：光查 build-fpk.sh 不够——门禁脚本自己也开了 pipefail，
# 2026-12-14 就因为 G19 里 `echo "$body" | grep -q ... ||` 让同一个提交间歇性假红。
# 现在：① 高危形态（管道 grep -q 紧跟 ||）必须为 0；② 其余管道 grep -q 只降不升。
g48_hot=$(grep -nE '\|[[:space:]]*grep -[a-zA-Z]*q[^|]*\|\|' scripts/*.sh 2>/dev/null \
	| grep -v '^scripts/check-gates-category.sh:.*g48_hot' \
	| grep -vE ':[0-9]+:[[:space:]]*#' | head -5)
if [ -n "$g48_hot" ]; then
	bad "管道 grep -q 紧跟 || 判存在性（pipefail 下 SIGPIPE 会假红/假绿）：
$g48_hot"
else
	ok "脚本里没有「管道 grep -q ||」高危形态"
fi
g48_total=0
for f in $(grep -l pipefail scripts/*.sh tools/ui-e2e/*.sh 2>/dev/null); do
	n=$(grep -cE '\|[[:space:]]*grep -[a-zA-Z]*q' "$f" 2>/dev/null | head -1)
	case "$n" in ''|*[!0-9]*) n=0;; esac
	g48_total=$((g48_total + n))
done
base_g48=${PIPE_GREPQ_TOTAL:-46}
if [ "$g48_total" -gt "$base_g48" ]; then
	bad "pipefail 脚本里「管道 grep -q」由 $base_g48 升到 $g48_total（只降不升；新代码请用 grep -q <<<\"$var\" 或 grep -q file）"
else
	ok "pipefail 脚本里「管道 grep -q」$g48_total ≤ 基线 $base_g48"
fi

printf '[类别门禁 G49 服务状态必须校验进程身份]\n'
# 类别（第三十九轮审计，中危）：status() 只 kill -0 判活——pidfile 残留且 PID
# 被无关进程复用时，start/status 都报「运行中」而端口无人监听。
# 必须是真正的 grep 命令（注释里也出现 cmdline 字样，只 grep 字面会被注释骗过）
if sed -n '/^status() {/,/^}/p' packaging/fpk/cmd/main 2>/dev/null | grep -qE 'cmdline.*\|.*grep -[a-z]*q|grep -[a-z]*q.*cmdline'; then
	ok "status 校验进程身份（cmdline 含 verify）"
else
	bad "status 只判进程存活，不校验身份（PID 复用时假「运行中」）"
fi

printf '[类别门禁 G50 配置读-改-写必须共用一把锁]\n'
# 类别（第四十一轮审计，中危）：AddBrowseRoot 的 Get→append→Replace 与设置页
# 保存各用一把锁，并发时后写者基于旧快照覆盖先写者（用户刚保存的设置静默回退）。
# v4.6.50：handlePasswordSetup/password 两处也要持锁——否则并发保存
# 会用旧快照整体覆盖，PasswordHash 被抹掉、鉴权回退 setup 模式。
g50_sites=$(grep -c 's.cfg.LockModify()' internal/web/server.go 2>/dev/null || echo 0)
if grep -q 'func (m \*Manager) LockModify' internal/config/config.go 2>/dev/null \
   && [ "${g50_sites:-0}" -ge 3 ] \
   && grep -A12 'func (m \*Manager) AddBrowseRoot' internal/config/config.go | grep -q 'modifyMu.Lock'; then
	ok "配置读-改-写共用 modifyMu（设置保存 + 两处密码设置 + AddBrowseRoot）"
else
	bad "配置读-改-写未共用一把锁（并发保存会 lost update）：server.go LockModify 站点数=${g50_sites:-0}"
fi

printf '[类别门禁 G51 门禁脚本本身必须能阻断]\n'
# 类别（第四十二轮审计，中危）：汇总 printf 与 [ "$fail" -eq 0 ] 曾埋在文件中部
# （G13 之后），G14–G50 在其后追加——脚本最后一条命令是 fi（恒退出 0），
# 任何门禁 FAIL 都不影响退出码，quick-check 的 if ! 与 CI 全部抓不到。
g51_tail=$(tail -6 scripts/check-gates-category.sh 2>/dev/null)
if printf '%s\n' "$g51_tail" | grep -q '^exit \$fail'; then
	ok "门禁脚本末尾 exit \$fail（FAIL 能真正阻断）"
else
	bad "门禁脚本没有以 exit \$fail 收尾（FAIL 只打印不阻断）"
fi

printf '[类别门禁 G52 长任务必须有暂停检查点]\n'
# 类别（第四十二轮审计，中危）：健康检测 worker 循环此前无任何暂停检查点——
# userPaused/ioAutoPaused 只在 waitIfPaused 里被认，runHealth 全文未调用，
# 「巡检期间磁盘忙自动让路」承诺不生效。转码让路等待循环同样要重查暂停。
# 必须是真的调用行（注释里也提到 waitIfPaused，只 grep 字面会被注释骗过——同 C57）
if sed -n '/worker := func(jobs <-chan string)/,/^	}/p' internal/engine/health.go 2>/dev/null | grep -qE '^[[:space:]]*e\.waitIfPaused\(ctx\)'; then
	ok "健康检测 worker 有暂停检查点"
else
	bad "健康检测 worker 无暂停检查点（暂停/让路承诺不生效）"
fi
if grep -A8 '磁盘让路（设计文档 18.0' internal/engine/transcode.go 2>/dev/null | grep -q 'waitIfPaused(taskCtx)'; then
	ok "转码让路等待循环内重查暂停"
else
	bad "转码让路等待循环不重查暂停（暂停被绕过）"
fi

printf '[类别门禁 G53 配置数值必须钳制（含宽松 Load 路径）]\n'
# 类别（第四十三轮，低危批量加固，中危边界）：poll_minutes/broken_auto_batch 等
# 数值配置此前只在 web 保存时钳制，手改 config.json 的越界值会原样进 Load 与
# /api/status，界面显示假设置。钳制必须落在 validateConfig 里（Load 与保存共用）。
if grep -q 'c.PollMinutes < 1 || c.PollMinutes > 1440' internal/config/validate.go 2>/dev/null && \
   grep -q 'c.BrokenAutoBatch < 1 || c.BrokenAutoBatch > 5000' internal/config/validate.go 2>/dev/null; then
	ok "配置数值钳制落在 validateConfig（Load 与保存共用）"
else
	bad "配置数值钳制不在 validateConfig（宽松 Load 路径会放过越界值）"
fi

printf '[类别门禁 G54 上架发布者/维护者身份固定 IVAI8605]\n'
# 类别（2026-12-04）：飞牛上架的应用发布者与维护者身份固定为 IVAI8605，除非特殊
# 情况并登记。写错会把包挂到错误身份下、审核认错发布者。
g54_m=$(sed -nE 's/^maintainer=(.*)$/\1/p' packaging/fpk/manifest 2>/dev/null | head -1 | tr -d '[:space:]')
g54_d=$(sed -nE 's/^distributor=(.*)$/\1/p' packaging/fpk/manifest 2>/dev/null | head -1 | tr -d '[:space:]')
if [ "$g54_m" = "IVAI8605" ] && [ "$g54_d" = "IVAI8605" ]; then
	ok "maintainer/distributor 均为 IVAI8605"
else
	bad "上架身份应为 IVAI8605（maintainer=$g54_m distributor=$g54_d）；特殊情况须在 AGENTS 登记"
fi

printf '[类别门禁 G55 cmd/main 不得在模块顶层删活 socket]\n'
# 类别（2026-12-04，真机抓到的生产 bug）：cmd/main 每 30s 被调一次 status，
# 模块顶层的 rm -f app.sock 会把运行中的活 socket 删掉，网关几十秒后失效。
# socket 准备（含 rm）必须在 start_process() 内，绝不在 case 分发之前。
sock_line=$(grep -n 'rm -f "${SOCKET_PATH}"' packaging/fpk/cmd/main 2>/dev/null | head -1 | cut -d: -f1)
start_line=$(grep -n '^start_process()' packaging/fpk/cmd/main 2>/dev/null | head -1 | cut -d: -f1)
if [ -n "$sock_line" ] && [ -n "$start_line" ] && [ "$sock_line" -gt "$start_line" ]; then
	ok "socket 清理在 start_process 内（status/stop 不会误删活 socket）"
else
	bad "socket 清理在模块顶层或缺失（fnOS 每 30s status 会删掉活 socket）：sock_line=$sock_line start_line=$start_line"
fi

printf '[类别门禁 G56 网关子路径：服务端剥前缀 + 前端 API 带 base]\n'
# 类别（2026-12-04 真机 404）：统一网关转发的是带 /app/verify 前缀的完整路径，
# 应用若不自剥 → 404；前端若用绝对 /api → 浏览器绕过网关前缀请求根域 → 404。
if grep -q 'gatewayHandler("/app/verify"' main.go 2>/dev/null && \
   grep -q 'func gatewayHandler' main.go 2>/dev/null; then
	ok "服务端 unix handler 剥 /app/verify 前缀"
else
	bad "服务端未剥网关前缀（/app/verify/... 会 404）"
fi
if grep -q '__API_BASE__' internal/web/ui/helper.js 2>/dev/null && \
   grep -q 'function apiURL' internal/web/ui/helper.js 2>/dev/null && \
   grep -q 'fetch(apiURL(url)' internal/web/ui/helper.js 2>/dev/null; then
	ok "前端 apiURL 前缀机制存在且中央 api() 使用"
else
	bad "前端缺 apiURL/__API_BASE__（网关下 /api 会绕过前缀）"
fi

printf '[类别门禁 G70 界面文案规范]\n'
# 类别（2026-12-14 文案专项）：内部术语泄漏（受管卷/扫描根/子树）、文案带内部版本号、
# 同一件事两种说法（密码「8 位」vs「8 个字符」）、旧称「垃圾箱」、提示数目与实际不符。
if python3 scripts/check-copy.py > /tmp/g70-copy.log 2>&1; then
	ok "文案规范：0 处违规（含术语表必须写清「扫描目录 = 文件夹」）"
else
	bad "文案违规：
$(grep '违规' /tmp/g70-copy.log | head -5)"
fi

printf '[类别门禁 G68 持锁期间不得做慢操作]\n'
# 类别（2026-12-14 自检）：锁内做网络/磁盘/外部进程/休眠，会把并发请求串行阻塞。
# 当天两处实例：授权清单查询在 discoverMu 锁内调宿主 API（缓存过期即卡住状态栏/目录树/概览）；
# 转码编码器探测在 tq.mu 锁内跑 ffmpeg（最长 45 秒，期间进度不更新）。
if python3 scripts/lock-io.py > /tmp/g68-lockio.log 2>&1; then
	ok "锁内慢操作：0 处违规（白名单 $(grep -c '放行' /tmp/g68-lockio.log || true) 处已说明）"
else
	bad "锁内慢操作违规（并发请求会被串行阻塞）：
$(grep '违规' /tmp/g68-lockio.log | head -5)"
fi

printf '[类别门禁 G67 交付包必须签名]\n'
# 类别（2026-12-14 立规）：证书就绪却产出未签名包，下游门禁不查签名 → 未签名包被当可交付物
# 交出去（当天真发生过：4.9.16 首批未签名，靠人看构建输出才该发现，却没看）。
# 断言：证书就绪时，dist/ 里最新的 fpk 必须含 META-INF/signature.json。
if fnpack cert status 2>/dev/null | grep -q 'is ready'; then
	_latest_fpk=$(ls -t dist/*.fpk 2>/dev/null | head -1)
	if [ -z "$_latest_fpk" ]; then
		ok "证书就绪，但 dist/ 还没有包（跳过签名检查）"
	elif tar -tf "$_latest_fpk" 2>/dev/null | grep -q '^META-INF/signature.json$'; then
		ok "最新产物已签名：$(basename "$_latest_fpk")"
	else
		bad "最新产物未签名：$_latest_fpk（证书已就绪，重跑 scripts/build-fpk.sh）"
	fi
else
	ok "未检测到开发者证书，跳过签名检查（仅本地调试包）"
fi

printf '[类别门禁 G66 写请求守卫必须处理统一网关]\n'
# 类别（2026-12-14 立规，源头是上架审核 403）：飞牛统一网关会改写 Host，
# 写请求若只按 Origin==Host 判同源，网关下全部 403（添加目录/设密码/启扫描都挂）。
# 断言：csrf 逻辑里必须有网关连接分支（IsGatewayConn），且 CSRF 单测存在。
if grep -q "gatewayWriteAllowed" internal/web/csrf.go 2>/dev/null \
	&& grep -q "func TestCSRFGuardGatewayConn" internal/web/csrf_gateway_test.go 2>/dev/null; then
	# 单跑那条回归：只靠 grep 挡不住「分支被改成 if false」，跑一遍才作数
	if GOOS=linux GOCACHE="${GOCACHE:-$(pwd)/cache/gocache}" go test ./internal/web/ -run '^TestCSRFGuardGatewayConn$' -count=1 >/dev/null 2>&1; then
		ok "写请求守卫有网关分支，且 CSRF 网关回归用例通过"
	else
		bad "CSRF 网关回归用例失败：网关下写请求会被 403「跨站写请求已被拒绝」"
	fi
else
	bad "写请求守卫缺少统一网关分支（或单测被删）：网关下会 403「跨站写请求已被拒绝」"
fi

printf '[类别门禁 G65 前端 /api 请求必须带网关前缀]\n'
# 类别（2026-12-12 立规，源头是真机 404）：页面经飞牛统一网关在 /app/verify 下打开时，
# 裸写 fetch('/api/...') 会打到 NAS 根、被网关回 404 —— 新建查重第 2 步目录树整块
# 「加载目录失败：加载失败(404)」，而走 api() 的设置页弹窗同一份数据却正常。
# 两条断言：
#   ① 不允许出现 `fetch('/api...')` 这种字面量（必须 apiURL() 包装）；
#   ② `fetch(` 调用点总数只降不升（基线 7）——新增请求一律用 api()/apiURL()，
#      这样哪怕换个写法把字面量藏进变量，也过不了这条数量门禁。
_g65_lit=$(grep -nE "fetch\(['\"]/api" internal/web/ui/*.js 2>/dev/null \
	| grep -vE "^[^:]+:[0-9]+:[[:space:]]*//" || true)
_g65_cnt=$(grep -rhoE "\bfetch\(" internal/web/ui/*.js 2>/dev/null | wc -l | tr -d ' ')
_g65_base=7
if [ -n "$_g65_lit" ]; then
	bad "前端存在裸 fetch('/api...')（网关下会 404，必须用 apiURL() 包装）：
$_g65_lit"
else
	ok "ui/*.js 无裸 fetch('/api...') 字面量"
fi
if [ "${_g65_cnt:-0}" -gt "$_g65_base" ]; then
	bad "fetch() 调用点从 $_g65_base 涨到 $_g65_cnt：新增请求请用 api()/apiURL()（可用 GOCACHE 无关的 grep -rn 'fetch(' 自查）"
elif [ "${_g65_cnt:-0}" -lt "$_g65_base" ]; then
	ok "fetch() 调用点 ${_g65_cnt} 个（低于基线 $_g65_base，可下调 gate 里的 _g65_base）"
else
	ok "fetch() 调用点 ${_g65_cnt} 个，未超基线 $_g65_base"
fi
# ③ 行级配对：fetch(...) 的实参必须是 apiURL(...)，或是一个「几行内由 apiURL 赋值」的变量。
# 前两条挡不住 `const url='/api/x'; fetch(url)` 这种形状——本轮 404 就是这么写的：
# 字面量没进 fetch 括号、调用点也没增加，两条断言全绿。2026-12-12 审查指出后补上。
_g65_pair=$(python3 - <<'G65PY' 2>/dev/null
import glob
import re
import sys

bad = []
for f in glob.glob("internal/web/ui/*.js"):
    try:
        lines = open(f, encoding="utf-8").read().split("\n")
    except OSError:
        continue
    for i, line in enumerate(lines, 1):
        if line.strip().startswith("//") or line.strip().startswith("*"):
            continue
        for m in re.finditer(r"(?<![\w$])fetch\(", line):
            rest = line[m.end():]
            if rest.lstrip().startswith("apiURL("):
                continue
            # fetch(url)：允许，前提是上文 8 行内有 apiURL(...) 赋值
            var = re.match(r"\s*([A-Za-z_$][\w$]*)\s*[,)]", rest)
            if var:
                window = "\n".join(lines[max(0, i - 9):i - 1])
                if "apiURL(" in window:
                    continue
            bad.append("%s:%d: %s" % (f, i, line.strip()[:90]))
for b in bad:
    print(b)
G65PY
)
if [ -n "$_g65_pair" ]; then
	bad "fetch() 的实参不是 apiURL(...) 且上文没有 apiURL 赋值（网关下可能 404）：
$_g65_pair"
else
	ok "fetch() 实参均经 apiURL()（或上文由 apiURL 赋值的变量）"
fi

printf '[类别门禁 G57 卸载可选删数据=默认保留+路径守护]\n'
# 类别（2026-12-04）：卸载页新增「删除应用数据」可选项，但默认必须保留、删除仅限 @appdata/verify。
# v4.9.11：字段语义翻转为正向 wizard_keep_data（initValue=true = 保留）。真机截图证实
# 旧字段 wizard_purge_data（initValue=false）会被飞牛渲染成「打开」状态，用户看着勾上、
# 提交的却是 false。两种字段都接受，但都必须落在「默认保留」这条不变量上。
_g57_field=""
_g57_init=""
if [ -f packaging/fpk/wizard/uninstall ]; then
	_g57_field=$(python3 - <<'G57PY' 2>/dev/null || true
import json
try:
    w = json.load(open("packaging/fpk/wizard/uninstall"))
except Exception:
    raise SystemExit(0)
for step in w:
    for it in step.get("items", []):
        f = str(it.get("field", ""))
        if f in ("wizard_keep_data", "wizard_purge_data"):
            print(f + "|" + str(it.get("initValue", "")).strip().lower())
            raise SystemExit(0)
G57PY
)
fi
case "$_g57_field" in
	wizard_keep_data\|true) ok "wizard/uninstall 用正向字段 wizard_keep_data，默认勾选=保留数据" ;;
	wizard_purge_data\|false|wizard_purge_data\|0) ok "wizard/uninstall 用 wizard_purge_data，默认值=保留数据（false / 0）" ;;
	wizard_keep_data\|*|wizard_purge_data\|*)
		bad "卸载向导的删数据选项默认值不安全（${_g57_field}）：keep_data 必须 true，purge_data 必须 false/0" ;;
	*) bad "缺 wizard/uninstall，或没有 wizard_keep_data / wizard_purge_data 字段" ;;
esac
if grep -qE 'wizard_(keep|purge)_data' packaging/fpk/cmd/uninstall_init 2>/dev/null && \
   grep -q '\*/@appdata/verify' packaging/fpk/cmd/uninstall_init 2>/dev/null; then
	ok "uninstall_init 读向导变量且路径守护到 @appdata/verify"
else
	bad "uninstall_init 未读向导变量或缺 @appdata/verify 路径守护"
fi

printf '[类别门禁 G58 分层鉴权后 UI 文案不得说过时口径]\n'
# 类别（2026-12-04）：v4.8.5 改为分层鉴权（网关管理员免密），但概览/设置/登录页
# 文案仍写「局域网内打开页面需要先输入密码」——语义变了文案没跟，用户看到的是假信息。
if grep -q "局域网内打开页面需要先输入密码" internal/web/ui/view.js 2>/dev/null; then
	bad "概览页仍写「局域网内打开页面需要先输入密码」（v4.8.5 起网关管理员免密）"
else
	ok "概览页访问密码文案已按分层鉴权更新"
fi
if grep -q "只监听安装时选定的一个 HTTP 端口" internal/web/ui/modal.js 2>/dev/null; then
	bad "权限说明仍写「只监听一个 HTTP 端口」（v4.8.0 起走统一网关）"
else
	ok "权限说明网络模型文案已更新"
fi
if grep -q "已设置，打开页面要先输入密码" internal/web/ui/settings.js 2>/dev/null; then
	bad "设置页状态仍写「打开页面要先输入密码」"
else
	ok "设置页访问密码状态文案已更新"
fi

printf '[类别门禁 G59 干净机状态：引导绑实例 + 概览高亮 + setup 文案分支]\n'
# 类别（2026-12-04 干净机实测，C71/C73）：①引导标记 localStorage 若不带实例 ID，
# 干净机重装（数据目录清空）后标记残留 → 引导永远不弹；②boot 直渲概览绕过 syncNavActive
# → 左侧「概览」不高亮；③setup 态按 required=true 误报「已启用访问密码」。
if grep -q "setOnboardInstance" internal/web/ui/app.js 2>/dev/null && grep -q "verify.onboarded." internal/web/ui/onboarding.js 2>/dev/null; then
	ok "首次引导标记已绑定服务端实例 ID"
else
	bad "首次引导标记未绑定实例 ID（干净机重装后引导不重弹）"
fi
if grep -q "syncNavActive('overview')" internal/web/ui/app.js 2>/dev/null; then
	ok "首屏概览页左侧导航高亮已同步"
else
	bad "首屏概览页未同步导航高亮"
fi
if grep -q "auth.mode !== 'setup'" internal/web/ui/view.js 2>/dev/null; then
	ok "setup 态不再显示「已启用访问密码」"
else
	bad "setup 态仍误报「已启用访问密码」"
fi


printf '[类别门禁 G60 硬件探测必须实跑设备，不能只凭 -hwaccels]\n'
# 类别（2026-12-10，C74）：ffmpeg -hwaccels 是编译期能力清单，飞牛通版 ffmpeg 在任何
# 机器上都列 qsv；旧探测据此判「有核显」，N 卡/AMD 机器上每抽一帧先失败一次。
if grep -q 'init_hw_device' internal/video/gpu.go 2>/dev/null; then
	ok "探测按设备实跑（-init_hw_device）验证后端"
else
	bad "探测仍以 -hwaccels 判据为主（非 Intel 机器会误报 qsv）"
fi
if grep -q '"-hwaccels"' internal/video/video.go 2>/dev/null; then
	bad "video.go 仍在探测里读 -hwaccels 当判据"
else
	ok "探测不再把 -hwaccels 当判据"
fi

printf '[类别门禁 G61 渲染节点用 glob 枚举，禁写死节点号]\n'
# 类别（同上）：双 GPU 机器上节点号由内核按注册顺序分配，第三块卡可能是 renderD130；
# 写死 128/129 且先到先得会选到错的那块卡。
if grep -q 'renderD\*' internal/video/gpu.go 2>/dev/null; then
	ok "渲染节点用 glob 枚举"
else
	bad "渲染节点未用 glob 枚举（多卡/三卡会漏或选错）"
fi
if grep -q 'renderD128", "/dev/dri/renderD129' internal/video/video.go 2>/dev/null; then
	bad "video.go 仍写死 renderD128/129 两个候选"
else
	ok "探测不再写死节点号"
fi
if grep -q 'vendor' internal/video/gpu.go 2>/dev/null && grep -q 'kindOfVendor' internal/video/gpu.go 2>/dev/null; then
	ok "按设备厂商配对后端（不跨厂商误配）"
else
	bad "未按设备厂商配对后端"
fi

printf '[类别门禁 G62 显卡状态与文案四档，禁统称「核显」]\n'
# 类别（同上）：状态不下发后端名，前端只能按「有没有核显」二分，N 卡用户看到
# 「机器有核显但用不上」这类错误提示。
if grep -q '"gpu_backend"' internal/web/server.go 2>/dev/null && grep -q '"gpu_devices"' internal/web/server.go 2>/dev/null; then
	ok "状态接口下发 gpu_backend / gpu_devices"
else
	bad "状态接口未下发显卡后端信息"
fi
if grep -q "backend === 'cuda'" internal/web/ui/settings.js 2>/dev/null && grep -q "NVIDIA 显卡硬解" internal/web/ui/settings.js 2>/dev/null; then
	ok "设置页按 cuda/qsv/vaapi 分支出文案"
else
	bad "设置页仍是「有没有核显」二分文案"
fi
if grep -q 'hevc_nvenc' internal/engine/transcode.go 2>/dev/null; then
	ok "转码候选链包含 NVENC"
else
	bad "转码没有 NVENC 路径（N 卡机器只能软编）"
fi

printf '[类别门禁 G63 代码体量只降不升]\n'
# 类别（2026-12-11，C75）：单文件 2700 行、单函数 436 行后，一次改动的影响面无法靠
# 阅读判断，维护成本随体量超线性上升。规则与基线见 scripts/check-size.py 与
# scripts/size-baseline.txt：基线内允许变小，禁止新增超标或让已有超标项变大。
PY_SIZE=""
# 与 build-fpk.sh 同款：python3 优先，Windows 上退回 python（G11 要求两个名字都显式探测）
if command -v python3 >/dev/null 2>&1; then PY_SIZE=python3; fi
if [ -z "$PY_SIZE" ] && command -v python >/dev/null 2>&1; then PY_SIZE=python; fi
if [ -n "$PY_SIZE" ]; then
	if size_out=$("$PY_SIZE" scripts/check-size.py 2>&1); then
		ok "体量基线内未增长：$(printf '%s' "$size_out" | head -1 | sed 's/^体量门禁 PASS：//')"
	else
		bad "有文件/函数超出体量基线（只降不升）"
		printf '%s\n' "$size_out" | sed -n '2,5p'
	fi
else
	ok "SKIP 无 python3/python，跳过体量门禁（Windows 本机）"
fi

printf '[类别门禁 G64 发布文案与版本脱节]\n'
# 类别（2026-12-11，C76）：manifest 的 changelog= 就是应用中心「本次更新」给用户看的文案。
# 历史缺陷：只改 version= 不改 changelog 正文 → 用户看到旧说明（G7 只查前缀 vX.Y.Z 形态，
# 正文有没有换过一句都不管；一段旧文案可以跟着版本号一路复制下去）。
# 判定：
#   1) 版本对齐（**与 G7 合进同一条，不另设 G65**）：changelog 行的首个 token 必须是 v<version=>
#      的值，正文以它为锚点。只在失败时报，成功不重复打 PASS——版本一致性本体由 G7 断言。
#      注：需求里的「正文（去前缀后）必须含 vX.Y.Z」在真实文案里版本只出现在前缀，
#      去掉前缀再要求含版本必然恒 FAIL；语义与 G7 完全重合，故合并而非复制断言。
#   2) 正文（去掉 vX.Y.Z 前缀后）长度 ≥ 80 字符：防「只写版本号」「一句『优化体验』」凑数。
#      按字符数（LC_ALL=C.UTF-8 + wc -m），不按字节——中文 3 字节，按字节等于放宽 3 倍。
#   3) 正文必须与上一版正文逐字不同：上一版 = 最近一个改过该文件的提交的父提交。
#      无 git / 浅克隆 / 取不到历史 / 文件无历史 → SKIP 并说明原因（不误报 FAIL，也不静默通过）。
#   4) CHANGELOG.md 必须有 `## vX.Y.Z` 段落且段内至少一条 `- ` 列表项（防空壳版本段）。
MANIFEST=packaging/fpk/manifest
g64_ver=$(sed -n 's/^version=//p' "$MANIFEST" 2>/dev/null | head -1)
g64_line=$(sed -n 's/^changelog=//p' "$MANIFEST" 2>/dev/null | head -1 | tr -d '\r')
g64_pre=$(printf '%s' "$g64_line" | awk '{print $1}')
g64_body=$(printf '%s' "$g64_line" | sed 's/^v[0-9][0-9.]*[[:space:]]*//' | sed 's/[[:space:]]*$//')

if [ -z "$g64_ver" ]; then
	bad "manifest 没有 version=，无法核对「本次更新」文案"
elif [ -z "$g64_line" ]; then
	bad "manifest 没有 changelog= 行（应用中心「本次更新」会显示空）"
elif [ -z "$g64_body" ]; then
	bad "manifest 的 changelog 只有版本号没有正文（用户看到「v$g64_ver」一句话）"
else
	# 1) 版本对齐（与 G7 同源，失败才报）
	if [ "$g64_pre" != "v$g64_ver" ]; then
		bad "changelog 正文与版本对不上：行首是 $g64_pre，version= 是 v$g64_ver"
	fi
	# 2) 正文长度 ≥ 80 字符
	g64_len=$(printf '%s' "$g64_body" | LC_ALL=C.UTF-8 wc -m | tr -d ' ')
	if [ "${g64_len:-0}" -ge 80 ]; then
		ok "更新介绍正文 ${g64_len} 字符（≥80，版本 v$g64_ver）"
	else
		bad "更新介绍正文太短（${g64_len:-0} 字符 < 80）：只写版本号或一句空话凑数，用户看不到这版改了什么"
	fi
	# 3) 正文必须与上一版不同（无 git/浅克隆/无历史 → SKIP）
	g64_skip=""
	if ! command -v git >/dev/null 2>&1; then
		g64_skip="本机没有 git"
	elif ! git rev-parse --git-dir >/dev/null 2>&1; then
		g64_skip="当前目录不是 git 仓库（源码包/导出目录）"
	elif [ "$(git rev-parse --is-shallow-repository 2>/dev/null)" = "true" ]; then
		g64_skip="浅克隆（shallow），取不到上一版 manifest"
	else
		g64_head=$(git log -n 1 --format=%H -- "$MANIFEST" 2>/dev/null)
		if [ -z "$g64_head" ]; then
			g64_skip="manifest 还没有提交历史"
		else
			g64_par=$(git rev-parse -q --verify "$g64_head^" 2>/dev/null)
			if [ -z "$g64_par" ]; then
				g64_skip="manifest 首次提交没有父提交，无上一版可比较"
			elif ! g64_prevfile=$(git show "$g64_par:$MANIFEST" 2>/dev/null); then
				g64_skip="git show ${g64_par:0:7}:$MANIFEST 取不到上一版文件"
			else
				g64_prev=$(printf '%s\n' "$g64_prevfile" | sed -n 's/^changelog=//p' | head -1 | tr -d '\r' \
					| sed 's/^v[0-9][0-9.]*[[:space:]]*//' | sed 's/[[:space:]]*$//')
				g64_prevdesc=$(git log -n 1 --format='%h %s' "$g64_par" 2>/dev/null)
				if [ -z "$g64_prev" ]; then
					ok "上一版（${g64_prevdesc}）没有 changelog 正文，本版正文为新增"
				elif [ "$g64_body" = "$g64_prev" ]; then
					bad "更新介绍没随版本变化：正文与上一版（${g64_prevdesc}）逐字相同，用户看到的还是旧说明"
				else
					ok "更新介绍已随版本变化（与上一版 ${g64_prevdesc} 不同）"
				fi
			fi
		fi
	fi
	if [ -n "$g64_skip" ]; then
		skip "无法比较上一版更新介绍：$g64_skip（正文长度与内容仍已检查，交发版机/CI 复核）"
	fi
	# 4) CHANGELOG 版本段必须存在且有列表项
	if awk -v h="## v$g64_ver" '
		index($0, h) == 1 {
			if (substr($0, length(h) + 1, 1) ~ /^[0-9.]$/) next
			insec = 1; next
		}
		insec && /^## / { exit }
		insec && /^- / { found = 1; exit }
		END { exit(found ? 0 : 1) }' CHANGELOG.md 2>/dev/null; then
		g64_has=1
	else
		g64_has=0
	fi
	if grep -qF "## v$g64_ver" CHANGELOG.md 2>/dev/null; then
		if [ "$g64_has" = "1" ]; then
			ok "CHANGELOG.md 有 ## v$g64_ver 段落且含至少一条 - 列表项"
		else
			bad "CHANGELOG.md 的 ## v$g64_ver 段落是空壳（没有 - 列表项，用户看不到这版改了什么）"
		fi
	else
		bad "CHANGELOG.md 缺少 ## v$g64_ver 段落"
	fi
fi

printf '\n按类别门禁：%d 项通过，%d 项失败\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
exit $fail
