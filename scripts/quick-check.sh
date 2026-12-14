#!/usr/bin/env bash
# 本地快速门禁：格式、跨平台 vet、前端语法、按改动选包测试、文档断言，一次跑完。
# 输出压缩到 20 行内，失败才展开末尾日志。全量 -race / lint 由 CI 负责。
#
# 用法：
#   bash scripts/quick-check.sh                # 只测工作区改动涉及的包
#   bash scripts/quick-check.sh --all          # 测本机可编译的全部包（发版前用）
#   bash scripts/quick-check.sh ./internal/store ./internal/config
#
# 纯前端改动（ui/*.js、styles.css、index.html）不会有 Go 包被选中，
# 此时真正起作用的检查是 [前端语法] 的 node --check 与 [文档断言]。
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

pass=0
fail=0
ok() { pass=$((pass + 1)); printf '  PASS  %s\n' "$*"; }
bad() { fail=$((fail + 1)); printf '  FAIL  %s\n' "$*"; }

# 由改动过的 .go 文件推导包路径；根目录文件映射为 ./
changed_pkgs() {
	{ git diff --name-only; git diff --cached --name-only; git ls-files --others --exclude-standard; } \
		| grep -E '\.go$' | sort -u \
		| awk '{
			if (index($0, "/") == 0) { print "./"; next }
			p = $0
			sub(/\/[^/]+$/, "", p)
			print "./" p
		}' | sort -u
}

# 是否存在非 Go 的工作区改动（前端 / 文档 / 配置）。
# 纯前端改动时 changed_pkgs 为空，不能就这样打印「未检测到改动」了事。
has_non_go_changes() {
	{ git diff --name-only; git diff --cached --name-only; git ls-files --others --exclude-standard; } \
		| grep -vE '\.go$' | grep -q .
}

echo "[格式]"
# 已跟踪 + 新增未跟踪的 Go 文件都要检查，否则新文件能绕过 gofmt。
unformatted=$({ git ls-files '*.go'; git ls-files --others --exclude-standard '*.go'; } | sort -u | xargs -r gofmt -l 2>/dev/null)
if [ -z "$unformatted" ]; then
	ok "gofmt 无未格式化文件"
else
	bad "gofmt 发现未格式化文件（前 10 个）"
	printf '%s\n' "$unformatted" | head -10
fi

echo "[静态检查]"
if vet_out=$(GOOS=linux GOARCH=amd64 go vet ./... 2>&1); then
	ok "GOOS=linux go vet ./..."
else
	bad "go vet 失败（末尾 15 行）"
	printf '%s\n' "$vet_out" | tail -15
fi

echo "[golangci-lint]"
# CI 用的是 github.com/golangci/golangci-lint-action（version: latest），本地 quick-check 以前不跑它，
# 于是出现「本地全绿、CI 红」：2026-12-14 一次 errcheck/gosec/unused 共 4 条就是这么漏的。
# 这里在本地有二进制时按同一份 .golangci.yml 跑；没有就明确 SKIP（不假装通过）。
LINT_BIN=""
if command -v golangci-lint >/dev/null 2>&1; then
	LINT_BIN=$(command -v golangci-lint)
elif [ -x cache/bin/golangci-lint ]; then
	LINT_BIN="$PWD/cache/bin/golangci-lint"
fi
if [ -z "$LINT_BIN" ]; then
	echo "  SKIP  未找到 golangci-lint（装法：go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest），CI 仍会跑"
else
	if lint_out=$(GOLANGCI_LINT_CACHE="${GOLANGCI_LINT_CACHE:-$PWD/cache/golangci-cache}" "$LINT_BIN" run --timeout 5m 2>&1); then
		ok "golangci-lint（$("$LINT_BIN" version 2>/dev/null | head -1 | awk '{print $4}')）"
	else
		bad "golangci-lint 失败（末尾 15 行）"
		printf '%s\n' "$lint_out" | tail -15
	fi
fi

echo "[前端语法]"
# 前端零构建，没有打包阶段的语法检查；只有 node --check 能在本地拦住拼写、括号、非法语法。
# 纯前端改动时这是唯一真正执行到的代码检查，所以不看有没有改动，一律全量检查 ui/*.js。
if ! command -v node >/dev/null 2>&1; then
	echo "  SKIP  未找到 node，前端语法未检查（CI 也不覆盖这项）"
else
	js_bad=""
	for f in internal/web/ui/*.js; do
		[ -f "$f" ] || continue
		node --check "$f" >/dev/null 2>&1 || js_bad="$js_bad $f"
	done
	if [ -z "$js_bad" ]; then
		ok "node --check 通过（internal/web/ui/*.js）"
	else
		bad "node --check 失败：$js_bad"
	fi
fi

echo "[前端类型]"
# v4.0.0：tsc --noEmit 只做类型检查，不产出运行时代码，产物仍是原生 JS。
# 目的是让「后端改了响应字段名 → 前端还在用旧字段」在提交前就被发现，
# 而不是等运行时被 `|| []` 静默兜底成空列表。
#
# TS2339（属性不存在）要分两种看：
#   - DOM 相关（HTMLElement/Element 上取 el.value / el.checked / el.offsetHeight）：
#     getElementById 的返回类型没有收窄到具体元素类型，是已知噪音，不阻断；
#   - 其它（响应 struct 上取 r.disabled 这类不存在的字段）：
#     是真错误，必须阻断。
# 所以不能整类豁免 TS2339，只豁免「报错文本里出现 DOM 类型名」的。
if ! command -v node >/dev/null 2>&1; then
	echo "  SKIP  未找到 node，前端类型未检查"
elif [ ! -x node_modules/.bin/tsc ]; then
	echo "  SKIP  未安装 TypeScript（npm install），前端类型未检查"
else
	ts_out=$(node_modules/.bin/tsc --noEmit 2>&1)
	# DOM 噪音的判定：报错行里出现 DOM 元素类型名（HTMLElement / Element / HTML*Element 等）。
	# 这类错误来自 getElementById 返回类型没收窄到具体元素类型，与响应契约无关。
	# 其它 TS2339（比如响应 struct 上取不存在的字段）是真错误，必须阻断。
	# 已知 DOM 噪音：getElementById / 事件回调的返回类型没有收窄到具体元素，
	# 在 HTMLElement / Element / EventTarget / Window / Event / Error / Node 上取
	# value / checked / dataset / closest / status 这类属性会报 TS2339。
	# 这与「响应契约」无关，豁免；其余 TS2339（响应 struct 上取不存在的字段）必须阻断。
	dom_pat="on type '[^']*(HTMLElement|Element|HTML[A-Za-z]+Element|EventTarget|Event|Node|Window|Error)[^']*'"
	ts_dom=$(printf '%s\n' "$ts_out" | grep -E "error TS" | grep -E "$dom_pat" || true)
	ts_bad=$(printf '%s\n' "$ts_out" | grep -E "error TS" | grep -vE "$dom_pat" || true)
	if [ -z "$ts_bad" ]; then
		dom_n=$(printf '%s\n' "$ts_dom" | grep -c "error TS" || true)
		ok "tsc --noEmit 通过（已知 DOM 噪音 $dom_n 处已豁免，无其它类型错误）"
	else
		bad "tsc --noEmit 失败："
		printf '%s\n' "$ts_bad" | head -15
	fi
fi

echo "[类型契约同步]"
# v4.0.0：前端类型声明由 tools/gen_types.py 从 Go 的 json tag 生成。
# 后端改了响应字段却忘了重新生成前端类型 → 这里报错。
# 出现不一致时运行：python3 tools/gen_types.py（Windows 上通常只有 python，需同时识别）
PY=""
if command -v python3 >/dev/null 2>&1; then
	PY=python3
elif command -v python >/dev/null 2>&1; then
	PY=python
fi
if [ -z "$PY" ]; then
	echo "  SKIP  未找到 python3/python，类型契约同步未检查"
elif [ ! -f tools/gen_types.py ]; then
	echo "  SKIP  未找到 tools/gen_types.py"
else
	# 临时日志放系统盘外（2026-11-20：/tmp 所在系统盘仅 32G）
	GENTYPES_LOG="${TMPDIR:-$(pwd)/cache}/verify-gen-types.log"
	if "$PY" tools/gen_types.py --check >"$GENTYPES_LOG" 2>&1; then
		ok "webtypes/types.d.ts 与后端响应契约一致"
	else
		bad "webtypes/types.d.ts 与后端响应契约不一致："
		head -3 "$GENTYPES_LOG"
		echo "        修复：$PY tools/gen_types.py"
	fi
fi

echo "[按类别门禁]"
# 把已发现的缺陷类别固化成自动检查（契约具名 struct、解码错误统一、吞错指标只降不升、
# 配置字段状态视图覆盖、版本五处一致）。设计见 docs/开发门禁-按类别.md。
if ! [ -f scripts/check-gates-category.sh ]; then
	echo "  SKIP  未找到 scripts/check-gates-category.sh"
elif g_out=$(bash scripts/check-gates-category.sh 2>&1); then
	ok "$(printf '%s\n' "$g_out" | tail -1)"
else
	bad "按类别门禁失败"
	printf '%s\n' "$g_out" | grep -E 'FAIL|类别门禁：' | head -20
fi

echo "[单元测试]"
pkgs=()
if [ "${1:-}" = "--all" ]; then
	mapfile -t pkgs < <(go list ./...)
elif [ $# -gt 0 ]; then
	pkgs=("$@")
else
	mapfile -t pkgs < <(changed_pkgs)
fi

if [ ${#pkgs[@]} -eq 0 ]; then
	if [ "${1:-}" = "--all" ]; then
		echo "  SKIP  未能列出可测试的包（检查 go list 输出）"
	elif has_non_go_changes; then
		echo "  SKIP  无 Go 改动（本次为前端/文档改动，已由[前端语法]与[文档断言]覆盖）"
	else
		echo "  SKIP  未检测到改动（可传 --all 或指定包）"
	fi
else
	for p in "${pkgs[@]}"; do
		# Windows 下依赖 syscall.Stat_t 的包无法编译测试，静默跳过并交给 CI
		compile_out=""
		if ! compile_out=$(go test -run '^$' "$p" 2>&1); then
			# v4.6.19：只有非 linux 主机 + 已知平台原因才 SKIP；其余（包名笔误、
			# GOCACHE 不可写、init panic）一律失败，不能再「一个测试没跑却全绿」。
			# v4.6.20：GOOS 是「目标」平台（本仓要求 vet 带 GOOS=linux），
			# 宿主判断必须用 GOHOSTOS；包目录已被删除时提示「跳过」而不是「无法构建」。
			host_goos=$(go env GOHOSTOS 2>/dev/null || echo unknown)
			if [ ! -d "${p#./}" ]; then
				printf '  SKIP  %s（包目录已删除）\n' "$p"
				continue
			fi
			if [ "$host_goos" != "linux" ] && printf '%s' "$compile_out" | grep -qE 'Stat_t|syscall|exec format error'; then
				printf '  SKIP  %s（本机无法编译，交给 CI linux）\n' "$p"
				continue
			fi
			bad "$p 无法构建（末尾 20 行）"
			printf '%s\n' "$compile_out" | tail -20
			continue
		fi
		if out=$(go test -count=1 "$p" 2>&1); then
			ok "$p"
			continue
		fi
		# 非 linux 主机（本项目产物只跑 linux）：把 scripts/platform-noise.txt 登记的
		# 平台差异测试按 SKIP 处理，避免 Windows 的路径分隔符/权限位差异被当成代码 bug
		# 反复「修」；清单外的失败仍照常阻断。清单本身由按类别门禁 G10 校验。
		fails=$(printf '%s\n' "$out" | sed -n 's/^--- FAIL: \([A-Za-z0-9_]*\).*/\1/p' | sort -u)
		noise_ok=0
		if [ "$(go env GOOS 2>/dev/null)" != "linux" ] && [ -n "$fails" ] && [ -f scripts/platform-noise.txt ]; then
			noise_ok=1
			for t in $fails; do
				grep -qE "^${t}([[:space:]]|$)" scripts/platform-noise.txt || noise_ok=0
			done
		fi
		if [ "$noise_ok" -eq 1 ]; then
			printf '  SKIP  %s（仅平台差异失败：%s；以 CI linux 为准）\n' "$p" "$(echo $fails)"
		else
			bad "$p（末尾 20 行）"
			printf '%s\n' "$out" | tail -20
		fi
	done
fi

echo "[打包脚本回归]"
# packaging/fpk/cmd 下的 shell 钩子（install_callback 改 GRUB、main 启停）不经过 Go 测试，
# 只能在 shell 层回归：用临时目录 + 假 update-grub/假 verify 跑真实脚本。
# v4.6.19：回归脚本缺失要报失败——此前 continue 掉，两个脚本都没了也显示「通过」。
pk_fail=""
pk_missing=""
pk_ran=0
for t in packaging/fpk-tests/test_install_callback.sh packaging/fpk-tests/test_main.sh packaging/fpk-tests/test_uninstall_purge.sh; do
	if [ ! -f "$t" ]; then
		pk_missing="$pk_missing $t"
		continue
	fi
	pk_ran=$((pk_ran + 1))
	if ! bash "$t" >/dev/null 2>&1; then
		pk_fail="$pk_fail $t"
	fi
done
if [ -n "$pk_missing" ]; then
	bad "缺少打包回归脚本：$pk_missing"
elif [ -n "$pk_fail" ]; then
	bad "packaging/fpk/cmd 钩子回归失败：$pk_fail"
	for t in $pk_fail; do bash "$t" 2>&1 | grep -E 'FAIL|回归：' | head -5; done
elif [ "$pk_ran" -eq 0 ]; then
	bad "打包回归脚本一个都没执行"
else
	ok "packaging/fpk/cmd 钩子回归通过（install_callback / main）"
fi

echo "[文档断言]"
if doc_out=$(bash scripts/check-agents-md.sh 2>&1); then
	ok "$(printf '%s\n' "$doc_out" | tail -1)"
else
	bad "check-agents-md.sh 失败"
	printf '%s\n' "$doc_out" | grep -E 'FAIL|结果' | head -20
fi

echo "[公开把关]"
# 防「关键信息泄漏」（内网地址、本机路径、令牌、账号…），不防路径写法。
# 放行清单在 .public-safety-allow，每条都带原因并会被打印出来。
if ps_out=$(bash scripts/check-public-safety.sh 2>&1); then
	ok "$(printf '%s\n' "$ps_out" | tail -1)"
else
	bad "check-public-safety.sh 有命中（处理或补放行）"
	printf '%s\n' "$ps_out" | grep -E 'FAIL' | head -10
fi

printf '\nquick-check：%d 项通过，%d 项失败\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
