package fsbrowse

import (
	"os"
	"path/filepath"
	"testing"
)

// TestDirWritableProbe 验证「隔离区能不能建在这个扫描根下」的判据。
//
// 这个判据直接决定用户会不会看到「只读」徽标和「去改飞牛授权」的指引，
// 判错就是误导，所以三个分支都要有断言：可写 / 不可写 / 判断不了。
func TestDirWritableProbe(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1) 可写
	if got := dirWritable(sub); got == nil || !*got {
		t.Fatalf("可写目录应探测为 true，实际 %v", got)
	}
	// 探测不能留垃圾：残留的 0 字节探针会被扫描入库、还会被健康检测报成「空文件」。
	leftovers, err := filepath.Glob(filepath.Join(sub, ".verify-wtest-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("探测后残留了探针文件：%v", leftovers)
	}

	// 2) 不可写（普通用户才有意义；root 无视权限位）
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	// root 无视权限位，造不出「写失败」；本机 /vol1 挂 trimacl 也会忽略权限位。
	// 两种情况都用 t.Skip 明确记下来，而不是静默通过——否则 CI 换到 root/容器里跑时，
	// 这一支会悄悄不执行，门禁照样绿。
	switch {
	case os.Geteuid() == 0:
		t.Skip("root 身份下 0555 目录仍可写，无法构造「写失败」")
	default:
		probe, err := os.CreateTemp(ro, ".permcheck-*")
		if err == nil {
			name := probe.Name()
			_ = probe.Close()
			_ = os.Remove(name)
			t.Skip("本文件系统忽略权限位（如 trimacl），无法构造「写失败」")
		}
		if got := dirWritable(ro); got == nil || *got {
			t.Fatalf("只读目录应探测为 false，实际 %v", got)
		}
	}

	// 3) 判断不了：路径不存在 / 不是目录 → nil（前端据此不显示标记）
	if got := dirWritable(filepath.Join(dir, "nope")); got != nil {
		t.Fatalf("不存在的目录应返回 nil，实际 %v", *got)
	}
	file := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := dirWritable(file); got != nil {
		t.Fatalf("普通文件应返回 nil，实际 %v", *got)
	}
}

// TestWritableInRejectsOutsideRoots 确认探测接口不会去探白名单外的路径——
// 它是 GET 接口，任何已登录用户都能传任意 path。
func TestWritableInRejectsOutsideRoots(t *testing.T) {
	if _, ok := WritableIn([]string{"/vol1"}, "/etc"); ok {
		t.Fatal("/etc 不在白名单内，应被拒绝")
	}
}
