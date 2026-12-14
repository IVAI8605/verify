package fsbrowse

import (
	"os"
	"path/filepath"
	"testing"
)

// TestParseAuthorizedPaths 锁定「授权清单只认官方环境变量」这条。
//
// 背景（2026-12-14 真机）：飞牛应用设置里「暂无授权记录」，应用内却列出 3 个目录。
// 旧实现用 /fs 枚举 + 可读性探测推断授权；可读 ≠ 已授权。
func TestParseAuthorizedPaths(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	for _, d := range []string{a, b} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(root, "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"空值即无授权", "", nil},
		{"只有空白", "   ", nil},
		{"单个目录", a, []string{a}},
		{"冒号分隔多个", a + ":" + b, []string{a, b}},
		{"去重", a + ":" + a, []string{a}},
		{"过滤不存在的路径", a + ":/nonexistent-verify-x", []string{a}},
		{"过滤文件（授权只针对目录）", a + ":" + file, []string{a}},
		{"过滤相对路径", a + ":relative/x", []string{a}},
		{"容忍多余空白", " " + a + " : " + b + " ", []string{a, b}},
	}
	for _, c := range cases {
		got := parseAuthorizedPaths(c.raw)
		if len(got) != len(c.want) {
			t.Errorf("%s：期望 %v，实际 %v", c.name, c.want, got)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s：第 %d 项期望 %s，实际 %s", c.name, i, c.want[i], got[i])
			}
		}
	}
}

// TestUnderAuthorized 保证「授权目录的子集才算授权」，且 /a/bc 不能冒充 /a/b。
func TestUnderAuthorized(t *testing.T) {
	root := t.TempDir()
	share := filepath.Join(root, "share")
	sub := filepath.Join(share, "sub")
	twin := filepath.Join(root, "share-other")
	for _, d := range []string{share, sub, twin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TRIM_DATA_ACCESSIBLE_PATHS", share)
	ResetDiscoverCache()
	defer ResetDiscoverCache()

	if !UnderAuthorized(share) {
		t.Fatal("授权目录本身应通过")
	}
	if !UnderAuthorized(sub) {
		t.Fatal("授权目录的子目录应通过")
	}
	if UnderAuthorized(twin) {
		t.Fatal("/share-other 不得冒充 /share")
	}
	if UnderAuthorized(root) {
		t.Fatal("授权目录的上级不应通过")
	}

	// 没有授权时一律不放行
	t.Setenv("TRIM_DATA_ACCESSIBLE_PATHS", "")
	ResetDiscoverCache()
	if UnderAuthorized(share) {
		t.Fatal("未授权时任何路径都不应通过")
	}
}
