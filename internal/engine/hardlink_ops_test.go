// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 v4.6.0 硬链接跳过在「改名 / 转码 / 剪除 / 健康项」四个入口的行为：
// 默认（skip）遇到硬链接（链接数 > 1）按策略跳过，写进各结果结构体的 Skipped，
// 既不算完成也不算失败；显式放行（WithAllowHardlink / HealthRenameExtra.AllowHardlink）
// 才真正处理。每个入口配一条普通文件对照，确认没有误伤。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"verify/internal/health"
)

// hardlinkPair 在 dir 下建一对指向同一 inode 的文件（链接数 2），返回 (原文件, 硬链接)。
func hardlinkPair(t *testing.T, dir, nameA, nameB string, data []byte) (string, string) {
	t.Helper()
	a := filepath.Join(dir, nameA)
	b := filepath.Join(dir, nameB)
	if err := os.WriteFile(a, data, 0o600); err != nil {
		t.Fatalf("写入 %s 失败：%v", a, err)
	}
	if err := os.Link(a, b); err != nil {
		t.Fatalf("创建硬链接 %s → %s 失败：%v", a, b, err)
	}
	return a, b
}

// TestRenameGroupToSkipsHardlink 组内统一命名：硬链接目标进 Skipped、文件不动；普通文件正常改名。
func TestRenameGroupToSkipsHardlink(t *testing.T) {
	ctx := context.Background()
	e, _ := newHealthTestEngine(t)
	vol := t.TempDir()
	t.Setenv("DUP_CLEAN_SCAN_ROOTS", vol)

	baseDir := filepath.Join(vol, "base")
	otherDir := filepath.Join(vol, "other")
	for _, d := range []string{baseDir, otherDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	basePath := filepath.Join(baseDir, "movie.mkv")
	if err := os.WriteFile(basePath, []byte("base"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, hard := hardlinkPair(t, otherDir, "orig.mp4", "clip.mp4", []byte("data"))

	res := e.RenameGroupTo(ctx, basePath, []string{hard})
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], hard) || !strings.Contains(res.Skipped[0], "硬链接") {
		t.Fatalf("应以硬链接为由跳过 %s，实际 Skipped=%v", hard, res.Skipped)
	}
	if len(res.Done) != 0 || len(res.Failed) != 0 || len(res.Errors) != 0 {
		t.Fatalf("跳过不算完成/失败：%+v", res)
	}
	if _, err := os.Stat(hard); err != nil {
		t.Fatalf("硬链接文件应仍在原路径：%v", err)
	}

	// 普通文件对照：应正常改名，不出现跳过。
	normal := filepath.Join(otherDir, "normal.mp4")
	if err := os.WriteFile(normal, []byte("normal"), 0o600); err != nil {
		t.Fatal(err)
	}
	res2 := e.RenameGroupTo(ctx, basePath, []string{normal})
	if len(res2.Skipped) != 0 {
		t.Fatalf("普通文件不应被跳过：%v", res2.Skipped)
	}
	if len(res2.Done) != 1 || len(res2.Failed) != 0 {
		t.Fatalf("普通文件应被改名：%+v", res2)
	}
	if _, err := os.Stat(normal); !os.IsNotExist(err) {
		t.Fatalf("普通文件应已改名离开原路径：%v", err)
	}
}

// TestRenameOneSkipsHardlink 单文件改名：硬链接返回含「硬链接」的错误、文件不动；普通文件正常改名。
func TestRenameOneSkipsHardlink(t *testing.T) {
	ctx := context.Background()
	e, _ := newHealthTestEngine(t)
	vol := t.TempDir()
	t.Setenv("DUP_CLEAN_SCAN_ROOTS", vol)

	_, hard := hardlinkPair(t, vol, "a.mkv", "b.mkv", []byte("data"))

	if _, _, err := e.RenameOne(ctx, hard, "c.mkv"); err == nil || !strings.Contains(err.Error(), "硬链接") {
		t.Fatalf("硬链接改名应返回含「硬链接」的错误，实际 %v", err)
	}
	if _, err := os.Stat(hard); err != nil {
		t.Fatalf("硬链接文件不应被改名：%v", err)
	}

	normal := filepath.Join(vol, "n.mkv")
	if err := os.WriteFile(normal, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	newPath, _, err := e.RenameOne(ctx, normal, "m.mkv")
	if err != nil {
		t.Fatalf("普通文件改名不应报错：%v", err)
	}
	if filepath.Base(newPath) != "m.mkv" {
		t.Fatalf("普通文件应改名为 m.mkv，实际 %s", newPath)
	}
}

// TestTranscodeStartExSkipsHardlink 转码入队：硬链接进 Skipped、Queued 不增（无需编码器）；
// 普通文件不会被误判为硬链接跳过（内容不可识别时按拒绝处理，不进 Skipped）。
func TestTranscodeStartExSkipsHardlink(t *testing.T) {
	e, _, root := newMoveDirEngine(t)
	_, hard := hardlinkPair(t, root, "a.mkv", "b.mkv", []byte("data"))

	res, err := e.TranscodeStartEx([]string{hard}, "balanced", "")
	if err != nil {
		t.Fatalf("仅硬链接输入应被跳过而非报错：%v", err)
	}
	if res.Queued != 0 {
		t.Fatalf("硬链接不应入队，实际 Queued=%d", res.Queued)
	}
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], hard) || !strings.Contains(res.Skipped[0], "硬链接") {
		t.Fatalf("应以硬链接为由跳过 %s，实际 Skipped=%v", hard, res.Skipped)
	}

	// 普通文件对照：内容不可识别会被拒绝，但绝不会进 Skipped（证明硬链接判定不误伤）。
	normal := filepath.Join(root, "normal.mp4")
	if err := os.WriteFile(normal, []byte("not a real video"), 0o600); err != nil {
		t.Fatal(err)
	}
	res2, _ := e.TranscodeStartEx([]string{normal}, "balanced", "")
	if len(res2.Skipped) != 0 {
		t.Fatalf("普通文件不应被判为硬链接跳过：%v", res2.Skipped)
	}
}

// TestTrimIntrosSkipsHardlink 剪除：硬链接任务进 Skipped、不算失败；普通文件不会被误判跳过。
func TestTrimIntrosSkipsHardlink(t *testing.T) {
	e, _, root := newMoveDirEngine(t)
	ctx := context.Background()
	_, hard := hardlinkPair(t, root, "a.mkv", "b.mkv", []byte("data"))

	res := e.TrimIntros(ctx, []TrimJob{{Path: hard, GroupKey: "g", Offset: 5, Mode: "fast"}})
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], hard) || !strings.Contains(res.Skipped[0], "硬链接") {
		t.Fatalf("应以硬链接为由跳过 %s，实际 Skipped=%v", hard, res.Skipped)
	}
	if len(res.Failed) != 0 {
		t.Fatalf("跳过不算失败：%v", res.Failed)
	}
	if _, err := os.Stat(hard); err != nil {
		t.Fatalf("硬链接文件应仍在：%v", err)
	}

	// 普通文件对照：即便最终因 ffmpeg/内容失败，也不应出现在 Skipped 里。
	normal := filepath.Join(root, "normal.mkv")
	if err := os.WriteFile(normal, []byte("data2"), 0o600); err != nil {
		t.Fatal(err)
	}
	res2 := e.TrimIntros(ctx, []TrimJob{{Path: normal, GroupKey: "g", Offset: 5, Mode: "fast"}})
	if len(res2.Skipped) != 0 {
		t.Fatalf("普通文件不应被判为硬链接跳过：%v", res2.Skipped)
	}
}

// TestTrashHealthFilesSkipsHardlink 健康页隔离：硬链接进 Skipped、文件保留；普通文件正常移入隔离区。
func TestTrashHealthFilesSkipsHardlink(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	ctx := context.Background()
	_, hard := hardlinkPair(t, root, "a.mkv", "b.mkv", []byte("data"))

	res := e.TrashHealthFiles(ctx, []string{hard})
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], hard) || !strings.Contains(res.Skipped[0], "硬链接") {
		t.Fatalf("应以硬链接为由跳过 %s，实际 Skipped=%v", hard, res.Skipped)
	}
	if res.Done != 0 || res.Failed != 0 {
		t.Fatalf("跳过不算完成/失败：%+v", res)
	}
	if _, err := os.Stat(hard); err != nil {
		t.Fatalf("硬链接文件应仍在：%v", err)
	}

	// 普通文件对照：应正常移入隔离区。
	normal := filepath.Join(root, "normal.mkv")
	if err := os.WriteFile(normal, []byte("data2"), 0o600); err != nil {
		t.Fatal(err)
	}
	res2 := e.TrashHealthFiles(ctx, []string{normal})
	if len(res2.Skipped) != 0 {
		t.Fatalf("普通文件不应被跳过：%v", res2.Skipped)
	}
	if res2.Done != 1 {
		t.Fatalf("普通文件应移入隔离区：%+v", res2)
	}
}

// TestRenameHealthFilesSkipsHardlink 健康改名：默认跳过硬链接；HealthRenameExtra{AllowHardlink:true} 才改名。
func TestRenameHealthFilesSkipsHardlink(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	ctx := context.Background()

	head := append([]byte{0x00, 0x00, 0x00, 0x18}, []byte("ftypisom")...)
	_, hard := hardlinkPair(t, root, "a.mp4", "clip.MP4", head)

	// 不放行：硬链接进 Skipped，文件不动，不算失败。
	res := e.RenameHealthFiles(ctx, health.KindExt, []string{hard}, health.NameOptions{}, false)
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], hard) || !strings.Contains(res.Skipped[0], "硬链接") {
		t.Fatalf("应以硬链接为由跳过 %s，实际 Skipped=%v", hard, res.Skipped)
	}
	if res.Done != 0 || res.Failed != 0 {
		t.Fatalf("跳过不算完成/失败：%+v", res)
	}
	if _, err := os.Stat(hard); err != nil {
		t.Fatalf("硬链接文件不应被改名：%v", err)
	}

	// 放行：应正常改名（clip.MP4 → clip.mp4），不出现跳过。
	res2 := e.RenameHealthFiles(ctx, health.KindExt, []string{hard}, health.NameOptions{}, false, HealthRenameExtra{AllowHardlink: true})
	if len(res2.Skipped) != 0 {
		t.Fatalf("放行后不应再有跳过项：%v", res2.Skipped)
	}
	if res2.Done != 1 {
		t.Fatalf("放行后应改名成功：%+v", res2)
	}
	if _, err := os.Stat(filepath.Join(root, "clip.mp4")); err != nil {
		t.Fatalf("应改名为 clip.mp4：%v", err)
	}
}

// TestRenameHealthFilesHonorsConfigAllowHardlink 回归：配置 hardlink_policy=allow 时，
// 即使请求没带 HealthRenameExtra.AllowHardlink，健康改名也应真正改名而不是跳过。
func TestRenameHealthFilesHonorsConfigAllowHardlink(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	// 把配置切到 allow：直接改 engine 持有的 config.Manager。
	cfgAllow := e.cfg.Get()
	cfgAllow.HardlinkPolicy = "allow"
	if err := e.cfg.Replace(cfgAllow); err != nil {
		t.Fatalf("切换到 allow 配置失败：%v", err)
	}
	ctx := context.Background()

	head := append([]byte{0x00, 0x00, 0x00, 0x18}, []byte("ftypisom")...)
	_, hard := hardlinkPair(t, root, "a.mp4", "clip.MP4", head)

	// 不放 HealthRenameExtra：仅凭配置 allow 应放行，正常改名（clip.MP4 → clip.mp4）。
	res := e.RenameHealthFiles(ctx, health.KindExt, []string{hard}, health.NameOptions{}, false)
	if len(res.Skipped) != 0 {
		t.Fatalf("配置 allow 时不应跳过：%v", res.Skipped)
	}
	if res.Done != 1 {
		t.Fatalf("配置 allow 时应改名成功：%+v", res)
	}
	if _, err := os.Stat(filepath.Join(root, "clip.mp4")); err != nil {
		t.Fatalf("应改名为 clip.mp4：%v", err)
	}
}
