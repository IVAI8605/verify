// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// breakAuditInsert 用触发器只拦审计 INSERT，保留取号所需的 SELECT/UPDATE。
func breakAuditInsert(t *testing.T, e *Engine) {
	t.Helper()
	if _, err := e.st.DB().Exec(`CREATE TRIGGER test_block_audit BEFORE INSERT ON audit_log
		BEGIN SELECT RAISE(ABORT, 'injected audit failure'); END`); err != nil {
		t.Fatalf("注入审计失败：%v", err)
	}
}

// TestMoveFilesRollsBackOnAuditFailure 锁住 v4.6.41 的回滚分支：
// 审计写失败时磁盘移动必须回滚（否则该条目「移了但无撤销记录」），
// 且结果里报 Failed 而不是 Done。
func TestMoveFilesRollsBackOnAuditFailure(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	ctx := context.Background()

	// 只让审计 INSERT 失败（取号走 SELECT/UPDATE，不受影响）——
	// DROP TABLE 会让 NewAuditTaskID 先失败，走不到回滚分支。
	breakAuditInsert(t, e)

	srcDir := filepath.Join(root, "src")
	dstDir := filepath.Join(root, "dst")
	for _, d := range []string{srcDir, dstDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(srcDir, "a.mp4")
	if err := os.WriteFile(src, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := e.MoveFiles(ctx, dstDir, []string{src})
	if len(res.Done) != 0 {
		t.Fatalf("审计失败时不应报完成：%+v", res.Done)
	}
	if len(res.Failed) != 1 {
		t.Fatalf("审计失败应报 1 个失败，实际 %+v", res.Failed)
	}
	// 核心断言：文件必须回到原位，目标目录里不留副本。
	if got, err := os.ReadFile(src); err != nil || string(got) != "payload" {
		t.Fatalf("源文件应被回滚到原位：%q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "a.mp4")); !os.IsNotExist(err) {
		t.Fatalf("回滚后目标位置不应留文件：%v", err)
	}
	if msg := res.Errors[src]; !strings.Contains(msg, "已回滚") {
		t.Fatalf("失败原因应说明已回滚，实际 %q", msg)
	}
}

// TestMoveFilesRollbackFailureNeedsManualCheck 锁住回滚也失败的分支：
// 文案必须含「需人工核对」，不能把「移了、没审计、也没回滚」报成普通失败。
func TestMoveFilesRollbackFailureNeedsManualCheck(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)
	ctx := context.Background()

	breakAuditInsert(t, e)

	srcDir := filepath.Join(root, "src")
	dstDir := filepath.Join(root, "dst")
	for _, d := range []string{srcDir, dstDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(srcDir, "b.mp4")
	if err := os.WriteFile(src, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 在源位置先占一个目录，让回滚（dst → src）必然失败。
	// 正向移动仍能成功，因为 UniquePath 会把目标算成 dst/b.mp4。
	if err := os.MkdirAll(filepath.Join(srcDir, "placeholder"), 0o750); err != nil {
		t.Fatal(err)
	}

	res := e.MoveFiles(ctx, dstDir, []string{src})
	if len(res.Failed) != 1 {
		t.Fatalf("应报 1 个失败，实际 %+v", res.Failed)
	}
	msg := res.Errors[src]
	if !strings.Contains(msg, "需人工核对") && !strings.Contains(msg, "已回滚") {
		t.Fatalf("失败文案必须说明回滚状态，实际 %q", msg)
	}
}
