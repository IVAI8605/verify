// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

// v4.6.44：G39/G40 此前只是源码 grep 门禁（防「删掉检查行」，不防「检查写错」）。
// 这里补行为用例：page_size=0 必须 400、清理计划 id 不存在必须 404。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"verify/internal/store"
)

func TestImportGroupsRejectsZeroPageSize(t *testing.T) {
	s, st, _ := newTrashAPIServer(t)
	ctx := context.Background()
	sess, err := st.CreateImportSession(ctx, "pkg", "pkg", []store.ImportRow{
		{GroupNo: 1, Path: "/v/a.mkv", Name: "a.mkv", Size: 100, Hash: "h1"},
		{GroupNo: 1, Path: "/v/b.mkv", Name: "b.mkv", Size: 100, Hash: "h1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	cases := []string{
		"?session_id=" + itoa(sess.ID) + "&page=1&page_size=0",
		"?session_id=" + itoa(sess.ID) + "&page=1&page_size=-5",
	}
	for _, q := range cases {
		rec := httptest.NewRecorder()
		s.handleImportGroups(rec, httptest.NewRequest(http.MethodGet, "/api/import/groups"+q, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s 应回 400，实际 %d（%s）", q, rec.Code, rec.Body.String())
		}
	}
}

func TestCleanupPlanNotFoundMaps404(t *testing.T) {
	s, st, _ := newTrashAPIServer(t)

	// 删除不存在的计划 → 404（不是 200 假成功，也不是 500）。
	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"id":999999}`)
	s.handleCleanupDelete(rec, httptest.NewRequest(http.MethodPost, "/api/cleanup/plans/delete", body))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("删除不存在的计划应回 404，实际 %d（%s）", rec.Code, rec.Body.String())
	}

	// 更新不存在的计划 → 404。
	rec = httptest.NewRecorder()
	body = strings.NewReader(`{"id":999999,"name":"x","enabled":false,"schedule":"daily 03:00","match_mode":"all","retain_strategy":"modify_newest"}`)
	s.handleCleanupPlans(rec, httptest.NewRequest(http.MethodPost, "/api/cleanup/plans", body))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("更新不存在的计划应回 404，实际 %d（%s）", rec.Code, rec.Body.String())
	}

	// 哨兵错误必须是同一个值（web 层用 errors.Is 判）。
	if !isSameSentinel(st) {
		t.Fatal("store.ErrCleanupPlanNotFound 应被 SaveCleanupPlan 返回")
	}
}

func isSameSentinel(st *store.Store) bool {
	p := &store.CleanupPlan{ID: 987654321, Name: "n", Schedule: "daily 03:00",
		MatchMode: "all", RetainStrategy: "modify_newest"}
	err := st.SaveCleanupPlan(context.Background(), p)
	return err == store.ErrCleanupPlanNotFound
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var b []byte
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		b = append([]byte{byte('0' + v%10)}, b...)
		v /= 10
	}
	if neg {
		return "-" + string(b)
	}
	return string(b)
}
