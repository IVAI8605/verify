// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"

	"verify/internal/store"
)

// handleSemanticGroups 语义核心键分组（v1.36 F7）：GET /api/groups/semantic?page=1。
// 仅辅助分组展示，不参与删除判定。
func (s *Server) handleSemanticGroups(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, errorResponse{Error: "请求方法不支持"})
		return
	}
	if !matchModeAllows(s.cfg.Get(), "semantic") {
		writeModeDisabled(w, "semantic")
		return
	}
	groups, err := s.e.SemanticGroups(r.Context())
	if err != nil {
		writeJSON(w, 500, errorResponse{Error: err.Error()})
		return
	}
	groups = filterGroupsByRoots(groups, s.cfg.Get().Volumes)
	cfg := s.cfg.Get()
	groups = filterGroupsByQuery(groups, groupQuery(r, cfg))
	if groups == nil {
		groups = []store.Group{}
	}
	page := int(intParam(r, "page", 1, 1, 100000))
	// v4.6.18：与 /api/groups 等统一放宽到 1000（v3.26.0 F2）。
	pageSize := int(intParam(r, "page_size", 20, 1, 1000))
	start := (page - 1) * pageSize
	end := start + pageSize
	if start > len(groups) {
		start = len(groups)
	}
	if end > len(groups) {
		end = len(groups)
	}
	pageGroups := groups[start:end]
	pageGroups = s.attachTagsForPage(r, pageGroups)
	writeJSON(w, 200, groupsResponse{Groups: pageGroups, Total: int64(len(groups)), Page: page, PageSize: pageSize})
}
