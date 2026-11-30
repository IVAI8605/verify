// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

// W2/W4/W5 回归：解码错误统一 friendlyDecodeError、片头分组 page_size 上限 1000、
// 导出 POST 解码失败必须 400。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func decodeErrBody(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是合法 JSON：%v（%s）", err, rec.Body.String())
	}
	return body.Error
}

// TestSearchSelectionDecodeErrorFriendly W2：/api/search/selection {"q":123} 必须回字段级文案。
func TestSearchSelectionDecodeErrorFriendly(t *testing.T) {
	s := newFixServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/search/selection", strings.NewReader(`{"q":123}`))
	s.handleSearchSelection(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("应 400，实际 %d（%s）", rec.Code, rec.Body.String())
	}
	msg := decodeErrBody(t, rec)
	if !strings.Contains(msg, "字段 'q'") || !strings.Contains(msg, "字符串") {
		t.Fatalf("错误文案应含「字段 'q'」「字符串」，实际 %q", msg)
	}
}

// TestSearchSelectionItemsDecodeErrorFriendly W2：分批取路径接口同样走友好文案。
func TestSearchSelectionItemsDecodeErrorFriendly(t *testing.T) {
	s := newFixServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/search/selection/items", strings.NewReader(`{"q":123}`))
	s.handleSearchSelectionItems(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("应 400，实际 %d（%s）", rec.Code, rec.Body.String())
	}
	if msg := decodeErrBody(t, rec); !strings.Contains(msg, "字段 'q'") || !strings.Contains(msg, "字符串") {
		t.Fatalf("错误文案应含「字段 'q'」「字符串」，实际 %q", msg)
	}
}

// TestVideoTagsDecodeErrorFriendly W2：/api/video_tags {"name":123} 必须回字段级文案。
func TestVideoTagsDecodeErrorFriendly(t *testing.T) {
	s := newFixServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/video_tags", strings.NewReader(`{"name":123}`))
	s.handleVideoTagsPost(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("应 400，实际 %d（%s）", rec.Code, rec.Body.String())
	}
	msg := decodeErrBody(t, rec)
	if !strings.Contains(msg, "字段 'name'") || !strings.Contains(msg, "字符串") {
		t.Fatalf("错误文案应含「字段 'name'」「字符串」，实际 %q", msg)
	}
}

// TestIntroGroupPageSizeCap W4：片头分组 page_size 上限与 /api/groups(/video) 对齐到 1000。
func TestIntroGroupPageSizeCap(t *testing.T) {
	s := newFixServer(t)
	rec := httptest.NewRecorder()
	s.handleIntroGroups(rec, httptest.NewRequest(http.MethodGet, "/api/groups/intro?page_size=1001", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200，实际 %d（%s）", rec.Code, rec.Body.String())
	}
	var body struct {
		PageSize int `json:"page_size"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是合法 JSON：%v（%s）", err, rec.Body.String())
	}
	if body.PageSize != 1000 {
		t.Fatalf("page_size=1001 应回显 1000，实际 %d", body.PageSize)
	}
}

// TestExportPostDecodeError400 W5：POST /api/export 解码失败（类型不符）必须 400，不再静默当空 body 200。
func TestExportPostDecodeError400(t *testing.T) {
	s := newFixServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/export", strings.NewReader(`{"min_size":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleExport(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("类型不符应 400，实际 %d（%s）", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "min_size") {
		t.Fatalf("错误应点名字段 min_size，实际 %s", rec.Body.String())
	}
}

// TestExportPostEmptyBody200 M4：POST /api/export 空 body 不应 400——对齐仓库惯例
// （err != nil && !errors.Is(err, io.EOF)），空 body 走既有 query 兼容路径。
func TestExportPostEmptyBody200(t *testing.T) {
	s := newFixServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/export", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/json")
	s.handleExport(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("空 body 应 200（走 query 兼容路径），实际 %d（%s）", rec.Code, rec.Body.String())
	}
}
