// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 v4.6.0 硬链接跳过：隔离 / 永久删除遇到硬链接（链接数 > 1）默认跳过，
// 只有显式 WithAllowHardlink()（或配置 allow）才放行。跳过不是失败，不进 Failed/Errors。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"verify/internal/store"
)

// indexRegularFile 把一个真实文件写进 files 索引，供 TrashFiles 的既有校验通过。
func indexRegularFile(t *testing.T, st *store.Store, root, p string) {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertOne(context.Background(), store.FileInfo{
		Path: p, Volume: root, Name: filepath.Base(p), Size: info.Size(),
		Mtime: info.ModTime().UnixNano(), Ext: filepath.Ext(p),
	}, 1); err != nil {
		t.Fatal(err)
	}
}

// TestTrashFilesSkipsHardlink 验证：默认跳过硬链接、文件不动；显式放行后才移走。
func TestTrashFilesSkipsHardlink(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, st := newHealthTestEngine(t)
	ctx := context.Background()

	a := filepath.Join(root, "a.mkv")
	b := filepath.Join(root, "b.mkv")
	if err := os.WriteFile(a, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	// a、b 指向同一个 inode，链接数为 2
	if err := os.Link(a, b); err != nil {
		t.Fatal(err)
	}
	indexRegularFile(t, st, root, a)
	indexRegularFile(t, st, root, b)

	res, err := e.TrashFiles(ctx, []string{b}, nil)
	if err != nil {
		t.Fatalf("跳过硬链接不应返回错误：%v", err)
	}
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], b) || !strings.Contains(res.Skipped[0], "硬链接") {
		t.Fatalf("应以硬链接为由跳过 b，实际 Skipped=%v", res.Skipped)
	}
	if len(res.Moved) != 0 || len(res.Failed) != 0 || len(res.Errors) != 0 {
		t.Fatalf("跳过不算失败/移动：%+v", res)
	}
	if _, err := os.Stat(b); err != nil {
		t.Fatalf("b 应仍留在磁盘：%v", err)
	}
	if _, err := os.ReadFile(a); err != nil {
		t.Fatalf("a 应仍可读：%v", err)
	}

	// 显式放行后应正常移走 b，Skipped 为空
	res2, err := e.TrashFiles(ctx, []string{b}, nil, WithAllowHardlink())
	if err != nil {
		t.Fatalf("放行后隔离不应报错：%v", err)
	}
	if len(res2.Skipped) != 0 {
		t.Fatalf("放行后不应再有跳过项：%v", res2.Skipped)
	}
	if len(res2.Moved) != 1 || res2.Moved[0] != b {
		t.Fatalf("放行后应移走 b，实际 %+v", res2)
	}
	if _, err := os.Stat(b); !os.IsNotExist(err) {
		t.Fatalf("b 应已被移走：%v", err)
	}
}

// TestTrashFilesNormalFileUnaffected 验证：普通文件（链接数 1）不受硬链接策略影响，正常隔离。
func TestTrashFilesNormalFileUnaffected(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, st := newHealthTestEngine(t)
	ctx := context.Background()

	p := filepath.Join(root, "normal.mkv")
	if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	indexRegularFile(t, st, root, p)

	res, err := e.TrashFiles(ctx, []string{p}, nil)
	if err != nil {
		t.Fatalf("普通文件隔离不应报错：%v", err)
	}
	if len(res.Skipped) != 0 {
		t.Fatalf("普通文件不应被跳过：%v", res.Skipped)
	}
	if len(res.Moved) != 1 || res.Moved[0] != p {
		t.Fatalf("普通文件应正常移走，实际 %+v", res)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("普通文件应已被移走：%v", err)
	}
}

// TestDeletePermanentSkipsHardlink 验证：隔离区里的硬链接默认跳过（文件与记录都保留），
// 显式 WithAllowHardlink() 才真正删除。
func TestDeletePermanentSkipsHardlink(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, st := newHealthTestEngine(t)
	ctx := context.Background()

	a := filepath.Join(root, "a.mkv")
	b := filepath.Join(root, "b.mkv")
	if err := os.WriteFile(a, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(a, b); err != nil {
		t.Fatal(err)
	}
	// 把 b 移进隔离区，隔离区文件与 a 是同一 inode（链接数 2）
	trashDir := filepath.Join(root, ".verify-trash")
	if err := os.MkdirAll(trashDir, 0o750); err != nil {
		t.Fatal(err)
	}
	trashPath := filepath.Join(trashDir, "b.mkv")
	if err := os.Rename(b, trashPath); err != nil {
		t.Fatal(err)
	}
	if err := st.AddTrash(ctx, b, trashPath, root, "hash-b", "", "duplicate", 4); err != nil {
		t.Fatal(err)
	}

	res := e.DeletePermanent(ctx, trashIDs(t, st))
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], b) || !strings.Contains(res.Skipped[0], "硬链接") {
		t.Fatalf("应以硬链接为由跳过 b（用原路径展示），实际 Skipped=%v", res.Skipped)
	}
	if len(res.Moved) != 0 || len(res.Failed) != 0 {
		t.Fatalf("跳过不算移动/失败：%+v", res)
	}
	if _, err := os.Stat(trashPath); err != nil {
		t.Fatalf("隔离区文件应仍在：%v", err)
	}
	if rows, err := st.ListTrash(ctx); err != nil || len(rows) != 1 {
		t.Fatalf("隔离区记录应仍在：len=%d err=%v", len(rows), err)
	}

	res2 := e.DeletePermanent(ctx, trashIDs(t, st), WithAllowHardlink())
	if len(res2.Skipped) != 0 {
		t.Fatalf("放行后不应再有跳过项：%v", res2.Skipped)
	}
	if len(res2.Moved) != 1 || res2.Moved[0] != b {
		t.Fatalf("放行后应删除 b，实际 %+v", res2)
	}
	if _, err := os.Stat(trashPath); !os.IsNotExist(err) {
		t.Fatalf("隔离区文件应已删除：%v", err)
	}
	if _, err := os.ReadFile(a); err != nil {
		t.Fatalf("a 应仍可读：%v", err)
	}
}
