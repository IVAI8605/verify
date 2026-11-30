// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"testing"

	"verify/internal/search"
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
