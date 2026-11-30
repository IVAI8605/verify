// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package watch

import (
	"sync/atomic"
	"testing"
)

// TestWatchRootReaddedAfterRecreate 回归 I1：目录删除后同名重建必须重新监控。
// 旧实现 roots[root] 只在 60s 卷轮询时才清理非卷根，而 rm -rf dir && mkdir dir
// 在 60 秒内完成时，inotify 已随删除移除，watchRoot 却因 roots 命中直接放行，
// 该子树后续全部不进索引。修复后 Remove/Rename 同步清登记，重建时会再次 Add。
func TestWatchRootReaddedAfterRecreate(t *testing.T) {
	var adds int32
	w := &Watcher{
		roots: map[string]bool{},
		add: func(string) error {
			atomic.AddInt32(&adds, 1)
			return nil
		},
	}
	dir := t.TempDir()

	// Create
	if !w.watchRoot(dir) {
		t.Fatal("首次监控应成功")
	}
	if got := atomic.LoadInt32(&adds); got != 1 {
		t.Fatalf("首次监控应调用 add 一次，实际 %d", got)
	}

	// Remove：删除事件应清掉登记
	w.forgetPath(dir)

	// Create（同名重建）：必须重新调用 add
	if !w.watchRoot(dir) {
		t.Fatal("重建后应重新监控")
	}
	if got := atomic.LoadInt32(&adds); got != 2 {
		t.Fatalf("同名目录重建后 add 应被调用两次，实际 %d", got)
	}
}

// TestForgetPathClearsPrefixes 验证 forgetPath 同时清掉子目录前缀，且不误伤
// 缺分隔符边界的兄弟目录（/vol1/a 不能影响 /vol1/ab）。
func TestForgetPathClearsPrefixes(t *testing.T) {
	w := &Watcher{roots: map[string]bool{
		"/vol1/a":     true,
		"/vol1/a/b":   true,
		"/vol1/ab":    true,
		"/vol1/other": true,
	}}
	w.forgetPath("/vol1/a")
	if w.roots["/vol1/a"] || w.roots["/vol1/a/b"] {
		t.Fatalf("应删除 /vol1/a 及其子目录前缀，实际 %v", w.roots)
	}
	if !w.roots["/vol1/ab"] {
		t.Fatal("不应误删 /vol1/ab（缺分隔符边界）")
	}
	if !w.roots["/vol1/other"] {
		t.Fatal("不应误删无关目录 /vol1/other")
	}
}
