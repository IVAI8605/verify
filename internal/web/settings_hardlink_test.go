// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

// 回归 v4.6.0：设置页保存的 hardlink_policy 必须落到配置并能读回；
// 非法值走严格校验返回 400，且错误文案指出字段名。

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"verify/internal/config"
	"verify/internal/engine"
	"verify/internal/store"
)

func TestSettingsHardlinkPolicyRoundTrip(t *testing.T) {
	root := t.TempDir()
	t.Setenv("VERIFY_SCAN_ROOTS", root)
	m, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	eng := engine.New(st, m, engine.NewBus(), root)
	t.Cleanup(eng.Close)
	s := New(eng, st, m, root)

	post := func(v string) (int, string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"hardlink_policy": v})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		s.handleSettings(rec, httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader(body)))
		return rec.Code, rec.Body.String()
	}

	if code, msg := post("allow"); code != http.StatusOK {
		t.Fatalf("保存 allow 应返回 200，实际 %d（%s）", code, msg)
	}
	if got := m.Get().HardlinkPolicy; got != "allow" {
		t.Fatalf("保存 allow 后配置应为 allow，实际 %q", got)
	}

	if code, msg := post("skip"); code != http.StatusOK {
		t.Fatalf("保存 skip 应返回 200，实际 %d（%s）", code, msg)
	}
	if got := m.Get().HardlinkPolicy; got != "skip" {
		t.Fatalf("保存 skip 后配置应为 skip，实际 %q", got)
	}

	code, msg := post("nope")
	if code != http.StatusBadRequest {
		t.Fatalf("非法 hardlink_policy 应返回 400，实际 %d（%s）", code, msg)
	}
	if !strings.Contains(msg, "hardlink_policy") {
		t.Fatalf("错误文案应指出 hardlink_policy，实际 %q", msg)
	}
}
