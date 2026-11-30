// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package config

// 第二轮修 bug 的回归用例（C1 坏配置拒载、C2 原子写、I1/I2 字段校验）。
// 每条用例对应一个具体缺陷；实现改动后再删用例等于允许缺陷回潮。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// TestLoadCorruptConfigReturnsError C1：config.json 存在但解析失败时不得静默回落 Default。
//
// 旧实现 `if b, err := os.ReadFile(path); err == nil { _ = json.Unmarshal(b, cfg) }`
// 把解析错误一起吞掉：半截/0 字节/多逗号的 config.json 会让整份配置变成 Default，
// PasswordHash 与 AccessToken 一起清空 → authMode=setup → 同网段任何人都能抢先
// 调 /api/password/setup 设密码接管；volumes / protect_paths 也一起丢失。
func TestLoadCorruptConfigReturnsError(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"半截JSON", `{"min_size":1024,"hash_workers":`},
		{"零字节", ``},
		{"多逗号", `{"min_size":1024,,,}`},
		{"括号不配对", `{"min_size":1024`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.json")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			m, err := Load(dir)
			if err == nil {
				t.Fatalf("坏 config.json 必须返回错误，实际 err=nil（manager=%v）", m != nil)
			}
			// 错误信息要能让用户找到现场，必须提到配置文件与备份动作。
			if !strings.Contains(err.Error(), "config.json") {
				t.Errorf("错误信息应指明是 config.json 解析失败，实际：%v", err)
			}

			// 现场必须保留：改名为 config.json.corrupt-<时间戳>，内容与原坏文件一致。
			backups, gerr := filepath.Glob(filepath.Join(dir, "config.json.corrupt-*"))
			if gerr != nil {
				t.Fatal(gerr)
			}
			if len(backups) != 1 {
				t.Fatalf("应留下 1 个 config.json.corrupt-* 备份，实际 %d 个：%v", len(backups), backups)
			}
			got, rerr := os.ReadFile(backups[0])
			if rerr != nil {
				t.Fatal(rerr)
			}
			if string(got) != tc.body {
				t.Errorf("备份内容被改写：得到 %q，期望原样 %q", string(got), tc.body)
			}
			// 坏文件本身已被移走，避免下次启动重复报同一个错。
			if _, serr := os.Stat(path); !os.IsNotExist(serr) {
				t.Errorf("坏文件应已改名为备份，实际仍存在（err=%v）", serr)
			}
		})
	}
}

// TestLoadMissingConfigUsesDefaults C1 的另一半：文件不存在是首次启动的正常路径，必须不报错。
func TestLoadMissingConfigUsesDefaults(t *testing.T) {
	dir := t.TempDir()
	m, err := Load(dir)
	if err != nil {
		t.Fatalf("无 config.json 时应正常返回默认配置，实际 err=%v", err)
	}
	c := m.Get()
	if c.Addr != ":18898" {
		t.Errorf("默认监听地址应为 :18898，实际 %q", c.Addr)
	}
	if c.FullRescanHours != 24 {
		t.Errorf("默认定时重扫应为 24 小时，实际 %d", c.FullRescanHours)
	}
	// 首次启动不该凭空造出备份文件。
	if backups, _ := filepath.Glob(filepath.Join(dir, "config.json.corrupt-*")); len(backups) != 0 {
		t.Errorf("无配置文件时不应产生 .corrupt- 备份：%v", backups)
	}
}

// TestReplaceAtomicUniqueTemp C2：写盘必须用唯一临时名，绝不占用固定的 config.json.tmp。
//
// 旧实现固定 tmp := path+".tmp" 且无写锁：并发 Replace（设置页保存 / 首次设密码 /
// AddBrowseRoot）会往同一个 .tmp 里写，半截 JSON 被 rename 成正式配置。
// 这里预先放一个同名哨兵文件：唯一临时名实现下它必须原样存活；
// 旧实现会把它覆盖再改名，哨兵随之消失。
func TestReplaceAtomicUniqueTemp(t *testing.T) {
	dir := t.TempDir()
	m, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(dir, "config.json.tmp")
	const sentinelBody = "别动我：固定临时名的哨兵"
	if err := os.WriteFile(sentinel, []byte(sentinelBody), 0o600); err != nil {
		t.Fatal(err)
	}

	c := m.Get()
	c.MinSize = 4096
	if err := m.Replace(c); err != nil {
		t.Fatalf("Replace 失败：%v", err)
	}

	got, err := os.ReadFile(sentinel)
	if err != nil {
		t.Fatalf("固定名临时文件被占用/覆盖了：%v", err)
	}
	if string(got) != sentinelBody {
		t.Errorf("固定名 config.json.tmp 被改写：得到 %q，期望 %q", string(got), sentinelBody)
	}

	// 落位后的正式文件必须是完整 JSON 且权限 0600（含 access_token / password_hash）。
	body, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("落盘内容不是合法 JSON：%v（%q）", err, body)
	}
	if raw["min_size"] != float64(4096) {
		t.Errorf("min_size 未落盘：%v", raw["min_size"])
	}
	info, err := os.Stat(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("config.json 权限应为 0600，实际 %04o", perm)
	}

	// 除哨兵外不应残留任何临时文件。
	leftovers, _ := filepath.Glob(filepath.Join(dir, "config.json.tmp*"))
	for _, p := range leftovers {
		if p != sentinel {
			t.Errorf("写盘成功后残留临时文件：%s", p)
		}
	}
}

// TestReplaceConcurrentRace C2：并发 Replace 不能写出半截 JSON。
// 配合 -race 运行，同时验证写路径已被串行化。
func TestReplaceConcurrentRace(t *testing.T) {
	dir := t.TempDir()
	m, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}

	const n = 50
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := m.Get()
			c.MinSize = int64(i + 1)
			errs[i] = m.Replace(c)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("并发 Replace[%d] 失败：%v", i, err)
		}
	}

	body, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("并发写后 config.json 不可解析（半截 JSON）：%v（%q）", err, body)
	}
	// 必须还能被 Load 正常读回，而不是只「文件里有东西」。
	m2, err := Load(dir)
	if err != nil {
		t.Fatalf("并发写后 Load 失败：%v", err)
	}
	if got := m2.Get().MinSize; got < 1 || got > n {
		t.Errorf("落盘值应来自某一次并发写（1–%d），实际 %d", n, got)
	}
}

// TestValidateFullRescanHoursClamped I1：full_rescan_hours 必须钳制在 [0, 8760]。
// 旧实现无任何校验：hours > 2562047 时 time.Duration(hours)*time.Hour 溢出为负数，
// time.NewTicker 直接 panic，且坏值已落盘 → 每次启动都崩。
func TestValidateFullRescanHoursClamped(t *testing.T) {
	cases := []struct {
		in   int
		want int
	}{
		{0, 0},          // 0 = 关闭
		{24, 24},        // 合法值不动
		{8760, 8760},    // 上界
		{8761, 8760},    // 刚越界
		{3000000, 8760}, // 溢出元凶
		{-1, 0},         // 负数钳到 0（关闭）
	}
	for _, tc := range cases {
		c := Default(t.TempDir())
		c.FullRescanHours = tc.in
		if err := validateConfig(c, false); err != nil {
			t.Fatalf("宽松校验不该报错（in=%d）：%v", tc.in, err)
		}
		if c.FullRescanHours != tc.want {
			t.Errorf("full_rescan_hours %d 应钳到 %d，实际 %d", tc.in, tc.want, c.FullRescanHours)
		}
	}

	// strict（设置页保存）对越界值要报错，而不是静默改值。
	for _, in := range []int{-1, 8761, 3000000} {
		c := Default(t.TempDir())
		c.FullRescanHours = in
		if err := validateConfig(c, true); err == nil {
			t.Errorf("严格模式应拒绝 full_rescan_hours=%d", in)
		}
	}
	// 合法值严格模式必须放行。
	c := Default(t.TempDir())
	c.FullRescanHours = 168
	if err := validateConfig(c, true); err != nil {
		t.Errorf("严格模式应接受 full_rescan_hours=168：%v", err)
	}
}

// TestValidateRenameUndoMinutes I2：改名撤销预算限定 1–1440 分钟；0 视为未设，回默认 240。
func TestValidateRenameUndoMinutes(t *testing.T) {
	cases := []struct {
		in   int
		want int
	}{
		{240, 240},
		{1, 1},
		{1440, 1440},
		{0, 240},    // 未设 → 默认
		{-30, 240},  // 负数 → 默认
		{5000, 240}, // 越界 → 默认
	}
	for _, tc := range cases {
		c := Default(t.TempDir())
		c.RenameUndoMinutes = tc.in
		if err := validateConfig(c, false); err != nil {
			t.Fatalf("宽松校验不该报错（in=%d）：%v", tc.in, err)
		}
		if c.RenameUndoMinutes != tc.want {
			t.Errorf("rename_undo_minutes %d 应为 %d，实际 %d", tc.in, tc.want, c.RenameUndoMinutes)
		}
	}

	// 严格模式拒绝越界，避免把 1 分钟的撤销窗口存下去。
	// 0 例外：零值 Config 在严格模式下必须合法（与 hardlink_policy 的空值约定一致），
	// 由上面的用例覆盖「0 → 默认 240」。
	for _, in := range []int{-5, 1441} {
		c := Default(t.TempDir())
		c.RenameUndoMinutes = in
		if err := validateConfig(c, true); err == nil {
			t.Errorf("严格模式应拒绝 rename_undo_minutes=%d", in)
		}
	}
	// 零值在严格模式下合法，并被补成默认值。
	c := Default(t.TempDir())
	c.RenameUndoMinutes = 0
	if err := validateConfig(c, true); err != nil {
		t.Errorf("严格模式应接受未设（0）的 rename_undo_minutes：%v", err)
	}
	if c.RenameUndoMinutes != 240 {
		t.Errorf("0 应补成默认 240，实际 %d", c.RenameUndoMinutes)
	}
}

// TestValidateUnifyExt I2：unify_ext 只接受 off/jpg/jpeg，空串等价 off。
func TestValidateUnifyExt(t *testing.T) {
	// 合法值原样保留。
	for _, v := range []string{"off", "jpg", "jpeg"} {
		c := Default(t.TempDir())
		c.UnifyExt = v
		if err := validateConfig(c, true); err != nil {
			t.Errorf("严格模式应接受 unify_ext=%q：%v", v, err)
		}
		if c.UnifyExt != v {
			t.Errorf("unify_ext=%q 被改写为 %q", v, c.UnifyExt)
		}
	}

	// 空串 = 未设，等价 off（旧 config.json 缺字段时也要在状态视图里显示 off）。
	c := Default(t.TempDir())
	c.UnifyExt = ""
	if err := validateConfig(c, false); err != nil {
		t.Fatalf("空 unify_ext 不该报错：%v", err)
	}
	if c.UnifyExt != "off" {
		t.Errorf("空 unify_ext 应归一为 off，实际 %q", c.UnifyExt)
	}

	// 未知值：宽松回退 off，严格报错。
	c = Default(t.TempDir())
	c.UnifyExt = "png"
	if err := validateConfig(c, false); err != nil {
		t.Fatalf("宽松校验不该报错：%v", err)
	}
	if c.UnifyExt != "off" {
		t.Errorf("未知 unify_ext 应回退 off，实际 %q", c.UnifyExt)
	}
	c = Default(t.TempDir())
	c.UnifyExt = "png"
	if err := validateConfig(c, true); err == nil {
		t.Error("严格模式应拒绝 unify_ext=png")
	}
}

// TestValidateAddr I2：监听地址必须是 host:port 或 :port，端口 1–65535；空串视为未设。
func TestValidateAddr(t *testing.T) {
	valid := []string{"", ":18898", "127.0.0.1:18898", "0.0.0.0:8080", "localhost:18898", "[::1]:18898"}
	for _, v := range valid {
		c := Default(t.TempDir())
		c.Addr = v
		if err := validateConfig(c, true); err != nil {
			t.Errorf("严格模式应接受 addr=%q：%v", v, err)
		}
		if c.Addr != v {
			t.Errorf("addr=%q 被改写为 %q（空串表示未设，合法值不该被动）", v, c.Addr)
		}
	}

	invalid := []string{
		"18898",          // 缺端口
		":0",             // 端口下界外
		":65536",         // 端口上界外
		":abc",           // 端口非数字
		"127.0.0.1:",     // 空端口
		"127.0.0.1:80/x", // 端口带垃圾
	}
	for _, v := range invalid {
		c := Default(t.TempDir())
		c.Addr = v
		if err := validateConfig(c, true); err == nil {
			t.Errorf("严格模式应拒绝 addr=%q", v)
		}
	}

	// 宽松模式（Load）不因一个坏地址拒绝启动，但要保留原值不改动（不静默改端口）。
	c := Default(t.TempDir())
	c.Addr = "18898"
	if err := validateConfig(c, false); err != nil {
		t.Fatalf("宽松校验不该报错：%v", err)
	}
	if c.Addr != "18898" {
		t.Errorf("宽松模式不应改写 addr，实际 %q", c.Addr)
	}
}

// TestSetAddrOnlyUpdatesMemory 全局 --addr 只覆盖内存，不落盘。
// 旧实现走 Replace 落盘并 `_ =` 吞掉错误：端口来自安装向导，把它写进 config.json
// 会在下次改端口时留下与实际监听不一致的旧值，写盘失败也无人知晓。
func TestSetAddrOnlyUpdatesMemory(t *testing.T) {
	dir := t.TempDir()
	m, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetAddr(":28898"); err != nil {
		t.Fatalf("SetAddr 失败：%v", err)
	}
	if got := m.Get().Addr; got != ":28898" {
		t.Fatalf("内存配置应更新为 :28898，实际 %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json")); !os.IsNotExist(err) {
		t.Errorf("SetAddr 不应落盘，config.json 却出现了（err=%v）", err)
	}

	// 非法地址要报错且不改动内存，避免监听时才失败。
	if err := m.SetAddr("28898"); err == nil {
		t.Error("非法监听地址应被 SetAddr 拒绝")
	}
	if got := m.Get().Addr; got != ":28898" {
		t.Errorf("被拒绝后内存配置不该变，实际 %q", got)
	}
}
