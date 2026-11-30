// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 E7（转码队列）：
//   E7a t.Output / t.Replaced 等字段由 worker 无锁写、TranscodeStatus 锁内整拷 → data race；
//   E7b 只是按策略跳过硬链接时被报成「替换失败」，语义错；
//   E7c res.Queued = len(e.tq.tasks) 把历史已完成任务也算进「本次入队」。
//
// 用例需要真实 ffmpeg 生成/转码 1 秒小视频；没有 ffmpeg 时跳过（CI 与开发机都自带）。

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"verify/internal/store"
)

// makeTestVideo 用 ffmpeg 生成 1 秒小视频，返回路径。
func makeTestVideo(t *testing.T, path string) {
	t.Helper()
	args := []string{"-v", "error", "-nostdin", "-f", "lavfi",
		"-i", "testsrc=duration=1:size=160x120:rate=10",
		"-c:v", "mpeg4", "-pix_fmt", "yuv420p", "-y", path}
	out, err := exec.Command("ffmpeg", args...).CombinedOutput()
	if err != nil {
		t.Skipf("无法用 ffmpeg 生成测试视频（跳过）：%v %s", err, strings.TrimSpace(string(out)))
	}
}

// transcodeTestEngine 构造一个只跑转码、跳过编码器探测的引擎。
func transcodeTestEngine(t *testing.T) (*Engine, *store.Store, string) {
	t.Helper()
	e, st, root := newMoveDirEngine(t)
	conf := *e.cfg.Get()
	conf.TaskGuardEnabled = false
	if err := e.cfg.Replace(&conf); err != nil {
		t.Fatal(err)
	}
	if !e.RunnerAvailable() {
		t.Skip("未找到 ffmpeg，跳过转码用例")
	}
	// 跳过 hevc_qsv/hevc_vaapi/libx265 试跑：直接指定软编，用例只验队列语义。
	e.tq.mu.Lock()
	e.tq.encoder = "libx265"
	e.tq.mu.Unlock()
	// 关掉「磁盘让路」：开发机/CI 的盘一直在动，worker 会在每个文件前等 30×10 秒，
	// 用例直接超时。把活跃窗口设成负数，AwakeRecently 恒为 false。
	e.disk.mu.Lock()
	e.disk.activeWindow = -time.Second
	e.disk.mu.Unlock()
	e.diskBusy.Store(false)
	return e, st, root
}

// waitTranscodeSettled 等队列里不再有 running/waiting 的任务。
func waitTranscodeSettled(t *testing.T, e *Engine) []TranscodeTask {
	t.Helper()
	deadline := time.Now().Add(120 * time.Second)
	for {
		tasks, _ := e.TranscodeStatus()
		busy := false
		for _, x := range tasks {
			if x.Status == "running" || x.Status == "waiting" {
				busy = true
			}
		}
		if !busy {
			return tasks
		}
		if time.Now().After(deadline) {
			t.Fatalf("转码未在超时内结束：%+v", tasks)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestTranscodeStatusNoRaceWithWorker 回归 E7a：
// worker 在替换阶段写 t.Output / t.Replaced / t.FinalPath / t.RenamedExt 时没持 tq.mu，
// 而 TranscodeStatus 在锁内整拷 *t —— 本用例在转码期间高频轮询状态接口，
// 配合 -race 能抓到这对读写竞争（不加锁时必然报 data race）。
func TestTranscodeStatusNoRaceWithWorker(t *testing.T) {
	e, st, root := transcodeTestEngine(t)
	ctx := context.Background()

	src := filepath.Join(root, "movie.mp4")
	makeTestVideo(t, src)
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	id, err := st.UpsertOne(ctx, store.FileInfo{
		Path: src, Volume: root, Name: filepath.Base(src), Size: info.Size(),
		Mtime: info.ModTime().UnixNano(), Ext: ".mp4",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetHash(ctx, id, "transcode-race"); err != nil {
		t.Fatal(err)
	}

	if _, err := e.TranscodeStartEx([]string{src}, "compact", ""); err != nil {
		t.Fatalf("入队失败：%v", err)
	}

	// 转码进行中高频读状态：与 worker 的字段写入构成并发访问。
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = e.TranscodeStatus()
			}
		}
	}()
	tasks := waitTranscodeSettled(t, e)
	close(stop)
	wg.Wait()

	if len(tasks) != 1 {
		t.Fatalf("应有 1 个任务，实际 %+v", tasks)
	}
	if tasks[0].Status != "done" {
		t.Fatalf("正常转码应完成，实际 status=%s err=%s", tasks[0].Status, tasks[0].Error)
	}
	// 替换后 Output 指向最终落位路径（.mp4 源原地顶替）。
	if tasks[0].Output == "" || !tasks[0].Replaced {
		t.Fatalf("替换成功后 Output/Replaced 应被填好：%+v", tasks[0])
	}
}

// TestTranscodeHardlinkSkipIsNotFailure 回归 E7b：
// 源文件是硬链接且未放行时，隔离阶段按策略跳过（Moved 空、Errors 空）。
// 旧实现一律报「原文件移入隔离区失败」并标 failed；现在必须标 skipped 并带原因。
func TestTranscodeHardlinkSkipIsNotFailure(t *testing.T) {
	e, st, root := transcodeTestEngine(t)
	ctx := context.Background()

	src := filepath.Join(root, "movie.mp4")
	makeTestVideo(t, src)
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	id, err := st.UpsertOne(ctx, store.FileInfo{
		Path: src, Volume: root, Name: filepath.Base(src), Size: info.Size(),
		Mtime: info.ModTime().UnixNano(), Ext: ".mp4",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetHash(ctx, id, "transcode-hardlink"); err != nil {
		t.Fatal(err)
	}

	// 入队时还不是硬链接（否则入队阶段就被跳过了，测不到替换阶段）。
	// 入队后立刻造一个硬链接：模拟「转码期间别人给它建了硬链接」，
	// 替换阶段隔离时会按策略跳过。
	if _, err := e.TranscodeStartEx([]string{src}, "compact", ""); err != nil {
		t.Fatalf("入队失败：%v", err)
	}
	if err := os.Link(src, filepath.Join(root, "copy.mp4")); err != nil {
		t.Fatalf("创建硬链接失败：%v", err)
	}
	tasks := waitTranscodeSettled(t, e)
	if len(tasks) != 1 {
		t.Fatalf("应有 1 个任务，实际 %+v", tasks)
	}
	got := tasks[0]
	if got.Status != "skipped" {
		t.Fatalf("硬链接按策略跳过应标 skipped，实际 status=%s err=%s", got.Status, got.Error)
	}
	if !strings.Contains(got.Error, "已跳过") || !strings.Contains(got.Error, "硬链接") {
		t.Fatalf("跳过原因应说明是硬链接，实际 %q", got.Error)
	}
	// M6：跳过文案必须带上新文件路径，不能只藏在日志里。
	if !strings.Contains(got.Error, "新文件") {
		t.Fatalf("跳过文案应提到新文件去向，实际 %q", got.Error)
	}
	if got.Output == "" || !strings.Contains(got.Error, got.Output) {
		t.Fatalf("跳过文案应包含新文件路径 %q，实际 %q", got.Output, got.Error)
	}
	// 原文件必须还在原位（跳过 = 什么都不做）。
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("跳过后原文件应保留：%v", err)
	}
}

// TestTranscodeQueuedCountsOnlyThisBatch 回归 E7c：
// 先跑完一批，再入队 1 个，res.Queued 必须是 1，而不是队列里历史任务总数。
func TestTranscodeQueuedCountsOnlyThisBatch(t *testing.T) {
	e, st, root := transcodeTestEngine(t)
	ctx := context.Background()

	mk := func(name, hash string) string {
		p := filepath.Join(root, name)
		makeTestVideo(t, p)
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		id, err := st.UpsertOne(ctx, store.FileInfo{
			Path: p, Volume: root, Name: name, Size: info.Size(),
			Mtime: info.ModTime().UnixNano(), Ext: ".mp4",
		}, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetHash(ctx, id, hash); err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := mk("first.mp4", "q-1")
	second := mk("second.mp4", "q-2")

	res1, err := e.TranscodeStartEx([]string{first}, "compact", "")
	if err != nil {
		t.Fatalf("第一批入队失败：%v", err)
	}
	if res1.Queued != 1 {
		t.Fatalf("第一批应入队 1 个，实际 %d", res1.Queued)
	}
	waitTranscodeSettled(t, e)

	res2, err := e.TranscodeStartEx([]string{second}, "compact", "")
	if err != nil {
		t.Fatalf("第二批入队失败：%v", err)
	}
	if res2.Queued != 1 {
		t.Fatalf("第二批只入队 1 个，Queued 不应把历史任务算进来：实际 %d", res2.Queued)
	}
	waitTranscodeSettled(t, e)
}
