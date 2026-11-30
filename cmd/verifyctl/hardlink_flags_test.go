package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

// v4.6.0 的硬链接放行能力在 CLI 侧必须真能用：
// 之前 registry 没声明 allow_hardlink，`verifyctl trash --allow_hardlink` 直接
// "flag provided but not defined" 退 2；默认 skip 时删/改名对硬链接全跳过却 exit 0，
// 脚本会误判成功。这里对每个受影响命令断言「flag 已注册 + 能构造出布尔 true 的请求体」。

// TestAllowHardlinkFlagRegistered 覆盖全部 10 个写命令。
func TestAllowHardlinkFlagRegistered(t *testing.T) {
	names := []string{
		"trash", "trash delete", "move", "move dir",
		"groups rename", "file rename", "health rename", "health trash",
		"transcode", "trim",
	}
	for _, name := range names {
		cmd, ok := findCommand(name)
		if !ok {
			t.Errorf("找不到命令 %s", name)
			continue
		}
		// 1) 注册表里必须把 allow_hardlink 声明成 bool。
		if typ := paramType(cmd, "allow_hardlink"); typ != "bool" {
			t.Errorf("命令 %s 未把 allow_hardlink 声明为 bool，实际 %q", name, typ)
			continue
		}
		// 2) flag 已注册：--allow_hardlink 无值即为 true，不报「flag 未定义」。
		params, err := parseCommandParams(cmd, []string{"--allow_hardlink"})
		if err != nil {
			t.Errorf("命令 %s 解析 --allow_hardlink 失败：%v", name, err)
			continue
		}
		if params["allow_hardlink"] != "true" {
			t.Errorf("命令 %s 的 --allow_hardlink 未解析为 true，实际 %q", name, params["allow_hardlink"])
			continue
		}
		// 3) 请求体里必须是 JSON 布尔 true（不是字符串 "true"）。
		body, err := typedPayload(cmd, params)
		if err != nil {
			t.Errorf("命令 %s 构造请求体失败：%v", name, err)
			continue
		}
		var got map[string]any
		if err := json.Unmarshal(body, &got); err != nil {
			t.Errorf("命令 %s 请求体不是合法 JSON：%v", name, err)
			continue
		}
		if b, ok := got["allow_hardlink"].(bool); !ok || !b {
			t.Errorf("命令 %s 请求体 allow_hardlink 不是布尔 true：%s", name, string(body))
		}
	}
}

// TestHardlinkPolicySettingFlag 断言 settings 注册了 hardlink_policy 字符串参数并进请求体。
// 取值为 skip/allow，空=不改（空串不发送，保持既有行为）。
func TestHardlinkPolicySettingFlag(t *testing.T) {
	cmd, ok := findCommand("settings")
	if !ok {
		t.Fatal("找不到命令 settings")
	}
	if typ := paramType(cmd, "hardlink_policy"); typ != "string" {
		t.Fatalf("settings 未把 hardlink_policy 声明为 string，实际 %q", typ)
	}
	params, err := parseCommandParams(cmd, []string{"--hardlink_policy", "allow"})
	if err != nil {
		t.Fatalf("解析 --hardlink_policy 失败：%v", err)
	}
	body, err := typedPayload(cmd, params)
	if err != nil {
		t.Fatalf("构造请求体失败：%v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("请求体不是合法 JSON：%v", err)
	}
	if s, ok := got["hardlink_policy"].(string); !ok || s != "allow" {
		t.Fatalf("请求体 hardlink_policy 不是字符串 allow：%s", string(body))
	}
}

// TestHardlinkFieldsDeclaredInSource 源码级兜底：registry.go 里必须出现这两个字段名，
// 与任务要求的 `grep -q '"allow_hardlink"' registry.go` 同义，防止声明被误删。
func TestHardlinkFieldsDeclaredInSource(t *testing.T) {
	src, err := os.ReadFile("registry.go")
	if err != nil {
		// go test 工作目录可能是包目录，也可能从仓库根启动。
		src, err = os.ReadFile("../cmd/verifyctl/registry.go")
	}
	if err != nil {
		t.Fatalf("读取 registry.go 失败：%v", err)
	}
	if !bytes.Contains(src, []byte(`"allow_hardlink"`)) {
		t.Fatal(`registry.go 源码里找不到 "allow_hardlink" 声明`)
	}
	if !bytes.Contains(src, []byte(`"hardlink_policy"`)) {
		t.Fatal(`registry.go 源码里找不到 "hardlink_policy" 声明`)
	}
}
