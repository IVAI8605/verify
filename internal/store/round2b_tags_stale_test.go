// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package store

// 本文件是第二轮复审 I1（回归）的 store 层回归：
//
//	I1 ComputeFileTags 规则变更后旧值残留
//
// 旧实现按片 `DELETE ... WHERE tag_id=? AND file_id IN (本片)` 再插入。
// 「本轮不再产出取值的文件」根本不在 vals 里，永远轮不到被删——规则从 dirname
// 改成 filename_regex 后，不再匹配的文件仍留着上一轮的旧值，buildTagGroups 会
// 按过期值聚出假重复组。

import (
	"context"
	"fmt"
	"testing"
)

// TestComputeFileTagsReplacesStaleValues 回归 I1：
// 先按 dirname 算一次（a.mkv 与 b.mkv 同目录 → 都得值），再把规则改成只匹配 a.mkv
// 的正则算一次，b.mkv 的该 tag 行必须消失，而不是继续留着上一轮的 dirname 值。
// 同时确认新规则算出来的 a.mkv 取值正确、该标签下只剩 1 行。
func TestComputeFileTagsReplacesStaleValues(t *testing.T) {
	ctx := context.Background()
	s := openHealthStore(t)
	insertTestFiles(t, s, [][2]any{
		{"/vol6/资源/剧A/a.mkv", "a.mkv"},
		{"/vol6/资源/剧A/b.mkv", "b.mkv"},
	})

	tagID, err := s.UpsertVideoTag(ctx, "剧集名", TagModeExact, TagSourceDirname, "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.ComputeFileTags(ctx, tagID); err != nil {
		t.Fatalf("第一轮（dirname）重算失败：%v", err)
	} else if n != 2 {
		t.Fatalf("第一轮应有 2 个文件得值，实际 %d", n)
	}
	// 前提自检：b.mkv 此刻确实带着旧的 dirname 值。
	if v := tagValueOfFile(t, s, tagID, "/vol6/资源/剧A/b.mkv"); v != "剧A" {
		t.Fatalf("前提不成立：第一轮后 b.mkv 的取值应为「剧A」，实际 %q", v)
	}

	// 改规则：只匹配 a.mkv，且只留下 1 个文件的取值。
	if _, err := s.UpsertVideoTag(ctx, "剧集名", TagModeExact, TagSourceFilenameRegex, `^(a)\.mkv$`, true, 0); err != nil {
		t.Fatal(err)
	}
	n, err := s.ComputeFileTags(ctx, tagID)
	if err != nil {
		t.Fatalf("第二轮（filename_regex）重算失败：%v", err)
	}
	if n != 1 {
		t.Fatalf("第二轮只有 1 个文件匹配，实际写入 %d", n)
	}

	// 核心断言：b.mkv 的该 tag 行必须不存在，不能残留上一轮的 dirname 值。
	if v := tagValueOfFile(t, s, tagID, "/vol6/资源/剧A/b.mkv"); v != "" {
		t.Fatalf("规则不再匹配 b.mkv，其旧值必须被删除，实际仍残留 %q（过期值会聚出假重复组）", v)
	}
	if total := countRows(t, s, `SELECT COUNT(*) FROM file_tags WHERE tag_id=?`, tagID); total != 1 {
		t.Fatalf("该标签下应只剩 1 行，实际 %d 行", total)
	}
	if v := tagValueOfFile(t, s, tagID, "/vol6/资源/剧A/a.mkv"); v != "a" {
		t.Fatalf("a.mkv 的取值应为正则捕获组「a」，实际 %q", v)
	}

	// 过期值不清会让 buildTagGroups 把两个文件当成同一个标签值聚成「重复组」。
	groups, total, err := s.TagGroups(ctx, tagID, GroupQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 || len(groups) != 0 {
		t.Fatalf("只剩 1 个文件时不构成重复组，实际 total=%d groups=%v", total, groups)
	}
}

// TestComputeFileTagsFailureKeepsOldValues 回归 I1（失败回滚）：
// 改成单事务后，中途失败必须整体回滚——旧值完整保留，不能出现「删了一半、插了一半」
// 的半套状态。用 BEFORE INSERT 触发器在第二个文件的插入上注入失败。
func TestComputeFileTagsFailureKeepsOldValues(t *testing.T) {
	ctx := context.Background()
	s := openHealthStore(t)
	ids := insertTestFiles(t, s, [][2]any{
		{"/vol6/资源/剧A/a.mkv", "a.mkv"},
		{"/vol6/资源/剧A/b.mkv", "b.mkv"},
		{"/vol6/资源/剧B/c.mkv", "c.mkv"},
	})

	tagID, err := s.UpsertVideoTag(ctx, "剧集名", TagModeExact, TagSourceDirname, "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ComputeFileTags(ctx, tagID); err != nil {
		t.Fatalf("第一轮重算失败：%v", err)
	}
	before := countRows(t, s, `SELECT COUNT(*) FROM file_tags WHERE tag_id=?`, tagID)
	if before != 3 {
		t.Fatalf("第一轮应写入 3 行，实际 %d", before)
	}

	// 改规则后重算，并让第二个文件的 INSERT 失败。
	if _, err := s.UpsertVideoTag(ctx, "剧集名", TagModeExact, TagSourceFilenameRegex, `^(.*)\.mkv$`, true, 0); err != nil {
		t.Fatal(err)
	}
	failOn(t, s, "fail_ft_insert_2nd", "INSERT", "file_tags", fmt.Sprintf("NEW.file_id = %d", ids[1]))
	if _, err := s.ComputeFileTags(ctx, tagID); err == nil {
		t.Fatal("注入插入失败后必须返回错误，不能报「已保存」")
	}

	// 整体回滚：旧值一条不少、一条不多，且仍是上一轮的 dirname 取值。
	if after := countRows(t, s, `SELECT COUNT(*) FROM file_tags WHERE tag_id=?`, tagID); after != before {
		t.Fatalf("失败后应整体回滚、旧值完整保留 %d 行，实际 %d 行", before, after)
	}
	for _, p := range []struct{ path, want string }{
		{"/vol6/资源/剧A/a.mkv", "剧A"},
		{"/vol6/资源/剧A/b.mkv", "剧A"},
		{"/vol6/资源/剧B/c.mkv", "剧B"},
	} {
		if v := tagValueOfFile(t, s, tagID, p.path); v != p.want {
			t.Fatalf("失败回滚后 %s 的旧值应为 %q，实际 %q", p.path, p.want, v)
		}
	}
}

// tagValueOfFile 查某个路径在该标签下的取值；没有行时返回空串。
func tagValueOfFile(t *testing.T, s *Store, tagID int64, path string) string {
	t.Helper()
	var v string
	err := s.DB().QueryRow(
		`SELECT ft.value FROM file_tags ft JOIN files f ON f.id=ft.file_id WHERE ft.tag_id=? AND f.path=?`,
		tagID, path).Scan(&v)
	if err != nil {
		// 没有行（已删除）就是空串，测试里不区分 sql.ErrNoRows
		return ""
	}
	return v
}
