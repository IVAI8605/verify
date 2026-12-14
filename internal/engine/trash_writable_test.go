package engine

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMkdirProbeReportsUnwritableDir 守住「隔离区建不起来」这类漏报。
//
// 背景（2026-12-12 商店 2 星评论）：用户授权是「读写」，但扫描根目录本身只允许改文件、
// 不允许建子目录，于是隔离区 <卷>/.verify-trash 建不出来：
//
//	mkdir /vol5/1000/cat14t/.verify-trash: permission denied
//
// 旧探针只对**源文件所在目录**做 CreateTemp（建文件），这种情况照样判「可写」，
// 用户要到真正隔离时才看到失败，且是英文原生错误。
func TestMkdirProbeReportsUnwritableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 无视目录权限，探针必然通过")
	}
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// 根目录收紧成只读，子目录仍可写 —— 正是飞牛上真实出现的授权组合
	if err := os.Chmod(root, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
	// 有些文件系统（FUSE/工作区缓存盘）不遵守 POSIX 权限，chmod 后照样能建目录。
	// 这种情况没法在本机验证探针，明确 SKIP 而不是让用例假红/假绿。
	if probe, err := os.MkdirTemp(root, "permcheck-"); err == nil {
		_ = os.Remove(probe)
		t.Skip("当前文件系统不遵守目录权限（chmod 0555 后仍可写），跳过")
	}

	ok, why := mkdirProbe(filepath.Join(root, ".verify-trash"), root)
	if ok {
		t.Fatalf("根目录不可写时应判为不可建隔离区，实际 ok=true")
	}
	if why == "" {
		t.Fatal("判为不可写时必须给出可照做的原因")
	}
	// 子目录仍可写：确认探针不是「哪里都判不可写」
	if ok2, _ := mkdirProbe(filepath.Join(sub, ".verify-trash"), sub); !ok2 {
		t.Fatal("子目录可写时应通过探针")
	}
}
