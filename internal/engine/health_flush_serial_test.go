// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 E9：runHealth 的 flush 把落库放在锁外且没有写互斥，
// 多个 worker 同时 flush 时会有多个事务并发写 SQLite（慢盘上直接 database is locked，
// 该批结果静默丢失）。修法是补一把只覆盖落库的写互斥（与 health_all.go 同口径）。
//
// 观测手段：testHealthWriteHook 在落库临界区内被调用，用例借此统计「同时在写库的
// worker 数」。有互斥时恒为 1；没有互斥时会出现 >1 的并发写。

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"verify/internal/health"
)

// TestHealthFlushWritesSerialized 回归 E9：
// 4 worker、每批 100 跑一次空文件检测，断言：
//  1. 任何时刻最多一个 worker 在写库（写互斥生效）；
//  2. 没有「分批写入文件健康结果失败」的计数（errCnt==0）。
func TestHealthFlushWritesSerialized(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	ctx := context.Background()

	// 造足够多的空文件：8 个 worker、每批 100，会触发很多次并发 flush。
	const files = 1600
	for i := 0; i < files; i++ {
		p := filepath.Join(root, fmt.Sprintf("empty-%04d.bin", i))
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var inFlight, maxInFlight int64
	var once sync.Once
	testHealthWriteHook = func() {
		n := atomic.AddInt64(&inFlight, 1)
		// 记录历史最大并发写数；>1 就说明写互斥没起作用。
		for {
			cur := atomic.LoadInt64(&maxInFlight)
			if n <= cur || atomic.CompareAndSwapInt64(&maxInFlight, cur, n) {
				break
			}
		}
		if n > 1 {
			once.Do(func() { t.Logf("检测到并发写库：%d 个 worker 同时进入落库临界区", n) })
		}
		// 拉宽窗口：让并发写的重叠更容易被观测到。
		time.Sleep(2 * time.Millisecond)
		atomic.AddInt64(&inFlight, -1)
	}
	t.Cleanup(func() { testHealthWriteHook = nil })

	if err := e.StartHealth(health.KindEmpty, HealthOptions{Roots: []string{root}, Workers: 8}); err != nil {
		t.Fatalf("启动检测失败：%v", err)
	}
	p := waitHealth(t, e)
	_ = ctx

	if p.Status != HealthDone {
		t.Fatalf("检测应完成，实际 %+v", p)
	}
	if got := atomic.LoadInt64(&maxInFlight); got != 1 {
		t.Fatalf("落库必须串行，实测最大并发写数=%d（说明 writeMu 没生效）", got)
	}
	if p.Errors != 0 {
		t.Fatalf("不应出现分批写入失败，实际 Errors=%d", p.Errors)
	}
	// 结果必须完整落库：每批都写入，不能丢。
	rows, err := e.st.ListHealthResults(context.Background(), string(health.KindEmpty), 5000, 0)
	if err != nil {
		t.Fatalf("读取结果失败：%v", err)
	}
	if len(rows) != files {
		t.Fatalf("应落库 %d 条结果，实际 %d", files, len(rows))
	}
}
