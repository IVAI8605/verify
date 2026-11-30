package main

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"verify/internal/applog"
	"verify/internal/config"
)

// TestMigrateLegacyDataDir 复现 v1.19 改名迁移路径（v1.20.x 三处缺陷的回归验证）。
func TestMigrateLegacyDataDir(t *testing.T) {
	base := t.TempDir() // 模拟 fnOS 应用数据目录
	legacy := filepath.Join(base, "dupclean", "data")
	newDir := filepath.Join(base, "verify", "data")

	// 旧数据：db + 配置（带 volumes）
	if err := os.MkdirAll(legacy, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "dupclean.db"), []byte("OLDDB"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "config.json"), []byte(`{"volumes":["/vol1/1000/x"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 场景 1（v1.20.0 缺陷）：新目录被 cmd 预建为空目录 → 应接管
	if err := os.MkdirAll(newDir, 0o750); err != nil {
		t.Fatal(err)
	}
	migrateLegacyDataDir(newDir)
	if _, err := os.Stat(filepath.Join(newDir, "verify.db")); err != nil {
		t.Fatalf("空新目录应被接管（v1.20.0 缺陷回归）：%v", err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatal("旧目录应被移走")
	}

	// 场景 2（v1.20.1 缺陷）：新目录含「未初始化生成物」（空库+默认配置）→ 应接管
	// 重建旧数据与新目录
	if err := os.MkdirAll(legacy, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "dupclean.db"), []byte("OLDDB2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(newDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "verify.db"), []byte("EMPTY"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "config.json"), []byte(`{"volumes":null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	migrateLegacyDataDir(newDir)
	b, err := os.ReadFile(filepath.Join(newDir, "verify.db"))
	if err != nil || string(b) != "OLDDB2" {
		t.Fatalf("未初始化新目录应被接管（v1.20.1 缺陷回归）：err=%v db=%q", err, string(b))
	}

	// 场景 3（v1.20.2 缺陷）：新目录有用户数据（volumes 非空）→ 必须跳过防覆盖
	if err := os.MkdirAll(legacy, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "dupclean.db"), []byte("OLDDB3"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "config.json"), []byte(`{"volumes":["/vol1/1000/y"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "verify.db"), []byte("USERDATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	migrateLegacyDataDir(newDir)
	b, _ = os.ReadFile(filepath.Join(newDir, "verify.db"))
	if string(b) != "USERDATA" {
		t.Fatal("已初始化的新目录必须跳过防覆盖（v1.20.2 缺陷回归）")
	}
	if _, err := os.Stat(filepath.Join(legacy, "dupclean.db")); err != nil {
		t.Fatal("已初始化场景旧数据不应被动")
	}
}

// TestInvalidAddrLogsAndExits 回归 I2：
// --addr 非法时，main.go 在 applog 已接管 log 输出之后用 log.Fatalf 报错。
// applog 是攒批写入（32 行 / 2 秒），log.Fatalf 里的 os.Exit(1) 跳过 defer applog.Close()，
// 那行错误就留在 pending 缓冲里一起消失——实测三处输出全空、只看到 exit 1。
// 这里直接走 fatalStartup（main 用的同一条出口），断言消息真的落盘了。
func TestInvalidAddrLogsAndExits(t *testing.T) {
	dir := t.TempDir()
	if err := applog.Init(dir, dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = applog.Close() }()
	// 复刻 main 里的接线：log 输出接到 applog.Out()（攒批写入），否则 applog.Error
	// 只会打到默认的 stderr，测不出「消息是否真的落盘」。
	log.SetFlags(0)
	log.SetOutput(applog.Out())
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	cfgMgr, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	// 前提自检：garbage 确实会被配置校验拒绝，不是走到别的分支。
	setErr := cfgMgr.SetAddr("garbage")
	if setErr == nil {
		t.Fatal("前提不成立：--addr garbage 应被 SetAddr 拒绝")
	}

	if code := fatalStartup("监听地址非法：%v", setErr); code != 1 {
		t.Fatalf("监听地址非法应返回退出码 1，实际 %d", code)
	}

	// 核心断言：消息必须已经落到日志文件，而不是留在 applog 的 pending 缓冲里。
	data, err := os.ReadFile(applog.Path())
	if err != nil {
		t.Fatalf("读日志文件失败：%v", err)
	}
	if !strings.Contains(string(data), "监听地址非法") {
		t.Fatalf("监听地址非法的提示没有落盘（被 applog 缓冲吞掉），日志内容：\n%s", data)
	}
	if !strings.Contains(string(data), "garbage") {
		t.Fatalf("提示里应带上实际地址值，日志内容：\n%s", data)
	}
}
