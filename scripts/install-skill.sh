#!/usr/bin/env bash
# 把本仓库维护的 skill 同步到 DSH 技能目录（$DSH_HOME/skills/）。
# 技能由项目自身维护：改 skills/<name>/SKILL.md → 跑本脚本 → DSH 技能目录更新。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
# v4.6.30：默认值不得硬编码维护者本机路径（公开仓库会泄露 NAS 目录布局，
# 换机器也跑不通）。未设 DSH_HOME 时落到 ~/.dsh/skills。
DEST="${DSH_HOME:-$HOME/.dsh}/skills"

[ -d "$ROOT/skills" ] || { echo "仓库里没有 skills/ 目录"; exit 1; }

n=0
for src in "$ROOT"/skills/*/SKILL.md; do
  [ -e "$src" ] || continue
  name="$(basename "$(dirname "$src")")"
  mkdir -p "$DEST/$name"
  # 先备份目标再覆盖（规范：改动前备份）
  if [ -f "$DEST/$name/SKILL.md" ] && ! cmp -s "$src" "$DEST/$name/SKILL.md"; then
    # v4.7.0：-L 跟随软链——SKILL.md 是符号链接时 cp -a 会把 .bak 复制成悬空链接（备份失效）。
    cp -aL "$DEST/$name/SKILL.md" "$DEST/$name/SKILL.md.bak-$(date +%Y%m%d-%H%M%S)"
    echo "  备份旧版 $name"
  fi
  cp -a "$src" "$DEST/$name/SKILL.md"
  echo "  同步 $name → $DEST/$name/SKILL.md"
  n=$((n+1))
done
echo "完成，共 $n 个技能"
