// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 v4.6.26（第十五轮审计，中危）：
// 取消/闸门冲突后没轮到执行的任务此前被静默丢弃——接口回 200 且
// done+failed 之和小于提交数，用户无从判断哪些没动（replace 模式下审计断链）。

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestTrimIntrosCanceledJobsAccounted(t *testing.T) {
	if _, err := os.Stat("/usr/bin/ffmpeg"); err != nil {
		if _, err2 := os.Stat("/usr/local/bin/ffmpeg"); err2 != nil {
			t.Skip("未找到 ffmpeg，跳过")
		}
	}
	e, _, root := newMoveDirEngine(t)
	a := filepath.Join(root, "a.mp4")
	b := filepath.Join(root, "b.mp4")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 发起即取消：feedJobs 一发就停，worker 取不到任务
	res := e.TrimIntros(ctx, []TrimJob{
		{Path: a, GroupKey: "g", Offset: 5, Mode: "fast"},
		{Path: b, GroupKey: "g", Offset: 5, Mode: "fast"},
	})
	if len(res.Unprocessed) != 2 {
		t.Fatalf("取消后两个任务都应计入 Unprocessed，实际 %+v", res)
	}
	if len(res.Done) != 0 || len(res.Failed) != 0 {
		t.Fatalf("取消时不应有完成/失败，实际 done=%d failed=%d", len(res.Done), len(res.Failed))
	}
}
