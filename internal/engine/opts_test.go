package engine

import (
	"testing"

	"verify/internal/config"
)

// TestOpOptions 校验 opOptions 的优先级：请求 true > 配置 allow > 默认 false。
func TestOpOptions(t *testing.T) {
	// (a) 配置 skip + 无选项 → false（默认不处理硬链接）。
	m, err := config.Load(t.TempDir())
	if err != nil {
		t.Fatalf("加载默认配置失败: %v", err)
	}
	e := &Engine{cfg: m}
	if got := e.opOptions(nil).AllowHardlink; got {
		t.Fatalf("配置 skip 且无选项时应为 false，实际 %v", got)
	}

	// (b) 配置 allow + 无选项 → true（配置放行生效）。
	cfgAllow := m.Get()
	cfgAllow.HardlinkPolicy = "allow"
	if err := m.Replace(cfgAllow); err != nil {
		t.Fatalf("切换到 allow 配置失败: %v", err)
	}
	if got := e.opOptions(nil).AllowHardlink; !got {
		t.Fatalf("配置 allow 时应为 true，实际 %v", got)
	}

	// (c) 配置 skip + WithAllowHardlink() → true（请求覆盖配置）。
	m2, err := config.Load(t.TempDir())
	if err != nil {
		t.Fatalf("加载默认配置失败: %v", err)
	}
	e2 := &Engine{cfg: m2}
	if got := e2.opOptions([]OpOption{WithAllowHardlink()}).AllowHardlink; !got {
		t.Fatalf("请求放行时应为 true，实际 %v", got)
	}
}
