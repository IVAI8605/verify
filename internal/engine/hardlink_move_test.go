// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 v4.6.0 硬链接跳过：移动（含目录移动）遇到硬链接（链接数 > 1）默认跳过，
// 只有显式 WithAllowHardlink()（或配置 allow）才放行。跳过不是失败，不进 Failed/Errors。
//
// 目录移动遵循「整目录拒绝」裁决：一次 os.Rename 搬走整棵子树，无法只挑成员，
// 因此子树里只要有硬链接成员就整个不动，把每个命中路径记进 Skipped，Files=0、Error 空。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMoveFilesSkipsHardlink 验证：默认跳过硬链接、文件不动；显式放行后才搬。
func TestMoveFilesSkipsHardlink(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	ctx := context.Background()

	srcDir := filepath.Join(root, "src")
	dstDir := filepath.Join(root, "dst")
	for _, d := range []string{srcDir, dstDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	a := filepath.Join(srcDir, "a.mkv")
	b := filepath.Join(srcDir, "b.mkv")
	if err := os.WriteFile(a, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	// a、b 指向同一个 inode，链接数为 2
	if err := os.Link(a, b); err != nil {
		t.Fatal(err)
	}

	// 不放行：b 被跳过，目标目录无 b，源 b 仍在
	res := e.MoveFiles(ctx, dstDir, []string{b})
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], b) || !strings.Contains(res.Skipped[0], "硬链接") {
		t.Fatalf("应以硬链接为由跳过 b，实际 Skipped=%v", res.Skipped)
	}
	if len(res.Done) != 0 || len(res.Failed) != 0 || len(res.Errors) != 0 {
		t.Fatalf("跳过不算失败/移动：%+v", res)
	}
	if _, err := os.Stat(b); err != nil {
		t.Fatalf("b 应仍留在源目录：%v", err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "b.mkv")); !os.IsNotExist(err) {
		t.Fatalf("目标目录不应出现 b：%v", err)
	}

	// 显式放行：b 正常搬走，Skipped 为空
	res2 := e.MoveFiles(ctx, dstDir, []string{b}, WithAllowHardlink())
	if len(res2.Skipped) != 0 {
		t.Fatalf("放行后不应再有跳过项：%v", res2.Skipped)
	}
	if len(res2.Done) != 1 {
		t.Fatalf("放行后应搬走 b，实际 %+v", res2)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "b.mkv")); err != nil {
		t.Fatalf("放行后目标目录应有 b：%v", err)
	}
	if _, err := os.Stat(b); !os.IsNotExist(err) {
		t.Fatalf("放行后源 b 应已搬走：%v", err)
	}
}

// TestMoveFilesNormalFileUnaffected 验证：普通文件（链接数 1）不受硬链接策略影响，正常搬。
func TestMoveFilesNormalFileUnaffected(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	ctx := context.Background()

	srcDir := filepath.Join(root, "src")
	dstDir := filepath.Join(root, "dst")
	for _, d := range []string{srcDir, dstDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(srcDir, "normal.mkv")
	if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := e.MoveFiles(ctx, dstDir, []string{p})
	if len(res.Skipped) != 0 {
		t.Fatalf("普通文件不应被跳过：%v", res.Skipped)
	}
	if len(res.Done) != 1 {
		t.Fatalf("普通文件应正常搬走，实际 %+v", res)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "normal.mkv")); err != nil {
		t.Fatalf("目标目录应有普通文件：%v", err)
	}
}

// TestMoveDirSkipsHardlinkMember 验证整目录拒绝裁决：
// 目录里含一个硬链接成员时，不放行则整个目录不动（源目录仍在、目标不存在），
// Skipped 记该成员；放行后整目录搬走，Skipped 为空。
func TestMoveDirSkipsHardlinkMember(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	// 关掉任务闸门，避免后台 videoWorker 占住 FFmpeg 独占组导致目录移动被拒
	// （闸门语义由 taskguard_gate_test.go 覆盖，这里只验硬链接跳过）。
	conf := *e.cfg.Get()
	conf.TaskGuardEnabled = false
	if err := e.cfg.Replace(&conf); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 硬链接的「另一半」放在目录外，这样目录内的 link.mkv 是链接数 2 的成员，
	// normal.mkv 是链接数 1 的普通文件。
	outside := filepath.Join(root, "outside.mkv")
	if err := os.WriteFile(outside, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(root, "剧集A")
	if err := os.MkdirAll(srcDir, 0o750); err != nil {
		t.Fatal(err)
	}
	linkMember := filepath.Join(srcDir, "link.mkv")
	normal := filepath.Join(srcDir, "normal.mkv")
	if err := os.Link(outside, linkMember); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(normal, []byte("n"), 0o600); err != nil {
		t.Fatal(err)
	}

	dstDir := filepath.Join(root, "整理", "剧集A")
	if err := os.MkdirAll(filepath.Dir(dstDir), 0o750); err != nil {
		t.Fatal(err)
	}

	// 不放行：整目录拒绝搬动
	res := e.MoveDir(ctx, srcDir, dstDir)
	if res.Error != "" {
		t.Fatalf("硬链接跳过不应作为错误返回：%s", res.Error)
	}
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], linkMember) || !strings.Contains(res.Skipped[0], "硬链接") {
		t.Fatalf("应以硬链接为由跳过 link.mkv，实际 Skipped=%v", res.Skipped)
	}
	if res.Files != 0 {
		t.Fatalf("整目录拒绝时不应改写索引行，实际 Files=%d", res.Files)
	}
	if _, err := os.Stat(srcDir); err != nil {
		t.Fatalf("拒绝移动后源目录应仍在：%v", err)
	}
	if _, err := os.Stat(dstDir); !os.IsNotExist(err) {
		t.Fatalf("拒绝移动后目标目录不应存在：%v", err)
	}

	// 放行：整目录搬走，Skipped 为空
	res2 := e.MoveDir(ctx, srcDir, dstDir, WithAllowHardlink())
	if res2.Error != "" {
		t.Fatalf("放行后目录移动不应报错：%s", res2.Error)
	}
	if len(res2.Skipped) != 0 {
		t.Fatalf("放行后不应再有跳过项：%v", res2.Skipped)
	}
	if _, err := os.Stat(srcDir); !os.IsNotExist(err) {
		t.Fatalf("放行后源目录应已搬走：%v", err)
	}
	for _, f := range []string{"link.mkv", "normal.mkv"} {
		if _, err := os.Stat(filepath.Join(dstDir, f)); err != nil {
			t.Fatalf("放行后目标目录应有 %s：%v", f, err)
		}
	}
}
