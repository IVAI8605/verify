#!/usr/bin/env bash
# 构建 Linux amd64 静态二进制并打包 fpk。
# 产物统一输出到 dist/，避免在仓库根目录留下 verify.fpk。
set -euo pipefail

cd "$(dirname "$0")/.."
REPO="$(pwd)"

if ! command -v fnpack >/dev/null 2>&1; then
	echo "未找到 fnpack，请先安装并加入 PATH：https://developer.fnnas.com/docs/cli/fnpack/" >&2
	exit 1
fi

# Windows 上拒绝 fnpack 1.3.x（2026-12-03 实测）。
# 1.3.3 的 Windows 构建在压缩落盘阶段必失败：
#   Packing failed. Compress ... file error : sync ...: Access is denied.
# 更危险的是它 **失败仍返回退出码 0、不产出 .fpk**，只靠 if ! fnpack build 抓不到。
# 现象已由社区复现（同一文件 SHA256 一致），官方 2026-11-25 起"跟进"、截至 12-02 未修。
# 所以这里按「宿主是 Windows 且主版本 1.3.x」硬拦，逼人回到 1.2.3 或改用 Linux 打包。
FN_VER=$(fnpack 2>/dev/null | sed -n 's/^Version \([0-9][0-9.]*\).*/\1/p' | head -1)
case "$(uname -s 2>/dev/null || echo unknown)" in
	MINGW*|MSYS*|CYGWIN*)
		case "$FN_VER" in
			1.3.*)
				echo "FAIL: 检测到 Windows 上的 fnpack $FN_VER，该版本打包必失败（sync: Access is denied，且退出码为 0）" >&2
				echo "      请改用 fnpack 1.2.3 打包，或把打包放到 Linux 侧（NAS 系统自带 1.3.3 可正常打包）" >&2
				exit 1
				;;
		esac
		;;
esac

# 版本号硬编码在 manifest 与 internal/web/server.go 两处。
# v3.10.9：构建前先核对，漏同步时会产出「文件名版本 ≠ /api/status 版本」的包，
# 只有装到真机上才会发现，浪费一整轮验证。
VERSION=$(sed -n 's/^version=//p' packaging/fpk/manifest | head -1 | tr -d '[:space:]')
GO_VERSION=$(sed -n 's/^const Version = "\(.*\)"$/\1/p' internal/web/server.go | head -1 | tr -d '[:space:]')
if [ -z "$VERSION" ] || [ -z "$GO_VERSION" ]; then
	echo "无法读取版本号（manifest=$VERSION, server.go=$GO_VERSION）" >&2
	exit 1
fi
if [ "$VERSION" != "$GO_VERSION" ]; then
	echo "版本号不一致：manifest=$VERSION，internal/web/server.go=$GO_VERSION，请先同步" >&2
	exit 1
fi
# v4.6.13：界面版本、README、manifest 的 changelog 前缀也参与核对。此前只查两处，
# 直接跑本脚本（不经 quick-check）时，界面会显示旧版本号却照样出包。
UI_VERSION=$(sed -n 's/.*id="ver">v\([^<]*\)<.*/\1/p' internal/web/ui/index.html | head -1 | tr -d '[:space:]')
README_VERSION=$(sed -n 's/.*当前版本 \*\*v\([^*]*\)\*\*.*/\1/p' README.md | head -1 | tr -d '[:space:]')
MANIFEST_CL=$(sed -n 's/^changelog=v\([^ ]*\) .*/\1/p' packaging/fpk/manifest | head -1 | tr -d '[:space:]')
for pair in "index.html=$UI_VERSION" "README.md=$README_VERSION" "manifest.changelog=$MANIFEST_CL"; do
	name=${pair%%=*}
	got=${pair#*=}
	if [ "$got" != "$VERSION" ]; then
		echo "版本号不一致：$name=$got，manifest=$VERSION，请先同步（共 6 处）" >&2
		exit 1
	fi
done

# manifest 行尾必须全 LF：飞牛用 shell 解析 manifest，CRLF 会解析错甚至装不上。
# Windows 上编辑过的基本都是 CRLF，这里在建之前拦截，别等装到真机才发现。
if grep -q $'\r' packaging/fpk/manifest; then
	echo "FAIL: packaging/fpk/manifest 含 CRLF，请先转成 LF 再打包" >&2
	exit 1
fi

# 发版前门禁（默认执行）：检查器默认取仓库上一级的 _tool/spec-check/check-spec.ps1。
# 为什么默认开启：漏跑门禁是静默失败，代价比多一条 WARN 高得多。
# 为什么找不到时只告警：该检查器只存在于维护者的工作区，公开克隆下不保证存在，
# 硬阻断会让外部构建完全跑不起来。
# 为什么放在 go build 之前：构建一轮要几分钟，规范问题应在动手编译前就暴露。
ROOT="$(pwd)"
SPEC_CHECK="${SPEC_CHECK:-$(dirname "$ROOT")/_tool/spec-check/check-spec.ps1}"
if [ -f "$SPEC_CHECK" ]; then
	if command -v pwsh >/dev/null 2>&1; then
		if ! pwsh -NoProfile -File "$SPEC_CHECK" -Project "$ROOT" -Name "Verify查重助手" -Target "$VERSION" -IssuesOnly; then
			echo "FAIL: 规范检查未通过（见上方 FAIL 项），本次发版中止" >&2
			exit 1
		fi
	else
		echo "WARN: 找到规范检查器但缺少 pwsh，已跳过：$SPEC_CHECK（可用 SPEC_CHECK 覆盖）" >&2
	fi
else
	echo "WARN: 未找到规范检查器，已跳过：期望 $SPEC_CHECK（可用 SPEC_CHECK 环境变量覆盖）" >&2
fi

# -buildvcs=false：不把提交号写进二进制。大版本流程是「先装真机验证、后提交发布」，
# 这样发布前安装的包与 tag 附件能保持同一哈希。
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags "-s -w" \
	-o packaging/fpk/app/bin/verify .

# 同时构建 verifyctl CLI 进包：平台/静态参数与主二进制一致，版本号用 -X main.version 注入
# （CLI 的 version 是独立 var，不改动主程序 5 处版本号）。放进 app/bin 与 verify 并排。
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath \
	-ldflags "-s -w -X main.version=$VERSION" \
	-o packaging/fpk/app/bin/verifyctl ./cmd/verifyctl

mkdir -p dist
# fnpack 只能把 fpk 输出到当前工作目录，因此从 dist/ 调用。
cd dist
# 先清掉同名的无版本号产物：fnpack 打包失败时若留着上一轮的 verify.fpk，
# 后面的 mv 会把旧包改名成本轮版本号，产出「看起来成功、实则是旧包」的假产物。
rm -f verify.fpk
# 打包签名策略（加固）：
#   1) 已导入开发者证书 -> 出「签名正式包」；若产物里没有 META-INF/signature.json 视为失败，
#      防止「以为签了其实没签」把未签名包当正式包发出去。
#   2) 未导入证书 -> 退回 --nosign 出未签名包，仅限本地调试（构建不中断）。
#   --nosign 不能与 --key/--cert 同时用，故按「证书是否就绪」二选一。
# v4.9.17（G69）：dist 里已有同版本包 → 直接 FAIL，逼着先升版本再打包。
# 起因：改完 bug 仍用同一个版本号继续构建，产物被应用中心判「已安装」而不替换二进制，
# 装上去的还是旧代码（2026-12-14 实测踩了两次）。
VER_TMP=$(sed -n 's/^version=//p' "${REPO}/packaging/fpk/manifest" | head -1 | tr -d '[:space:]')
if [ -f "${REPO}/dist/verify-${VER_TMP}.fpk" ] && [ -z "${ALLOW_REBUILD:-}" ]; then
	echo "FAIL: dist/verify-${VER_TMP}.fpk 已存在。改完代码请先升版本（bash scripts/sync-version.sh <新版本>）再打包；" >&2
	echo "      确需重建同一版本（仅本地调试）请设 ALLOW_REBUILD=1。" >&2
	exit 1
fi

if fnpack cert status 2>/dev/null | grep -q 'is ready'; then
	if ! fnpack build -d ../packaging/fpk; then
		echo "FAIL: 签名打包失败（fnpack build）" >&2
		exit 1
	fi
	# v4.6.47：不能用 tar|grep -qx——grep 命中即退出，tar 收 SIGPIPE(141)，
	# set -o pipefail 下管道非零，误判「未签名」（实测 META-INF 排前段时 6/6 全误判）。
	# 落盘后再判断。
	# v4.6.48：tar 失败（产物缺失/损坏）单独报，不与「未签名」混淆。
	if ! tar tzf verify.fpk >/dev/null 2>&1; then
		echo "FAIL: 产物无法读取（verify.fpk 缺失或损坏）" >&2
		exit 1
	fi
	sig_check=$(tar tzf verify.fpk 2>/dev/null | grep -cx 'META-INF/signature.json' || true)
	if [ "${sig_check}" -lt 1 ]; then
		echo "FAIL: 开发者证书已就绪，但产物缺少 META-INF/signature.json（未签名）" >&2
		exit 1
	fi
	SIGNED=1
	echo "已签名：本包使用开发者证书签名"
elif fnpack build --help 2>&1 | grep -q -- '--nosign'; then
	SIGNED=0
	echo "WARN: 未检测到开发者证书，产出未签名包（--nosign，仅限本地调试）" >&2
	if ! fnpack build --nosign -d ../packaging/fpk; then
		echo "FAIL: 未签名打包失败（fnpack build --nosign）" >&2
		exit 1
	fi
	# v4.6.13：与签名分支同口径——fnpack 有「退出码 0 但没产物」的已知故障
	# （Windows 1.3.x 实测），不检查的话后面 CRLF/自检/sha256 都在操作不存在的文件。
	if [ ! -f verify.fpk ]; then
		echo "FAIL: fnpack 返回成功但没有产出 verify.fpk" >&2
		exit 1
	fi
else
	SIGNED=0
	if ! fnpack build -d ../packaging/fpk; then
		echo "FAIL: 打包失败（fnpack build，当前 fnpack 不支持 --nosign 且没有可用证书）" >&2
		exit 1
	fi
fi
cd ..

# 安装包文件名必须带版本号：dist/ 里会并存多版产物，同名 verify.fpk 无法区分新旧。
mv -f dist/verify.fpk "dist/verify-$VERSION.fpk"

# 解释器探测提前到自检与行尾归一之前，两处共用一个 python。
# 不依赖脚本自己的 shebang：fpk-verify 写的是 `#!/usr/bin/env python3`，而 Windows 的
# Git bash 里通常只有 python、没有 python3，直接执行会报 "No such file or directory"，
# 让整轮打包在自检这步 FAIL（2026-12-02 实测）。这里显式探测 python3 → python 备选，
# 与门禁 G11 的口径一致。
FPK_VERIFY="${FPK_VERIFY:-$(dirname "$ROOT")/_tool/bin/fpk-verify}"
FPK_PY=""
if command -v python3 >/dev/null 2>&1; then
	FPK_PY=python3
elif command -v python >/dev/null 2>&1; then
	FPK_PY=python
fi

# 包内 manifest 行尾归一（2026-12-02 加）：Windows 版 fnpack 1.3.3 会把 manifest 重写成
# CRLF，哪怕源文件是 LF（v4.6.6 包内实测 CR=18）。飞牛用 shell 解析 manifest，CRLF 会
# 解析错甚至装不上。未签名包在这里只替换 manifest 这一个成员（其余成员字节、权限、成员数
# 都不变）；签名包带 checksums 与证书指纹，动一个字节就校验不过 —— 签名包只能在 Linux 上打。
# 用 wc 统计 CR 而不是 `grep -q`：grep -q 命中后立刻退出会让 tar 收到 SIGPIPE，
# 在 `set -o pipefail` 下整条管道返回非零，判断会被误判成「没有 CRLF」。
MF_CR=$(tar -xzf "dist/verify-$VERSION.fpk" -O manifest 2>/dev/null | tr -cd '\r' | wc -c | tr -d '[:space:]')
if [ "${SIGNED:-0}" = "1" ]; then
	if [ "${MF_CR:-0}" -gt 0 ]; then
		echo "FAIL: 签名包内 manifest 含 CRLF（Windows 版 fnpack 固有行为），签名包请在 Linux 上打包" >&2
		exit 1
	fi
elif [ "${MF_CR:-0}" -gt 0 ]; then
	echo "WARN: 包内 manifest 为 CRLF（Windows 版 fnpack 行为），正在只替换该成员为 LF" >&2
	if [ -z "$FPK_PY" ]; then
		echo "FAIL: 修正包内 manifest 行尾需要 python3 / python，本机两者都没有" >&2
		exit 1
	fi
	NORM_TMP=$(mktemp -d)
	if ! "$FPK_PY" "$ROOT/tools/normalize-fpk-manifest.py" \
		"dist/verify-$VERSION.fpk" "$NORM_TMP/fixed.fpk"; then
		echo "FAIL: 包内 manifest 行尾归一失败" >&2
		rm -rf "$NORM_TMP"
		exit 1
	fi
	mv -f "$NORM_TMP/fixed.fpk" "dist/verify-$VERSION.fpk"
	rm -rf "$NORM_TMP"
fi

# 结构 + 校验和自检（2026-12-02 加）：签名包要求 checksums.json 逐文件 SHA-256 对齐、
# 证书 DER 指纹与 signature.json 一致；未签名包只查结构（--allow-unsigned）。
# 为什么放在 sha256 之前：自检不过就不该产出「看起来完整」的 .sha256。
if [ -f "$FPK_VERIFY" ]; then
	if [ -z "$FPK_PY" ]; then
		echo "WARN: 未找到 python3 / python，跳过 fpk 结构自检（本次包未校验）" >&2
	elif [ "${SIGNED:-0}" = "1" ]; then
		"$FPK_PY" "$FPK_VERIFY" "dist/verify-$VERSION.fpk" || { echo "FAIL: fpk 自检不通过" >&2; exit 1; }
	else
		"$FPK_PY" "$FPK_VERIFY" "dist/verify-$VERSION.fpk" --allow-unsigned || { echo "FAIL: fpk 自检不通过" >&2; exit 1; }
	fi
else
	echo "WARN: 未找到 fpk-verify，跳过结构/校验和自检：期望 $FPK_VERIFY（可用 FPK_VERIFY 覆盖）" >&2
fi

# 校验文件与包并排（规范 5.6），在 dist/ 内生成以保持内容是「哈希 + 纯文件名」，
# 这样把两件一起拷到别处后 sha256sum -c 仍然有效。
# 写不出来就判本次打包失败：缺校验值的包不能算发版完成。
cd dist
sha256sum "verify-$VERSION.fpk" > "verify-$VERSION.fpk.sha256"
cd ..
if [ ! -s "dist/verify-$VERSION.fpk.sha256" ]; then
	echo "校验文件未写出：dist/verify-$VERSION.fpk.sha256" >&2
	exit 1
fi

# v4.9.16 兜底（2026-12-14）：证书就绪却出了未签名包，必须 FAIL。
# 起因：同一天两次构建，前一次 `fnpack cert status` 瞬时非 ready 走了 --nosign 分支，
# 只打了一行 WARN，产物照样生成且下游门禁不查签名 —— 未签名包被当成可交付物。
if [ "${SIGNED:-0}" != "1" ] && fnpack cert status 2>/dev/null | grep -q 'is ready'; then
	echo "FAIL: 开发者证书当前就绪，但本次产物是未签名包（构建期间证书状态可能瞬时不可用）。请重跑 scripts/build-fpk.sh。" >&2
	exit 1
fi

echo "已生成：dist/verify-$VERSION.fpk"
echo "校验值：dist/verify-$VERSION.fpk.sha256"

# 归档（默认执行，但只在归档根已存在时动手）：默认根取仓库上一级的
# _外置/产物/Verify查重助手，目录名沿用历史的 release-v<版本>。
# 为什么默认开启：归档漏做的话，已删 Release 的本地副本就断了，事后补不回来。
# 为什么缺目录只提示不 mkdir：该目录属于维护者的本机布局，公开克隆下一旦无条件
# mkdir，就会在别人的磁盘上凭空造目录树并塞进一个包。
# 为什么必须成对：.sha256 属于交付件的一部分，只搬包会留下「有包无校验」的形态，
# 回滚时无法确认文件完整性。
RELEASE_ARCHIVE_ROOT="${RELEASE_ARCHIVE_ROOT:-$(dirname "$ROOT")/_外置/产物/Verify查重助手}"
if [ -d "$RELEASE_ARCHIVE_ROOT" ]; then
	ARCH_DIR="$RELEASE_ARCHIVE_ROOT/release-v$VERSION"
	ARCH_FPK="$ARCH_DIR/verify-$VERSION.fpk"
	ARCH_SUM="$ARCH_FPK.sha256"
	mkdir -p "$ARCH_DIR"

	# 已归档的同名件不覆盖：归档目录是权威副本，覆盖会让它与已发布 Release 的附件对不上。
	# 需要重建同一版本时先确认版本号，或人工决定改名方式。
	if [ -e "$ARCH_FPK" ] || [ -e "$ARCH_SUM" ]; then
		echo "归档目标已存在，拒绝覆盖：$ARCH_DIR" >&2
		exit 1
	fi

	cp -f "dist/verify-$VERSION.fpk" "$ARCH_FPK"
	cp -f "dist/verify-$VERSION.fpk.sha256" "$ARCH_SUM"

	# 落地核对：两件缺一即失败；再在归档目录里就地跑一次 sha256sum -c，
	# 确认搬动后文件名没被改写、校验值仍与包匹配。
	if [ ! -s "$ARCH_FPK" ] || [ ! -s "$ARCH_SUM" ]; then
		echo "归档不完整，包与 .sha256 必须同时存在：$ARCH_DIR" >&2
		exit 1
	fi
	if ! (cd "$ARCH_DIR" && sha256sum -c "verify-$VERSION.fpk.sha256"); then
		echo "归档校验不通过：$ARCH_SUM" >&2
		exit 1
	fi

	echo "已归档：$ARCH_FPK"
	echo "已归档：$ARCH_SUM"
else
	echo "INFO: 未检测到归档根，已跳过归档：$RELEASE_ARCHIVE_ROOT（dist 内产物已生成；可用 RELEASE_ARCHIVE_ROOT 覆盖）"
fi

# v4.7.0：dist/ 只留最近 3 个版本包（AGENTS「dist 只留最近 2–3 个」）——此前只清无版本号的
# verify.fpk，dist 会无限堆积历史版本。按 mtime 保留最新 3 个 verify-*.fpk，删对应旧 .sha256；
# 刚构建的这一版永远保留（即使它是被点名的第 3 个之外）。失败不阻断构建。
{
	keep="dist/verify-$VERSION.fpk"
	n=0
	for f in $(ls -1t dist/verify-*.fpk 2>/dev/null); do
		n=$((n + 1))
		if [ "$f" = "$keep" ]; then
			continue
		fi
		if [ "$n" -gt 3 ]; then
			rm -f "$f" "$f.sha256"
			echo "INFO: dist 清理旧产物 $f"
		fi
	done
} || true
