// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 第二轮修 bug 的回归用例（I1：full_rescan_hours 溢出 panic）。

import (
	"context"
	"testing"
	"time"
)

// TestFullRescanIntervalNoOverflow 直接打溢出元凶：hours > 2562047 时
// time.Duration(hours)*time.Hour 会变成负数，time.NewTicker 对 non-positive
// interval 直接 panic，整个进程崩掉；而坏值已落盘 → 每次启动都崩，
// 用户只能手改 config.json 才能启动。
func TestFullRescanIntervalNoOverflow(t *testing.T) {
	// 越界/溢出值一律 ok=false（不建 ticker），绝不能返回负数 Duration。
	for _, hours := range []int{3000000, 2562048, 1 << 40, 8761, 0, -1, -3000000} {
		d, ok := fullRescanInterval(hours)
		if ok {
			t.Errorf("full_rescan_hours=%d 不应建 ticker（会 panic 或语义越界）", hours)
		}
		if d != 0 {
			t.Errorf("full_rescan_hours=%d 返回了非零间隔 %v", hours, d)
		}
	}

	// 合法值必须换算正确，别把功能一起挡死。
	cases := map[int]time.Duration{
		1:    time.Hour,
		24:   24 * time.Hour,
		168:  168 * time.Hour,
		8760: 8760 * time.Hour,
	}
	for hours, want := range cases {
		d, ok := fullRescanInterval(hours)
		if !ok {
			t.Errorf("full_rescan_hours=%d 应合法", hours)
			continue
		}
		if d != want {
			t.Errorf("full_rescan_hours=%d 换算成 %v，期望 %v", hours, d, want)
		}
	}
}

// TestScheduleFullRescanNoPanic 用关闭值（0）调用 ScheduleFullRescan 必须立即返回，
// 不建 ticker、不阻塞。这条走的是 Engine 上的真实入口，覆盖 fullRescanInterval
// 到 ScheduleFullRescan 的接线：漏接一道 return 就会在这里卡住。
func TestScheduleFullRescanNoPanic(t *testing.T) {
	e, _ := newHealthTestEngine(t)
	cfg := e.cfg.Get()
	cfg.FullRescanHours = 0
	if err := e.cfg.Replace(cfg); err != nil {
		t.Fatalf("写入 full_rescan_hours=0 失败：%v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		e.ScheduleFullRescan(context.Background())
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("full_rescan_hours=0 时 ScheduleFullRescan 未立即返回（疑似建了 ticker）")
	}
}

// TestScheduleFullRescanValidValueKeepsRunning 合法值仍然要真的起 ticker（不能一律 return）。
func TestScheduleFullRescanValidValueKeepsRunning(t *testing.T) {
	e, _ := newHealthTestEngine(t)
	cfg := e.cfg.Get()
	cfg.FullRescanHours = 24
	if err := e.cfg.Replace(cfg); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.ScheduleFullRescan(ctx)
	}()
	// 合法值会一直等 ticker，所以 300ms 内不该返回。
	select {
	case <-done:
		cancel()
		t.Fatal("合法 full_rescan_hours=24 时 ScheduleFullRescan 不应立即返回")
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 取消后 ScheduleFullRescan 应退出")
	}
}
