// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 E6：审计取号失败被吞掉后照常改名/移动。
//
// 后果：文件已经改名，审计行却挂在 task_id=0 上，前端拿到的 task_id 是 0，
// 这批操作再也撤销不了。三条入口（组内统一命名、单文件改名、批量移动）同属一类。
//
// 失败注入：让 meta 表不可写（DROP TABLE meta），NewAuditTaskID 必然报错，
// 生产代码无需测试钩子。

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// breakAuditSeq 破坏审计取号依赖的 meta 表，使 NewAuditTaskID 必然失败。
func breakAuditSeq(t *testing.T, e *Engine) {
	t.Helper()
	if _, err := e.st.DB().Exec(`DROP TABLE meta`); err != nil {
		t.Fatalf("注入取号失败：%v", err)
	}
}

// TestRenameGroupAbortsWhenTaskIDFails 回归 E6（组内统一命名）：
// 取号失败必须整批中止：不改名、不写 TaskID:0 的审计行、每条都进 Failed。
func TestRenameGroupAbortsWhenTaskIDFails(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, st := newHealthTestEngine(t)
	ctx := context.Background()

	// 标杆在另一个目录（同目录的目标会被判「无需改名」），两个目标才是要统一命名的。
	baseDir := filepath.Join(root, "base")
	subDir := filepath.Join(root, "sub")
	for _, d := range []string{baseDir, subDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	base := filepath.Join(baseDir, "合集.mkv")
	if err := os.WriteFile(base, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	indexRegularFile(t, st, root, base)
	var targets []string
	for _, n := range []string{"b.mkv", "c.mkv"} {
		p := filepath.Join(subDir, n)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		indexRegularFile(t, st, root, p)
		targets = append(targets, p)
	}
	breakAuditSeq(t, e)

	res := e.RenameGroupTo(ctx, base, targets)
	if len(res.Done) != 0 {
		t.Fatalf("取号失败时不应有成功条目：%+v", res.Done)
	}
	if len(res.Failed) != len(targets) {
		t.Fatalf("每条都应计入 Failed，实际 %+v", res)
	}
	// 磁盘必须原封不动。
	for _, p := range targets {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("取号失败时不应改名，%s 应仍存在：%v", p, err)
		}
	}
	// 不能留下 task_id=0 的审计行。
	var n int
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log WHERE task_id=0`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("不应写入 task_id=0 的审计行，实际 %d 条", n)
	}
}

// TestRenameOneAbortsWhenTaskIDFails 回归 E6（单文件改名）：
// 旧实现先 rename 再 `taskID, _ :=`，取号失败时文件已改名、审计挂在 0 上。
func TestRenameOneAbortsWhenTaskIDFails(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, st := newHealthTestEngine(t)
	ctx := context.Background()

	src := filepath.Join(root, "movie.mkv")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	indexRegularFile(t, st, root, src)
	breakAuditSeq(t, e)

	newPath, taskID, err := e.RenameOne(ctx, src, "renamed.mkv")
	if err == nil {
		t.Fatalf("取号失败必须返回错误，实际 newPath=%q taskID=%q", newPath, taskID)
	}
	if taskID != "" || newPath != "" {
		t.Fatalf("取号失败不应返回路径/任务号：newPath=%q taskID=%q", newPath, taskID)
	}
	if _, serr := os.Stat(src); serr != nil {
		t.Fatalf("取号失败时文件不应改名：%v", serr)
	}
	if _, serr := os.Stat(filepath.Join(root, "renamed.mkv")); !os.IsNotExist(serr) {
		t.Fatalf("不应生成新文件名：%v", serr)
	}
}

// TestMoveFilesAbortsWhenTaskIDFails 回归 E6（批量移动）：
// 旧实现只 Warn 后继续搬文件，审计挂在 0 上，前端拿到 task_id=0 无法撤销。
func TestMoveFilesAbortsWhenTaskIDFails(t *testing.T) {
	e, st, root := newMoveDirEngine(t)
	conf := *e.cfg.Get()
	conf.TaskGuardEnabled = false
	if err := e.cfg.Replace(&conf); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	srcDir := filepath.Join(root, "from")
	dstDir := filepath.Join(root, "to")
	for _, d := range []string{srcDir, dstDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(srcDir, "a.mkv")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	indexRegularFile(t, st, root, src)
	breakAuditSeq(t, e)

	res := e.MoveFiles(ctx, dstDir, []string{src})
	if len(res.Done) != 0 {
		t.Fatalf("取号失败时不应移动成功：%+v", res.Done)
	}
	if len(res.Failed) != 1 {
		t.Fatalf("该路径应计入 Failed，实际 %+v", res)
	}
	if _, serr := os.Stat(src); serr != nil {
		t.Fatalf("取号失败时文件不应移动：%v", serr)
	}
}
