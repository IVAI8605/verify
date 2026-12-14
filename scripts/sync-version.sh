#!/usr/bin/env bash
# 版本号同步：一处改全改（6 处），发版前跑一次，避免「文件名版本 ≠ /api/status 版本」。
#
# 为什么脚本化：版本号硬编码在 6 处（server.go / manifest×2 / index.html / README / CHANGELOG），
# 手改必漏——v3.10.9 曾产出「文件名版本 ≠ /api/status 版本」的包，装到真机才发现。
# build-fpk.sh 只在构建前核对，本脚本负责「改」，两者配套。
#
# 用法：bash scripts/sync-version.sh <X.Y.Z>
# 幂等：已是目标版本时原样通过；CHANGELOG 只补版本段标题，正文由人写。
set -euo pipefail

cd "$(dirname "$0")/.."

if [ $# -ne 1 ]; then
	echo "用法：bash scripts/sync-version.sh <X.Y.Z>" >&2
	exit 1
fi

NEW_VERSION=$1
# 版本号只允许 X.Y.Z 数字形态，防手滑打成别的。
if ! printf '%s' "$NEW_VERSION" | grep -qE '^[0-9]+\.[0-9]+\.[0-9]+$'; then
	echo "FAIL: 版本号格式不对：$NEW_VERSION（只接受 X.Y.Z 数字形态）" >&2
	exit 1
fi

TODAY=$(date +%Y-%m-%d)

# 读当前版本（唯一真源：manifest 的 version=，与 build-fpk.sh 同口径）
OLD_VERSION=$(sed -n 's/^version=//p' packaging/fpk/manifest | head -1 | tr -d '[:space:]')
if [ -z "$OLD_VERSION" ]; then
	echo "FAIL: 读不到当前版本（packaging/fpk/manifest 的 version=）" >&2
	exit 1
fi

if [ "$OLD_VERSION" = "$NEW_VERSION" ]; then
	echo "版本已是 $NEW_VERSION，无需改动（幂等通过）"
	echo "提醒：状态卡 / 验证单 / NAS 顶层速查 / 技能文档等仓库外清单按 AGENTS.md「版本与发布」手动过一遍"
	exit 0
fi

# versionCode 不归本脚本管：manifest 里没有 versionCode，CLI 注入的 main.version
# 由 build-fpk.sh 的 -X main.version=$VERSION 自动跟上，无需手改。

# 1) internal/web/server.go：const Version = "x.y.z"
sed -i "s/^const Version = \".*\"$/const Version = \"$NEW_VERSION\"/" internal/web/server.go

# 2) manifest 的 version= 与 3) changelog= 前缀（应用中心「本次更新」读它）
sed -i "s/^version=.*/version=$NEW_VERSION/" packaging/fpk/manifest
# 只换版本前缀，**保留正文**。
# 旧实现用 `.*` 把整行替成 `changelog=vX.Y.Z …`，每升一次版就把用户能看到的更新说明清空一次
# （2026-12-14 踩了两次，每次都得手写回来）。
sed -i "s/^changelog=v[0-9][0-9.]* /changelog=v$NEW_VERSION /" packaging/fpk/manifest

# 4) index.html 的 #ver 占位
sed -i "s/\(id=\"ver\">\)v[0-9][0-9.]*\(<.*\)/\1v$NEW_VERSION\2/" internal/web/ui/index.html

# 5) README 的「当前版本」
sed -i "s/\(当前版本 \*\*\)v[0-9][0-9.]*\(\*\*\)/\1v$NEW_VERSION\2/" README.md

# 6) CHANGELOG：在说明块之后插入新版本段标题（已存在则跳过，保证幂等）
if ! grep -q "^## v$NEW_VERSION（" CHANGELOG.md; then
	# 说明块以第一个空行为界；标题插在其后。awk 比 sed 多行插入更稳。
	awk -v ver="$NEW_VERSION" -v today="$TODAY" '
		/^## v/ && !done { print "## v" ver "（" today "）"; print ""; done=1 }
		{ print }
	' CHANGELOG.md > CHANGELOG.md.tmp && mv CHANGELOG.md.tmp CHANGELOG.md
fi

# 收尾自检：6 处全部读回并比对，不一致即失败（防 sed 静默失配）
check() {
	local name=$1 actual=$2
	if [ "$actual" != "$NEW_VERSION" ]; then
		echo "FAIL: 同步后 $name 仍为 $actual（应为 $NEW_VERSION）" >&2
		exit 1
	fi
}
check "server.go" "$(sed -n 's/^const Version = "\(.*\)"$/\1/p' internal/web/server.go | head -1 | tr -d '[:space:]')"
check "manifest.version" "$(sed -n 's/^version=//p' packaging/fpk/manifest | head -1 | tr -d '[:space:]')"
check "manifest.changelog" "$(sed -n 's/^changelog=v\([^ ]*\) .*/\1/p' packaging/fpk/manifest | head -1 | tr -d '[:space:]')"
check "index.html" "$(sed -n 's/.*id="ver">v\([^<]*\)<.*/\1/p' internal/web/ui/index.html | head -1 | tr -d '[:space:]')"
check "README.md" "$(sed -n 's/.*当前版本 \*\*v\([^*]*\)\*\*.*/\1/p' README.md | head -1 | tr -d '[:space:]')"
if ! grep -q "^## v$NEW_VERSION（" CHANGELOG.md; then
	echo "FAIL: CHANGELOG 缺版本段标题 ## v$NEW_VERSION（" >&2
	exit 1
fi

echo "版本号已从 $OLD_VERSION 同步到 $NEW_VERSION（6 处全部一致）"
echo "提醒（仓库外清单，按 AGENTS.md「版本与发布」过）："
echo "  - cache/验证单/v$NEW_VERSION.md 起草：pwsh -NoProfile -File scripts/release-sheet.ps1"
echo "  - 项目状态卡.md 当前版本、NAS 顶层 DSH/AGENTS.md §8 速查、skills/verifyctl 技能文档"
