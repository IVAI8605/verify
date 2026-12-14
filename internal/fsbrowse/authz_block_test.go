package fsbrowse

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// blackHoleSocket 起一个只 accept 不回复的 unix socket，模拟「宿主 API 卡住」。
func blackHoleSocket(t *testing.T, path string) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("监听临时 socket 失败：%v", err)
	}
	var conns []net.Conn
	var mu sync.Mutex
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c) // 故意不读不写：让客户端一直等到超时
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		for _, c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
	})
}

// TestDiscoverColdStartSingleFlight 验证「缓存为空时并发请求只查一次」。
//
// 背景缺陷（2026-12-14 自检）：discoverWithSource 把「查询宿主 API」放在
// discoverMu 锁内，缓存过期时 N 个并发请求会串行排队，每个各等一次超时
// —— 首页/目录树/概览同时刷新时，界面会卡成好几秒。
func TestDiscoverColdStartSingleFlight(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "api.sock")
	blackHoleSocket(t, sock)

	oldSock, oldTO, oldTTL := apiSocketPath, apiTimeout, discoverTTL
	apiSocketPath, apiTimeout, discoverTTL = sock, 200*time.Millisecond, time.Hour
	t.Setenv("TRIM_API_TOKEN", "test-token")
	ResetDiscoverCache()
	t.Cleanup(func() {
		refreshMu.Lock()
		refreshMu.Unlock()
		apiSocketPath, apiTimeout, discoverTTL = oldSock, oldTO, oldTTL
		ResetDiscoverCache()
	})

	const n = 4
	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = discoverWithSource(context.Background())
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)

	// 串行会 n×200ms=800ms；单飞应当只付一次超时的代价（留 2 倍余量防抖动）
	if elapsed > 2*apiTimeout {
		t.Fatalf("冷启动 %d 个并发调用耗时 %v，说明查询在锁内串行了（单飞应约 %v）", n, elapsed, apiTimeout)
	}
}

// TestDiscoverStaleCacheDoesNotBlock 验证「有旧缓存时立刻返回，不被网络调用拖住」。
func TestDiscoverStaleCacheDoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "api.sock")

	oldSock, oldTO, oldTTL := apiSocketPath, apiTimeout, discoverTTL
	apiSocketPath, apiTimeout, discoverTTL = sock, 800*time.Millisecond, 50*time.Millisecond
	t.Setenv("TRIM_API_TOKEN", "test-token")

	authorized := filepath.Join(dir, "share")
	if err := os.Mkdir(authorized, 0o755); err != nil {
		t.Fatal(err)
	}
	// 第一轮：用环境变量兜底拿到一份有效清单（socket 不存在 → API 失败 → 回退 env）
	t.Setenv("TRIM_DATA_ACCESSIBLE_PATHS", authorized)
	ResetDiscoverCache()
	got, source, _ := discoverWithSource(context.Background())
	if len(got) != 1 || source != "env" {
		t.Fatalf("首轮应回退环境变量并拿到 1 个目录，实际 %v / %s", got, source)
	}
	t.Cleanup(func() {
		// 等后台刷新跑完再还原全局变量，否则 -race 会报测试自己改了别人在用的变量
		refreshMu.Lock()
		refreshMu.Unlock()
		apiSocketPath, apiTimeout, discoverTTL = oldSock, oldTO, oldTTL
		ResetDiscoverCache()
	})

	// 第二轮：缓存刚过期，宿主 API 卡住（0.8 秒）。调用方必须立刻拿到旧清单。
	blackHoleSocket(t, sock)
	time.Sleep(60 * time.Millisecond)
	start := time.Now()
	got2, _, _ := discoverWithSource(context.Background())
	elapsed := time.Since(start)
	if elapsed > 300*time.Millisecond {
		t.Fatalf("缓存过期后调用被网络调用阻塞了 %v（应立刻返回旧值、后台刷新）", elapsed)
	}
	if len(got2) != 1 || got2[0] != authorized {
		t.Fatalf("缓存过期期间应返回旧清单，实际 %v", got2)
	}
}
