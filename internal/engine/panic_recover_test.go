// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 E10：扫描/健康检测的后台 goroutine 没有 recover，任何 panic 都会
// 直接崩掉整个进程（正在跑的转码/隔离等全部丢失，界面永远停在「扫描中」）。
//
// 观测点：用例在扫描第 2 批、健康检测刚开始时注入 panic，断言进程存活、
// 状态被复位成 idle、计数冻结已解除。

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"verify/internal/health"
	"verify/internal/store"
)

// TestScanPanicRecoversToIdle 回归 E10（扫描）：
// 在第二批枚举结果入库后 panic，扫描 goroutine 必须 recover 并复位状态。
func TestScanPanicRecoversToIdle(t *testing.T) {
	e, st, root := newMoveDirEngine(t)
	conf := *e.cfg.Get()
	conf.TaskGuardEnabled = false
	if err := e.cfg.Replace(&conf); err != nil {
		t.Fatal(err)
	}

	// 造够 2 批枚举（每批 500）的小文件。
	const files = 1100
	for i := 0; i < files; i++ {
		p := filepath.Join(root, fmt.Sprintf("f-%04d.txt", i))
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var seen int
	testScanFlushHook = func() {
		seen++
		if seen == 2 {
			panic("测试注入：第二批入库后崩溃")
		}
	}
	t.Cleanup(func() { testScanFlushHook = nil })

	if err := e.StartScanMode(ScanModeQuick); err != nil {
		t.Fatalf("启动扫描失败：%v", err)
	}

	// 等 goroutine 结束（panic 被 recover 后 running 会置回 false）。
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if !e.IsRunning() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if e.IsRunning() {
		t.Fatal("扫描 panic 后 running 应被复位为 false")
	}
	if got := e.State().Phase; got != "idle" {
		t.Fatalf("扫描 panic 后 Phase 应为 idle，实际 %q", got)
	}
	if e.State().Running {
		t.Fatal("扫描 panic 后 State.Running 应为 false")
	}
	if seen < 2 {
		t.Fatalf("测试钩子应在第 2 批触发，实际只跑了 %d 批", seen)
	}

	// 计数冻结必须解除。判定口径与 store.TestCountsFrozenKeepsCache 一致：
	// 先建缓存 → 写一条新文件 → InvalidateCounts（扫描写路径会持续调用）→ 再读。
	// 若还冻结着，InvalidateCounts 是 no-op，Counts 仍返回旧值；解冻后才会重新聚合。
	before, err := st.Counts(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "after-recover.txt")
	if err := os.WriteFile(p, []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertOne(t.Context(), store.FileInfo{
		Path: p, Volume: root, Name: "after-recover.txt", Size: 1, Mtime: 1, Ext: ".txt",
	}, 1); err != nil {
		t.Fatal(err)
	}
	st.InvalidateCounts()
	after, err := st.Counts(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if after.Files <= before.Files {
		t.Fatalf("计数缓存未解冻（SetCountsFrozen(false) 没执行？）：before=%d after=%d", before.Files, after.Files)
	}
}

// TestHealthPanicRecoversToIdle 回归 E10（健康检测）：
// runHealth 一进入就 panic，StartHealth 的 recover 必须把进度复位成 idle。
func TestHealthPanicRecoversToIdle(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	testHealthRunPanicHook = func() { panic("测试注入：健康检测崩溃") }
	t.Cleanup(func() { testHealthRunPanicHook = nil })

	if err := e.StartHealth(health.KindEmpty, HealthOptions{Roots: []string{root}}); err != nil {
		t.Fatalf("启动检测失败：%v", err)
	}
	p := waitHealth(t, e)
	if p.Status != HealthIdle {
		t.Fatalf("健康检测 panic 后状态应复位成 idle，实际 %q（msg=%q）", p.Status, p.Message)
	}
	if e.HealthRunning() {
		t.Fatal("健康检测 panic 后不应仍显示 running")
	}
	// 必须还能再次启动（复位把 cancel 与 running 都清了）。
	testHealthRunPanicHook = nil
	if err := e.StartHealth(health.KindEmpty, HealthOptions{Roots: []string{root}}); err != nil {
		t.Fatalf("panic 复位后应能再次启动检测：%v", err)
	}
	_ = waitHealth(t, e)
}
