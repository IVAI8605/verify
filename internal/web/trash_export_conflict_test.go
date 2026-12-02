// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// TestTrashExportAllAndIDsConflict 回归 v4.6.13：all=true 与 ids 同时给出时
// 旧实现静默忽略 ids（用户以为只导那几条，实际导出整库），现在直接拒绝。
func TestTrashExportAllAndIDsConflict(t *testing.T) {
	s := newSearchServer(t)
	q := url.Values{}
	q.Set("all", "true")
	q.Set("ids", "1,2")
	req := httptest.NewRequest(http.MethodGet, "/api/trash/export?"+q.Encode(), nil)
	rec := httptest.NewRecorder()
	s.handleTrashExport(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("all 与 ids 同时给出应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
}
