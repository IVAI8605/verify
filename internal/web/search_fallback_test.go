// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"testing"

	"verify/internal/search"
	"verify/internal/store"
)

// TestSearchFallbackDirFilter 回归 I2-b：降级 SQL 路径必须带 dir 条件。
// 旧实现 fallback 只拼 ext/size/since/until，按目录搜索会混入全库文件。
// 这里直接调 searchSQLFallback（绕过索引，等价于「强制 Degraded」）。
func TestSearchFallbackDirFilter(t *testing.T) {
	s := newSearchServer(t) // 已有 /v/a/movie.mkv、/v/b/movie.mp4、/v/c/note.txt
	res := s.searchSQLFallback(context.Background(), search.Query{Text: "movie", Dir: "/v/a", Limit: 200})
	if res.Total != 1 || len(res.Items) != 1 {
		t.Fatalf("降级 SQL 按目录过滤应只剩 1 条，实际 total=%d items=%d", res.Total, len(res.Items))
	}
	if res.Items[0].Path != "/v/a/movie.mkv" {
		t.Fatalf("应只回 /v/a/movie.mkv，实际 %s", res.Items[0].Path)
	}
}

// TestSearchFallbackDirFilterCaseSensitive 回归 Minor M2：
// 降级 SQL 的 dir 过滤此前用 `path LIKE '目录/%'`，而 SQLite 的 LIKE 对 ASCII
// 大小写不敏感——/v/A/ 下的文件会被算进 dir=/v/a 的结果里，与索引路径
// `strings.HasPrefix` 的大小写敏感口径不一致。改成 substr 前缀比较后两者必须一致。
func TestSearchFallbackDirFilterCaseSensitive(t *testing.T) {
	s := newSearchServer(t) // 已有 /v/a/movie.mkv、/v/b/movie.mp4、/v/c/note.txt
	ctx := context.Background()
	// 再插一个「只有目录大小写不同」的同名文件：LIKE 会把它误算进 /v/a。
	if _, err := s.st.UpsertOne(ctx, store.FileInfo{
		Path: "/v/A/movie.mkv", Volume: "/v", Name: "movie.mkv", Ext: "mkv",
		Size: 10, Mtime: 1, Ctime: 1,
	}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.searchIndex.Build(ctx, s.st.DB()); err != nil {
		t.Fatal(err)
	}

	q := search.Query{Text: "movie", Dir: "/v/a", Limit: 200}
	res := s.searchSQLFallback(ctx, q)
	if res.Total != 1 || len(res.Items) != 1 || res.Items[0].Path != "/v/a/movie.mkv" {
		t.Fatalf("降级 SQL 的目录过滤必须大小写敏感，应只剩 /v/a/movie.mkv，实际 total=%d items=%v",
			res.Total, res.Items)
	}
	// 与索引路径同口径：两边都不能把 /v/A/ 算进 /v/a。
	ix := s.searchIndex.Query(q)
	if ix.Total != res.Total {
		t.Fatalf("降级与索引的目录过滤口径不一致：索引 total=%d，降级 total=%d", ix.Total, res.Total)
	}
}
