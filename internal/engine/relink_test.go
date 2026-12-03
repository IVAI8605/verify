// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestRelinkStaleTmpNotOwned 锁住「临时名被非本程序文件占用」分支（v4.6.42 补测）：
// 上一轮中断留下的 <名>.duplink.tmp 若不是指向保留者的硬链接（备份工具/下载器
// 残留），必须保留不动——旧代码会无条件删掉，与「永不永久删除」冲突。
// 随后 os.Link 因 EEXIST 失败，目标文件不被触碰。
func TestRelinkStaleTmpNotOwned(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	ctx := context.Background()

	keep := filepath.Join(root, "keep.mp4")
	target := filepath.Join(root, "dup.mp4")
	tmp := target + relinkTmpSuffix
	for _, p := range []string{keep, target, tmp} {
		if err := os.WriteFile(p, []byte("content-"+filepath.Base(p)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	res := e.RelinkFiles(ctx, keep, []string{target})
	if res.OKCount != 0 {
		t.Fatalf("目标被占用时应 0 个成功，实际 %d", res.OKCount)
	}
	if len(res.Items) != 1 || res.Items[0].OK {
		t.Fatalf("应有一个失败条目：%+v", res.Items)
	}
	// 三个文件都必须原样保留（目标内容不变、临时文件不删）。
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "content-dup.mp4" {
		t.Fatalf("目标文件不应被触碰：%q %v", got, err)
	}
	if _, err := os.Stat(tmp); err != nil {
		t.Fatalf("非本程序占用的临时文件必须保留：%v", err)
	}
}

// TestRelinkRenameFailureRecyclesTmp 锁住 rename 失败后临时链接回收：
// 目标位置是目录时 os.Rename 失败，临时链接必须被回收而不是留在目录里。
func TestRelinkRenameFailureRecyclesTmp(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	ctx := context.Background()

	keep := filepath.Join(root, "keep.mp4")
	target := filepath.Join(root, "dup.mp4")
	if err := os.WriteFile(keep, []byte("k"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 目标位置放一个目录：rename(tmp, dir) 必然失败。
	if err := os.MkdirAll(target, 0o750); err != nil {
		t.Fatal(err)
	}

	res := e.RelinkFiles(ctx, keep, []string{target})
	if res.OKCount != 0 {
		t.Fatalf("rename 失败时应 0 个成功，实际 %d", res.OKCount)
	}
	if _, err := os.Stat(target + relinkTmpSuffix); !os.IsNotExist(err) {
		t.Fatalf("rename 失败后临时链接应被回收，实际仍存在：%v", err)
	}
}

// TestRelinkAuditFailureMarksProblem 锁住审计写失败分支（v4.6.41 新增）：
// 硬链接替换已完成（内容已消费），审计写失败必须记为问题条目（OK=false），
// 不能静默算成功——用户需要知道这条要人工核对。
func TestRelinkAuditFailureMarksProblem(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	ctx := context.Background()

	if _, err := e.st.DB().Exec("DROP TABLE audit_log"); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(root, "keep.mp4")
	target := filepath.Join(root, "dup.mp4")
	for _, p := range []string{keep, target} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	res := e.RelinkFiles(ctx, keep, []string{target})
	if res.OKCount != 0 {
		t.Fatalf("审计失败时不应算成功，实际 %d", res.OKCount)
	}
	if len(res.Items) != 1 || res.Items[0].OK {
		t.Fatalf("审计失败必须记为问题条目：%+v", res.Items)
	}
	if res.Items[0].Reason == "" {
		t.Fatal("问题条目必须带原因")
	}
}
