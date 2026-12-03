// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 v4.6.24（第十四轮审计，高危）：
// 替换段的 defer unlockReplace() 写在任务循环里，defer 的作用域是整个 goroutine
// 函数——第一个任务替换完不会解锁，第二个任务 lockWrites() 直接自锁（opMu 不可重入），
// 转码 goroutine 永久挂起、全应用写操作假死。
// 用例：一次入队 2 个任务（replace 场景），两个都必须走完替换段并落 done。

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTranscodeReplaceSegmentNotHeldAcrossTasks(t *testing.T) {
	e, st, root := transcodeTestEngine(t)
	src := filepath.Join(root, "a.mkv")
	dst := filepath.Join(root, "b.mkv")
	makeTestVideo(t, src)
	makeTestVideo(t, dst)
	// 替换段要求原文件在索引里（否则报「索引中不存在该文件」）。
	e.UpdatePath(src)
	e.UpdatePath(dst)

	// replace=true 走隔离 → 顶替 → 索引 → 审计 的替换段（持写锁）。
	if _, err := e.TranscodeStartEx([]string{src, dst}, "balanced", "1080"); err != nil {
		t.Fatal(err)
	}
	tasks := waitTranscodeSettled(t, e)

	if len(tasks) != 2 {
		t.Fatalf("应有两个任务，实际 %d：%+v", len(tasks), tasks)
	}
	for _, x := range tasks {
		if x.Status != "done" {
			t.Fatalf("每个任务都应完成替换（第二个任务会被 opMu 自锁卡死）：%+v", x)
		}
	}
	if _, err := os.Stat(src); err == nil {
		t.Fatal("replace 模式下原文件应已被隔离（src 不应存在）")
	}
	_ = st
}
