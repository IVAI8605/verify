// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 E4、E5：目录移动/撤销时「索引改写失败只告警」被当成成功。
//
// 失败注入方式：用 SQLite 触发器让 UPDATE 直接 ABORT。
// 这样不需要在生产代码里留测试钩子，失败点又是真实的 SQL 错误路径
//（与磁盘满、库被锁等真实故障同一出口）。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"verify/internal/store"
)

// failUpdateOn 让指定表的 UPDATE 一律失败，用于注入索引改写错误。
func failUpdateOn(t *testing.T, e *Engine, table string) {
	t.Helper()
	sql := `CREATE TRIGGER fail_` + table + `_update BEFORE UPDATE ON ` + table + `
		BEGIN SELECT RAISE(ABORT, 'injected failure'); END;`
	if _, err := e.st.DB().Exec(sql); err != nil {
		t.Fatalf("注入 %s 失败：%v", table, err)
	}
}

// TestMoveDirReportsHealthRewriteFailure 回归 E5：
// 索引改写成功、健康结论前缀改写失败时，旧实现只 Warn，res.Health=0 且 res.Error 为空，
// 接口报「移动成功」，health_results 里却留着旧前缀的死行。
func TestMoveDirReportsHealthRewriteFailure(t *testing.T) {
	e, _, root := newMoveDirEngine(t)
	conf := *e.cfg.Get()
	conf.TaskGuardEnabled = false
	if err := e.cfg.Replace(&conf); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o750); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(src, "a.mkv")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.UpdatePath(f)
	// 必须先有一行健康结论，UPDATE 才会命中行、触发器才会触发。
	if err := e.st.AppendHealthResults(ctx, "name", []store.HealthResult{
		{Path: f, Reason: "space", Size: 1},
	}); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(root, "dst")
	// 让 health_results 的 UPDATE 失败；files 的改写不受影响。
	failUpdateOn(t, e, "health_results")

	res := e.MoveDir(ctx, src, dst)
	if res.Error == "" {
		t.Fatalf("健康前缀改写失败必须体现在 Error 里，实际 %+v", res)
	}
	if !strings.Contains(res.Error, "健康结论") {
		t.Fatalf("Error 应说明是健康结论前缀改写失败，实际 %q", res.Error)
	}
	// 目录与索引确实已经改了：错误信息不能谎称移动失败。
	if _, err := os.Stat(filepath.Join(dst, "a.mkv")); err != nil {
		t.Fatalf("目录应已移动：%v", err)
	}
	if res.Files != 1 {
		t.Fatalf("索引应已改写 1 行，实际 %d", res.Files)
	}
}

// TestUndoMoveDirFailsWhenIndexRewriteFails 回归 E4（files 分支）：
// 撤销时索引前缀改写失败，旧实现只 Warn 然后无条件 done++，接口报「撤销成功」
// 但索引仍指新前缀。
func TestUndoMoveDirFailsWhenIndexRewriteFails(t *testing.T) {
	e, _, root := newMoveDirEngine(t)
	conf := *e.cfg.Get()
	conf.TaskGuardEnabled = false
	if err := e.cfg.Replace(&conf); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o750); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(src, "a.mkv")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.UpdatePath(f)
	dst := filepath.Join(root, "dst")
	moved := e.MoveDir(ctx, src, dst)
	if moved.Error != "" {
		t.Fatalf("前置移动应成功：%s", moved.Error)
	}

	// 移动成功后，再让 files 的 UPDATE 失败：撤销时索引改不回去。
	failUpdateOn(t, e, "files")

	done, failed, err := e.UndoMoveDir(ctx, moved.TaskID)
	if err != nil {
		t.Fatalf("撤销不应返回错误（失败应体现在计数里）：%v", err)
	}
	if done != 0 || failed != 1 {
		t.Fatalf("索引改写失败应计 failed=1/done=0，实际 done=%d failed=%d", done, failed)
	}
}

// TestUndoMoveDirFailsWhenHealthRewriteFails 回归 E4（health_results 分支）：
// files 改回成功、health_results 改回失败，也必须算撤销失败。
func TestUndoMoveDirFailsWhenHealthRewriteFails(t *testing.T) {
	e, _, root := newMoveDirEngine(t)
	conf := *e.cfg.Get()
	conf.TaskGuardEnabled = false
	if err := e.cfg.Replace(&conf); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o750); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(src, "a.mkv")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.UpdatePath(f)
	if err := e.st.AppendHealthResults(ctx, "name", []store.HealthResult{
		{Path: f, Reason: "space", Size: 1},
	}); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, "dst")
	moved := e.MoveDir(ctx, src, dst)
	if moved.Error != "" {
		t.Fatalf("前置移动应成功：%s", moved.Error)
	}

	failUpdateOn(t, e, "health_results")

	done, failed, err := e.UndoMoveDir(ctx, moved.TaskID)
	if err != nil {
		t.Fatalf("撤销不应返回错误：%v", err)
	}
	if done != 0 || failed != 1 {
		t.Fatalf("健康前缀改写失败应计 failed=1/done=0，实际 done=%d failed=%d", done, failed)
	}
}
