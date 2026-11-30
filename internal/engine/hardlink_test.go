package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestHardlinkBlocked 校验硬链接判定：硬链接在未放行时被拦截，其它情况放行。
func TestHardlinkBlocked(t *testing.T) {
	dir := t.TempDir()

	a := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(a, []byte("hello"), 0o644); err != nil {
		t.Fatalf("写入文件失败: %v", err)
	}
	b := filepath.Join(dir, "b.txt")
	if err := os.Link(a, b); err != nil {
		t.Fatalf("创建硬链接失败: %v", err)
	}

	// 硬链接且未放行：应被拦截，提示里带「硬链接」。
	if msg := hardlinkBlocked(b, false); msg == "" || !strings.Contains(msg, "硬链接") {
		t.Fatalf("硬链接未放行应返回提示，实际 %q", msg)
	}

	// 硬链接但放行：不拦截。
	if msg := hardlinkBlocked(b, true); msg != "" {
		t.Fatalf("硬链接放行时不应拦截，实际 %q", msg)
	}

	// 普通单链接文件：不拦截（另建一个未做硬链接的文件）。
	single := filepath.Join(dir, "single.txt")
	if err := os.WriteFile(single, []byte("solo"), 0o644); err != nil {
		t.Fatalf("写入文件失败: %v", err)
	}
	if msg := hardlinkBlocked(single, false); msg != "" {
		t.Fatalf("普通文件不应拦截，实际 %q", msg)
	}

	// 不存在的路径：交给后续校验，这里不拦截。
	if msg := hardlinkBlocked(filepath.Join(dir, "missing.txt"), false); msg != "" {
		t.Fatalf("不存在的路径不应拦截，实际 %q", msg)
	}
}
