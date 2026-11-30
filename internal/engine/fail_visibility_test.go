// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归「失败被当成成功 / 失败被静默丢弃」这一类缺陷（E1、E2）。
//
// 共同点：引擎内部已经知道某条操作失败了，但结果结构体没把它记进 Failed/Errors，
// 上层只看 Done/Moved 就报成功，用户与审计都看不到真实的失败。
// 每条用例都构造成「去掉修复后必然失败」的形态。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"verify/internal/store"
)

// installFakeFFmpeg 把引擎的视频运行器换成一对着脚本，让剪除链路在没有真实视频
// 素材时也能跑到「替换原文件」这一步：假 ffmpeg 把最后一个参数当输出路径写一个
// 非空文件，假 ffprobe 报告「有视频流 + 时长 10 秒」。
func installFakeFFmpeg(t *testing.T, e *Engine) {
	t.Helper()
	dir := t.TempDir()
	ffmpeg := filepath.Join(dir, "ffmpeg.sh")
	ffprobe := filepath.Join(dir, "ffprobe.sh")
	// 假 ffmpeg：最后一个参数是输出路径（-y out），直接写点内容。
	// 最后一个参数以 "-" 开头时说明这次不是「写输出」（如 Runner.DetectHW 的
	// `ffmpeg -hide_banner -hwaccels`），直接成功返回，避免在当前目录造出垃圾文件。
	ffmpegBody := "#!/bin/sh\nfor a in \"$@\"; do out=\"$a\"; done\n" +
		"case \"$out\" in -*) exit 0 ;; esac\nprintf 'fake-media' > \"$out\"\nexit 0\n"
	// 假 ffprobe：同时满足 validateTrim 的两段解析（codec_type=video 与 duration=）。
	ffprobeBody := "#!/bin/sh\necho codec_type=video\necho duration=10.0\nexit 0\n"
	if err := os.WriteFile(ffmpeg, []byte(ffmpegBody), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ffprobe, []byte(ffprobeBody), 0o700); err != nil {
		t.Fatal(err)
	}
	conf := *e.cfg.Get()
	conf.FFmpeg, conf.FFprobe = ffmpeg, ffprobe
	// 剪除要拿 FFmpeg 独占组；本用例只验「隔离失败是否如实上报」，关掉闸门避免
	// New() 起的后台 goroutine 与本用例互斥（闸门语义由 taskguard_* 用例覆盖）。
	conf.TaskGuardEnabled = false
	if err := e.cfg.Replace(&conf); err != nil {
		t.Fatal(err)
	}
	e.RunnerReload()
}

// TestTrimIntrosReplaceTrashFailureGoesToFailed 回归 E1：
// Replace=true 但原文件隔离失败时，trimOne 以前返回 (done, msg)，TrimIntros 只判
// d != nil 就把这条算进 res.Done，msg「原文件隔离失败…」被丢弃，Failed/Errors 里没有它。
//
// 构造手法：文件入库后改 mtime，使隔离前的复核判定「文件在索引后被修改」，
// trashFilesLocked 必然以 Failed 结束（Moved 为空）。
func TestTrimIntrosReplaceTrashFailureGoesToFailed(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, st := newHealthTestEngine(t)
	ctx := context.Background()
	installFakeFFmpeg(t, e)

	src := filepath.Join(root, "movie.mkv")
	if err := os.WriteFile(src, []byte("not a real video"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 先入库（记下当前 mtime），再把 mtime 往后推：索引与实际不一致，隔离复核会拒绝。
	indexRegularFile(t, st, root, src)
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	later := info.ModTime().Add(60 * 1e9)
	if err := os.Chtimes(src, later, later); err != nil {
		t.Fatal(err)
	}

	res := e.TrimIntros(ctx, []TrimJob{{
		Path: src, GroupKey: "g", Offset: 5, Mode: "fast", Replace: true,
	}})
	for _, d := range res.Done {
		if d.Path == src {
			t.Fatalf("隔离失败的条目不应计入 Done：%+v", res.Done)
		}
	}
	if !containsPath(res.Failed, src) {
		t.Fatalf("隔离失败的条目应计入 Failed，实际 Failed=%v Errors=%v", res.Failed, res.Errors)
	}
	// 失败原因必须可见（这正是旧实现被丢弃的那条 msg）。
	if msg := res.Errors[src]; !strings.Contains(msg, "隔离失败") {
		t.Fatalf("失败原因应说明原文件隔离失败，实际 %q", msg)
	}
	// 原文件不能被替换掉：隔离没成功，替换必须中止。
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("隔离失败时原文件应保留：%v", err)
	}
}

// TestDeletePermanentMissingIDReported 回归 E2：
// ids 里混入不存在的 id 时，旧实现静默 continue，既不记 Failed 也不进 Errors，
// 审计里的 TargetCount 还比请求少，用户以为「全部删除成功」。
func TestDeletePermanentMissingIDReported(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, st := newHealthTestEngine(t)
	ctx := context.Background()

	orig, _ := prepareTrashFile(t, st, root)
	ids := trashIDs(t, st)
	const missing = int64(999999)
	ids = append(ids, missing)

	res := e.DeletePermanent(ctx, ids)
	if len(res.Moved) != 1 || res.Moved[0] != orig {
		t.Fatalf("真实存在的条目应被删除：%+v", res)
	}
	// 不存在的 id 必须出现在 Failed 里，且 Errors 里能区分出「记录不存在」。
	found := false
	for _, f := range res.Failed {
		if strings.Contains(f, "999999") {
			found = true
		}
	}
	if !found {
		t.Fatalf("不存在的 id 应计入 Failed，实际 Failed=%v", res.Failed)
	}
	joined := strings.Join(res.Errors, "；")
	if !strings.Contains(joined, "回收站记录不存在") {
		t.Fatalf("Errors 应区分「记录不存在」，实际 %v", res.Errors)
	}
	// 审计总量按请求 id 数统计，缺一条也不能少算。
	rows, total, err := st.ListOps(ctx, store.OpQuery{Action: "trash_delete", Page: 1, PageSize: 10})
	if err != nil || total != 1 {
		t.Fatalf("应留下 1 条审计：total=%d err=%v", total, err)
	}
	if rows[0].TargetCount != len(ids) {
		t.Fatalf("审计 TargetCount 应等于请求条数 %d，实际 %d", len(ids), rows[0].TargetCount)
	}
}

// containsPath 判断失败清单里是否有该路径。
func containsPath(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
