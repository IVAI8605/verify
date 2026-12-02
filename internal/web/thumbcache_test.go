// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestThumbCachePrune 审查 D-2 回归：磁盘缓存超限时按 mtime 从旧到新淘汰。
func TestThumbCachePrune(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, size int, age time.Duration) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-age)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	// 缩略图缓存文件名是 SHA-256 十六进制 + .jpg；v4.6.11 起清理只认这个命名。
	na := strings.Repeat("a", 64) + ".jpg"
	nb := strings.Repeat("b", 64) + ".jpg"
	nc := strings.Repeat("c", 64) + ".jpg"
	nd := strings.Repeat("d", 64) + ".jpg"
	write(na, 100, 3*time.Hour) // 最旧，先删
	write(nb, 100, 2*time.Hour)
	write(nc, 100, 1*time.Hour)               // 最新，保留
	write("keep.txt", 10, 0)                  // 非 jpg 不动
	write("real-photo.jpg", 100, 4*time.Hour) // 非本程序生成，即使 .jpg 也不得删

	// 上限 250：删除 a 后 total=200 已达标 → b、c 保留
	thumbCachePrune(dir, 250)

	if _, err := os.Stat(filepath.Join(dir, na)); !os.IsNotExist(err) {
		t.Fatal("最旧的缩略图应被淘汰")
	}
	if _, err := os.Stat(filepath.Join(dir, nb)); err != nil {
		t.Fatal("b 应保留（总量已达标）")
	}
	if _, err := os.Stat(filepath.Join(dir, nc)); err != nil {
		t.Fatal("c 应保留")
	}
	if _, err := os.Stat(filepath.Join(dir, "keep.txt")); err != nil {
		t.Fatal("非 jpg 文件不应被清理")
	}
	if _, err := os.Stat(filepath.Join(dir, "real-photo.jpg")); err != nil {
		t.Fatal("非缓存命名的 .jpg 不应被清理")
	}
	// 不超限时不删
	write(nd, 100, 4*time.Hour)
	thumbCachePrune(dir, 1000)
	for _, n := range []string{nb, nc, nd} {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Fatalf("未超限时不应删除 %s", n)
		}
	}
}

// TestThumbCachePruneStaleTmp v4.6.9 回归：缩略图改原子写后会留下「<哈希>.jpg.tmpNNN」，
// 正常 rename 后消失，进程被中断时残留；这些残留既不是 .jpg 也不该永久留在缓存目录。
// 过期（超过 thumbTmpStaleAfter）要回收，未过期的（可能正在被并发写入）必须保留。
func TestThumbCachePruneStaleTmp(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, size int, age time.Duration) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-age)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	base := strings.Repeat("a", 64) + ".jpg"
	staleTmp := base + ".tmp123456"
	freshTmp := strings.Repeat("b", 64) + ".jpg.tmp999"
	regular := strings.Repeat("c", 64) + ".jpg"
	write(staleTmp, 50, 3*time.Hour)           // 中断残留，应回收
	write(freshTmp, 50, 2*time.Minute)         // 可能是并发写入中，应保留
	write(regular, 100, 2*time.Hour)           // 未超配额，不应删
	write("user-file.tmp123", 50, 3*time.Hour) // 非本程序命名，不得按 .tmp 误删

	// 上限足够大：不触发按体积淘汰，验证临时文件回收与配额判定互不影响
	thumbCachePrune(dir, 1<<20)

	if _, err := os.Stat(filepath.Join(dir, staleTmp)); !os.IsNotExist(err) {
		t.Fatal("过期的原子写临时文件应被回收")
	}
	if _, err := os.Stat(filepath.Join(dir, freshTmp)); err != nil {
		t.Fatal("未过期的临时文件不应删除（可能正在写入）")
	}
	if _, err := os.Stat(filepath.Join(dir, regular)); err != nil {
		t.Fatal("未超配额时不应删除缩略图")
	}
	if _, err := os.Stat(filepath.Join(dir, "user-file.tmp123")); err != nil {
		t.Fatal("非缓存命名的 .tmp 文件不应被清理")
	}
}
