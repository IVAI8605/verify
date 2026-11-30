// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package lrucache

// 本文件是第二轮修 bug 的 lrucache 回归：
//
//	I7 Put 在锁外读 c.maxBytes，与 Resize 的锁内写构成数据竞争（-race 实测 DATA RACE）；
//	   Get 直接返回内部切片，调用方改写会污染缓存内容。

import (
	"bytes"
	"sync"
	"testing"
)

// TestConcurrentPutResize 回归 I7 的数据竞争：
// Put 的超限判断此前在 c.mu.Lock() 之前读 c.maxBytes，Resize 在锁内写同一字段。
// 必须用 -race 跑（go test -race ./internal/lrucache）。
func TestConcurrentPutResize(t *testing.T) {
	c := New(16, 1<<10)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			c.Put("k", bytes.Repeat([]byte("x"), i%64))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			c.Resize(8+i%16, int64(1<<9)+int64(i%32))
		}
	}()
	wg.Wait()
}

// TestGetReturnsCopy 回归 I7 的第二半：Get 返回内部切片时调用方改写会污染缓存，
// 后续读取拿到被篡改的内容。改为返回副本。
func TestGetReturnsCopy(t *testing.T) {
	c := New(4, 1<<10)
	c.Put("k", []byte("abc"))

	v, ok := c.Get("k")
	if !ok {
		t.Fatal("k 应命中")
	}
	v[0] = 'X'

	again, ok := c.Get("k")
	if !ok {
		t.Fatal("k 应仍命中")
	}
	if string(again) != "abc" {
		t.Fatalf("调用方改写返回值不应污染缓存，实际 %q", string(again))
	}
}
