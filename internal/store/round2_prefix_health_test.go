// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package store

// 本文件是第二轮修 bug（store 层）目录前缀改写与派生数据清理的回归：
//
//	I2 RewriteHealthDirPrefix 把目录自身改成 newDir+"/"，且两条语句不在同一事务
//	I5 DeleteMissing 不清 health_results → 健康页留幽灵路径
//	M3 RemoveHealthIgnore 逐条 Exec 无事务 → 部分成功却上报整体失败

import (
	"context"
	"testing"
)

// TestRewriteHealthDirPrefixKeepsDirItself 回归 I2：
// health_results 里 path 恰好等于 oldDir 的那一行（如 kind='empty_dir' 的空目录结论），
// 旧实现 substr(path, length(oldPrefix)+1) 取到空串，路径被改写成 newDir+"/"；
// 且 DELETE 与 UPDATE 是两条独立 Exec，中途失败会只删不搬。
func TestRewriteHealthDirPrefixKeepsDirItself(t *testing.T) {
	ctx := context.Background()
	s := openHealthStore(t)
	oldDir := "/vol1/media/empty"
	newDir := "/vol1/media/empty2"
	if err := s.AppendHealthResults(ctx, "empty_dir", []HealthResult{
		{Path: oldDir, Reason: "empty", Size: 0},
		{Path: oldDir + "/sub/a.mkv", Reason: "empty", Size: 0},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RewriteHealthDirPrefix(ctx, oldDir, newDir); err != nil {
		t.Fatalf("健康前缀改写失败：%v", err)
	}
	var paths []string
	rows, err := s.DB().QueryContext(ctx, `SELECT path FROM health_results ORDER BY path`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{newDir, newDir + "/sub/a.mkv"}
	if len(paths) != len(want) {
		t.Fatalf("期望 %d 条结论，实际 %v", len(want), paths)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("第 %d 条路径应为 %q，实际 %q（目录自身不能带尾斜杠）", i, want[i], paths[i])
		}
	}
}

// TestDeleteMissingClearsHealthResults 回归 I5：
// DeleteMissing 同事务清了 file_tags 与 probe_cache，唯独漏了 health_results，
// 文件被删后健康页仍列着该路径的结论，点隔离/改名必失败。
func TestDeleteMissingClearsHealthResults(t *testing.T) {
	ctx := context.Background()
	s := openHealthStore(t)
	if _, err := s.DB().ExecContext(ctx,
		`INSERT INTO files(path,name,size,last_seen,status) VALUES('/v/gone.mp4','gone.mp4',1,1,'active')`); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendHealthResults(ctx, "broken", []HealthResult{
		{Path: "/v/gone.mp4", Reason: "invalid_data", Size: 1},
	}); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM health_results`); n != 1 {
		t.Fatalf("前置条件：应有 1 条健康结论，实际 %d", n)
	}
	if _, err := s.DeleteMissing(ctx, 3); err != nil { // last_seen=1 < 3-1
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM files`); n != 0 {
		t.Fatalf("files 应被清空，实际 %d", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM health_results WHERE path='/v/gone.mp4'`); n != 0 {
		t.Fatalf("DeleteMissing 后健康结论应无残留，实际 %d", n)
	}
}

// TestRemoveHealthIgnoreAtomic 回归 M3：
// 旧实现逐条 Exec 无事务，第 2 条失败时前 1 条已删、却报整体失败。
func TestRemoveHealthIgnoreAtomic(t *testing.T) {
	ctx := context.Background()
	s := openHealthStore(t)
	paths := []string{"/v/i1.mkv", "/v/i2.mkv", "/v/i3.mkv"}
	for _, p := range paths {
		if err := s.AddHealthIgnore(ctx, HealthIgnore{Path: p, Kind: "broken", Size: 1, Mtime: 1, Reason: "误报"}); err != nil {
			t.Fatal(err)
		}
	}
	failOn(t, s, "fail_ignore_del", "DELETE", "health_ignored", "OLD.path = '/v/i2.mkv'")

	if _, err := s.RemoveHealthIgnore(ctx, paths); err == nil {
		t.Fatal("第 2 条删除失败必须返回错误")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM health_ignored`); n != 3 {
		t.Fatalf("整体失败时三条都应还在，实际 %d 条", n)
	}

	// 去掉触发器后正常删除
	if _, err := s.DB().ExecContext(ctx, `DROP TRIGGER fail_ignore_del`); err != nil {
		t.Fatal(err)
	}
	n, err := s.RemoveHealthIgnore(ctx, paths)
	if err != nil || n != 3 {
		t.Fatalf("应删除 3 条，实际 %d（err=%v）", n, err)
	}
}
