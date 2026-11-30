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
	"verify/internal/taskguard"
)

// lastTaskResult 取最近一条指定类型任务的收尾 result（无则空串）。
func lastTaskResult(e *Engine, kind taskguard.Kind) string {
	_, hist := e.TaskSnapshot()
	res := ""
	for _, r := range hist {
		if r.Kind == kind {
			res = r.Result
		}
	}
	return res
}

// waitTaskResult 轮询等待某类任务写入历史（running 先变 false，doneGuard 稍后才落历史）。
func waitTaskResult(t *testing.T, e *Engine, kind taskguard.Kind) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if r := lastTaskResult(e, kind); r != "" {
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	return ""
}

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
	// I2：panic 后必须取消 ctx，残留 walker 不能再往统计里累加（否则会污染下一次扫描）。
	statsSnap := e.stats.scannedFiles.Load()
	time.Sleep(100 * time.Millisecond)
	if got := e.stats.scannedFiles.Load(); got != statsSnap {
		t.Fatalf("扫描 panic 后仍有残留 walker 在累加统计：%d → %d", statsSnap, got)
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
	// I3：panic 收尾后历史 result 必须是 panic，不能是硬编码的 done（否则前端显示「已完成」）。
	if got := waitTaskResult(t, e, taskguard.KindHealth); got != "panic" {
		t.Fatalf("健康检测 panic 后历史 result 应为 panic，实际 %q", got)
	}
	// 必须还能再次启动（复位把 cancel 与 running 都清了）。
	testHealthRunPanicHook = nil
	if err := e.StartHealth(health.KindEmpty, HealthOptions{Roots: []string{root}}); err != nil {
		t.Fatalf("panic 复位后应能再次启动检测：%v", err)
	}
	_ = waitHealth(t, e)
}

// TestScanPanicRecordsPanicResult 回归 I3：扫描 panic 后，最近长任务历史里的
// result 必须是 panic，而不是硬编码的 done（否则前端渲染成「已完成」）。
// 需要在 taskguard 开启的引擎上跑（默认配置即开启），才会落历史。
func TestScanPanicRecordsPanicResult(t *testing.T) {
	e, _, root := newMoveDirEngine(t)

	// 造够 2 批枚举（每批 500）的小文件，再用钩子在第 2 批后注入 panic。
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
			panic("测试注入：扫描崩溃（历史 result 校验）")
		}
	}
	t.Cleanup(func() { testScanFlushHook = nil })

	if err := e.StartScanMode(ScanModeQuick); err != nil {
		t.Fatalf("启动扫描失败：%v", err)
	}
	if got := waitTaskResult(t, e, taskguard.KindScan); got != "panic" {
		t.Fatalf("扫描 panic 后历史 result 应为 panic，实际 %q", got)
	}
}

// TestScanPanicRecoverIgnoresStaleSeq 回归 I2：panic 收尾只在扫描序号仍是当前值时
// 才复位运行态。序号已经变了（用户已发起新扫描）时，旧 goroutine 不得清掉新扫描状态。
func TestScanPanicRecoverIgnoresStaleSeq(t *testing.T) {
	e, _, _ := newMoveDirEngine(t)

	e.mu.Lock()
	e.scanSeq = 2
	e.running = true
	e.state = State{Phase: "scan", Running: true, Message: "新扫描运行中"}
	e.mu.Unlock()

	if e.resetScanAfterPanic(1) {
		t.Fatal("序号不匹配（旧 goroutine）时不应复位新扫描状态")
	}
	if !e.IsRunning() || e.State().Phase != "scan" {
		t.Fatalf("新扫描状态被旧 goroutine 清掉了：running=%v phase=%q", e.IsRunning(), e.State().Phase)
	}

	if !e.resetScanAfterPanic(2) {
		t.Fatal("序号匹配时应复位")
	}
	if e.IsRunning() || e.State().Phase != "idle" {
		t.Fatalf("序号匹配时应收尾成 idle：running=%v phase=%q", e.IsRunning(), e.State().Phase)
	}
}
