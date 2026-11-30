// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"verify/internal/store"
)

// seedHardlinkFile 在扫描根下造一对真实硬链接（a.mkv ↔ b.mkv，链接数 2），
// 并给 b 落一条 active 索引行，保证 checkTrashPath 的 GetFileByPath 与大小/时间校验能过。
// 返回 b 的路径（被隔离的那一份）。
func seedHardlinkFile(t *testing.T, st *store.Store, root string) string {
	t.Helper()
	pA := filepath.Join(root, "a.mkv")
	if err := os.WriteFile(pA, []byte("hardlink-payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	pB := filepath.Join(root, "b.mkv")
	if err := os.Link(pA, pB); err != nil {
		t.Fatalf("创建硬链接失败：%v", err)
	}
	fi, err := os.Stat(pB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(context.Background(),
		`INSERT INTO files(path,name,size,mtime,status) VALUES(?,?,?,?, 'active')`,
		pB, "b.mkv", fi.Size(), fi.ModTime().UnixNano()); err != nil {
		t.Fatalf("插入文件行失败：%v", err)
	}
	return pB
}

// postTrash 直接调到 handleTrash，返回状态码、响应键集合与原响应文本。
func postTrash(t *testing.T, s *Server, body string) (int, map[string]json.RawMessage, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleTrash(rec, httptest.NewRequest(http.MethodPost, "/api/trash", strings.NewReader(body)))
	var out map[string]json.RawMessage
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("响应不是合法 JSON：%v（%s）", err, rec.Body.String())
		}
	}
	return rec.Code, out, rec.Body.String()
}

// TestTrashHardlinkSkippedByDefault 不带 allow_hardlink 时硬链接进 skipped，文件仍在磁盘。
func TestTrashHardlinkSkippedByDefault(t *testing.T) {
	s, st, root := newTrashAPIServer(t)
	pB := seedHardlinkFile(t, st, root)

	code, body, raw := postTrash(t, s, `{"paths":["`+pB+`"]}`)
	if code != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d（%s）", code, raw)
	}
	skipped, ok := body["skipped"]
	if !ok {
		t.Fatalf("默认跳过时响应应含 skipped 键：%s", raw)
	}
	var list []string
	if err := json.Unmarshal(skipped, &list); err != nil {
		t.Fatalf("skipped 必须是数组：%v", err)
	}
	if len(list) != 1 || !strings.Contains(list[0], pB) || !strings.Contains(list[0], "硬链接") {
		t.Fatalf("skipped 应含被跳过的硬链接路径，实际 %v", list)
	}
	if _, err := os.Stat(pB); err != nil {
		t.Fatalf("跳过后文件应仍在磁盘：%v", err)
	}
}

// TestTrashHardlinkAllowed allow_hardlink:true 时硬链接正常移入隔离区，skipped 缺省。
func TestTrashHardlinkAllowed(t *testing.T) {
	s, st, root := newTrashAPIServer(t)
	pB := seedHardlinkFile(t, st, root)

	code, body, raw := postTrash(t, s, `{"paths":["`+pB+`"],"allow_hardlink":true}`)
	if code != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d（%s）", code, raw)
	}
	// 放行后 skipped 为空，omitempty 应整键省略。
	if sk, ok := body["skipped"]; ok {
		t.Fatalf("放行后不应出现 skipped 键，实际 %s", sk)
	}
	var moved []string
	if err := json.Unmarshal(body["moved"], &moved); err != nil || len(moved) != 1 {
		t.Fatalf("放行后应有 1 条 moved：err=%v moved=%v", err, moved)
	}
	if _, err := os.Stat(pB); !os.IsNotExist(err) {
		t.Fatalf("放行后原路径应已不在，实际 err=%v", err)
	}
}

// TestTrashAllowHardlinkTypeError allow_hardlink 传字符串 → 400，提示含字段名与「布尔值」。
func TestTrashAllowHardlinkTypeError(t *testing.T) {
	s, st, root := newTrashAPIServer(t)
	_ = seedHardlinkFile(t, st, root)

	code, _, raw := postTrash(t, s, `{"paths":["`+filepath.Join(root, "a.mkv")+`"],"allow_hardlink":"yes"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("类型错误应返回 400，实际 %d（%s）", code, raw)
	}
	if !strings.Contains(raw, "allow_hardlink") || !strings.Contains(raw, "布尔值") {
		t.Fatalf("错误提示应含 allow_hardlink 与「布尔值」，实际 %s", raw)
	}
}

// postWebHandler 直接调某个 handler，返回状态码与原响应文本（跳过鉴权中间件）。
func postWebHandler(t *testing.T, s *Server, h http.HandlerFunc, target, body string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, target, strings.NewReader(body)))
	return rec.Code, rec.Body.String()
}

// TestHealthRenameAllowHardlinkTypeError 健康改名把 allow_hardlink 传成字符串 → 400，
// 错误走 friendlyDecodeError，提示含字段名与「布尔值」。
func TestHealthRenameAllowHardlinkTypeError(t *testing.T) {
	s, _, _ := newTrashAPIServer(t)
	code, raw := postWebHandler(t, s, s.handleHealthRename, "/api/health/rename",
		`{"kind":"ext","paths":["/vol1/x.mkv"],"allow_hardlink":"yes"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("类型错误应返回 400，实际 %d（%s）", code, raw)
	}
	if !strings.Contains(raw, "allow_hardlink") || !strings.Contains(raw, "布尔值") {
		t.Fatalf("错误提示应含 allow_hardlink 与「布尔值」，实际 %s", raw)
	}
}

// TestHealthTrashAllowHardlinkTypeError 健康隔离把 allow_hardlink 传成字符串 → 400，
// 错误走 friendlyDecodeError，提示含字段名与「布尔值」。
func TestHealthTrashAllowHardlinkTypeError(t *testing.T) {
	s, _, _ := newTrashAPIServer(t)
	code, raw := postWebHandler(t, s, s.handleHealthTrash, "/api/health/trash",
		`{"paths":["/vol1/x.mkv"],"allow_hardlink":"yes"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("类型错误应返回 400，实际 %d（%s）", code, raw)
	}
	if !strings.Contains(raw, "allow_hardlink") || !strings.Contains(raw, "布尔值") {
		t.Fatalf("错误提示应含 allow_hardlink 与「布尔值」，实际 %s", raw)
	}
}
