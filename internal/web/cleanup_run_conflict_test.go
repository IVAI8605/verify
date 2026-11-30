// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

// W1 回归：清理计划执行撞上任务闸门（GroupIO 被扫描/转码/健康检测占用）必须回 409，
// 而不是把 *taskguard.ConflictError 笼统当成 400。

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"verify/internal/taskguard"
)

// newFixServer 在共享 harness 上额外登记 engine.Close 的清理，先停后台协程再关库，
// 避免 TempDir 清理时引擎协程还在写目录导致 "directory not empty"。
func newFixServer(t *testing.T) *Server {
	t.Helper()
	s, _, _ := newTrashAPIServer(t)
	t.Cleanup(s.e.Close)
	return s
}

// TestCleanupRunConflictMaps409 W1：占用 GroupIO 的 ConflictError 映射 409，非冲突错误仍 400。
// 说明：engine.acquireTask 在 engine 包内不导出，web 测试无法直接占住真实槽位，
// 因此按任务允许的兜底方式，直接覆盖错误映射分支（errors.As 判定 + 响应写出）。
func TestCleanupRunConflictMaps409(t *testing.T) {
	ce := &taskguard.ConflictError{Occupant: taskguard.Task{Kind: taskguard.KindScan, Group: taskguard.GroupIO}}
	rec := httptest.NewRecorder()
	writeCleanupRunError(rec, ce)
	if rec.Code != http.StatusConflict {
		t.Fatalf("ConflictError 应映射 409，实际 %d（%s）", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "稍后") && !strings.Contains(rec.Body.String(), "运行") && !strings.Contains(rec.Body.String(), "暂停") {
		t.Fatalf("409 响应应带占用者/稍后再试语义，实际 %s", rec.Body.String())
	}

	rec2 := httptest.NewRecorder()
	writeCleanupRunError(rec2, errors.New("清理计划不存在"))
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("非冲突错误应映射 400，实际 %d（%s）", rec2.Code, rec2.Body.String())
	}
}

// TestCleanupRunUnknownPlanReturns400 W1：端到端走真实 Engine，计划不存在仍 400（行为不变）。
func TestCleanupRunUnknownPlanReturns400(t *testing.T) {
	s := newFixServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/cleanup/run", strings.NewReader(`{"id":99999}`))
	s.handleCleanupRun(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("计划不存在应 400，实际 %d（%s）", rec.Code, rec.Body.String())
	}
}
