// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package store

// 本文件是第二轮修 bug（store 层）分组查询的回归：
//
//	I1 ExactGroups 成员加载漏了 size>=?  → 组内混入低于最小体积的文件
//	I4 rootCondition 用 LIKE 做目录前缀 → ASCII 大小写不敏感

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// TestExactGroupsMinSizeFiltersMembers 回归 I1：
// 组头 WHERE 带 size>=?，成员加载只拼了 rootCondition + filterCondition。
// 最小体积设 50 时，5 字节的同哈希文件仍会出现在成员列表里，
// RecomputeStats 又按含它的集合重算计数与可回收空间，界面数字自相矛盾。
func TestExactGroupsMinSizeFiltersMembers(t *testing.T) {
	ctx := context.Background()
	s := openHealthStore(t)
	for i, size := range []int64{200, 100, 5} {
		if _, err := s.UpsertOne(ctx, FileInfo{
			Path:   fmt.Sprintf("/vol1/exact/%d/same.mkv", i),
			Volume: "/vol1",
			Name:   "same.mkv",
			Size:   size,
			Mtime:  1000,
			Ctime:  1000,
			Ext:    "mkv",
		}, 1); err != nil {
			t.Fatalf("插入文件失败：%v", err)
		}
	}
	if _, err := s.DB().ExecContext(ctx, `UPDATE files SET hash='hh1', quick='q1'`); err != nil {
		t.Fatal(err)
	}

	groups, total, err := s.ExactGroups(ctx, GroupQuery{MinSize: 50, Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("精确分组失败：%v", err)
	}
	if total != 1 || len(groups) != 1 {
		t.Fatalf("期望 1 组，实际 total=%d groups=%d", total, len(groups))
	}
	if len(groups[0].Files) != 2 {
		t.Fatalf("期望 2 个成员（200/100），实际 %d", len(groups[0].Files))
	}
	for _, f := range groups[0].Files {
		if f.Size < 50 {
			t.Fatalf("成员 %s（%d 字节）低于最小体积 50，不应出现在结果里", f.Path, f.Size)
		}
	}
	if groups[0].Count != len(groups[0].Files) {
		t.Fatalf("组头计数 %d 与成员数 %d 不一致", groups[0].Count, len(groups[0].Files))
	}
}

// TestRootConditionCaseSensitive 回归 I4：
// rootCondition 用 path LIKE escaped+"/%"，SQLite 的 LIKE 对 ASCII 不分大小写，
// 扫描根配成 /vol1/Video 时 /vol1/video/b.mkv 也被算进结果。
// dir_prefix.go 正因为这个坑改用 substr，这里要统一。
func TestRootConditionCaseSensitive(t *testing.T) {
	ctx := context.Background()
	s := openHealthStore(t)
	// 每个目录下放两个同名同哈希文件（不同子目录），才够 HAVING COUNT(*)>1 与同名分组。
	for _, p := range []string{
		"/vol1/Video/s1/x.mkv", "/vol1/Video/s2/x.mkv",
		"/vol1/video/s1/x.mkv", "/vol1/video/s2/x.mkv",
	} {
		if _, err := s.UpsertOne(ctx, FileInfo{
			Path: p, Volume: "/vol1", Name: p[strings.LastIndex(p, "/")+1:], Size: 100, Mtime: 1, Ctime: 1, Ext: "mkv",
		}, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB().ExecContext(ctx, `UPDATE files SET hash='hh2', quick='q2'`); err != nil {
		t.Fatal(err)
	}

	// 大写根只能命中大写目录的 2 个文件：LIKE 实现会连小写目录的 2 个一起算进同一组。
	for _, root := range []string{"/vol1/Video", "/vol1/video"} {
		groups, total, err := s.ExactGroups(ctx, GroupQuery{MinSize: 1, Roots: []string{root}, Page: 1, PageSize: 20})
		if err != nil {
			t.Fatalf("精确分组失败（根 %s）：%v", root, err)
		}
		if total != 1 || len(groups) != 1 {
			t.Fatalf("根 %s 应命中 1 组，实际 total=%d groups=%d", root, total, len(groups))
		}
		if len(groups[0].Files) != 2 {
			t.Fatalf("根 %s 应只命中该目录下的 2 个文件（大小写不同不算），实际 %d 个：%+v",
				root, len(groups[0].Files), groups[0].Files)
		}
		want := root + "/"
		for _, f := range groups[0].Files {
			if !strings.HasPrefix(f.Path, want) {
				t.Fatalf("根 %s 返回了范围外的文件：%s", root, f.Path)
			}
		}
	}

	// 同名分组与 TopFiles 共用 rootCondition，同样要按大小写精确匹配
	ngroups, ntotal, err := s.NameGroups(ctx, GroupQuery{MinSize: 1, Roots: []string{"/vol1/Video"}, Page: 1, PageSize: 20})
	if err != nil {
		t.Fatal(err)
	}
	if ntotal != 1 || len(ngroups) != 1 || len(ngroups[0].Files) != 2 {
		t.Fatalf("同名分组也不该跨大小写命中：total=%d groups=%d", ntotal, len(ngroups))
	}
	top, err := s.TopFiles(ctx, GroupQuery{Roots: []string{"/vol1/Video"}}, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range top {
		if strings.HasPrefix(f.Path, "/vol1/video/") {
			t.Fatalf("TopFiles 不该返回大小写不同的目录下的文件：%s", f.Path)
		}
	}
}
