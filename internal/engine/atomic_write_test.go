// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 E11：
//   - 类型分布缓存原先写固定 .tmp 名、无 fsync、失败不清理，断电/并发可能留半截文件；
//   - 巡检标记文件损坏时把零值当结论，日志里出现假的 pid=0。
// 修法是统一走 atomicWriteFile（唯一临时名 + fsync + rename + 失败清理），
// 损坏标记直接删除而不是当结论。

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"verify/internal/applog"
)

// TestAtomicWriteFileNoLeftoverOnFailure 回归 E11（写入失败不留残骸）：
// 目标目录不可写时 atomicWriteFile 必须返回错误，且目录里不能出现半截临时文件。
func TestAtomicWriteFileNoLeftoverOnFailure(t *testing.T) {
	dir := t.TempDir()
	// 把目录设成只读，CreateTemp 必失败。
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	target := filepath.Join(dir, "out.json")
	err := atomicWriteFile(target, []byte(`{"a":1}`), 0o600)
	if err == nil {
		t.Skip("当前用户对该目录仍可写（可能以 root 运行），跳过只读失败用例")
	}
	// 读回目录，确认没有任何临时残骸。
	entries, rerr := os.ReadDir(dir)
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, e := range entries {
		t.Fatalf("写入失败后不应残留文件，发现 %q", e.Name())
	}
}

// TestAtomicWriteFileOverwritesCompletely 回归 E11（原子替换）：
// 对已存在的文件写入必须整体替换，不能出现「旧内容 + 新内容」拼接。
func TestAtomicWriteFileOverwritesCompletely(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "data.json")
	if err := os.WriteFile(target, []byte("OLD-LONG-CONTENT-XXXXXXXXXXXXXXXXXXXX"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"new":true}`)
	if err := atomicWriteFile(target, want, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("内容应被整体替换：got=%q want=%q", got, want)
	}
	// 目录里只应有目标文件，没有 .tmp 残骸。
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("不应残留临时文件 %q", e.Name())
		}
	}
}

// TestAtomicWriteFileConcurrent 回归 E11（并发写互不踩）：
// 多轮并发写同一目标，每次读回都必须是某一次写入的完整内容，不能是半截。
func TestAtomicWriteFileConcurrent(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "race.json")
	payloadA := []byte(`{"writer":"a","pad":"` + strings.Repeat("a", 4000) + `"}`)
	payloadB := []byte(`{"writer":"b","pad":"` + strings.Repeat("b", 4000) + `"}`)

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); _ = atomicWriteFile(target, payloadA, 0o600) }()
		go func() { defer wg.Done(); _ = atomicWriteFile(target, payloadB, 0o600) }()
	}
	wg.Wait()

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payloadA) && string(got) != string(payloadB) {
		t.Fatalf("并发写后文件应是某一次的完整内容，实际长度 %d、开头 %q", len(got), string(got[:min(40, len(got))]))
	}
}

// TestWriteTypeStatsTmpNameNotShared 回归 E11（类型分布缓存的固定 tmp 名）：
// 旧实现把临时内容写到固定的 `path+".tmp"`。只要这个名字被占用（上次留下的残骸、
// 或另一个进程恰好也在写），os.WriteFile 直接失败 → 本次缓存写不进去。
// 新实现用 CreateTemp 生成唯一临时名，不受占用影响。
func TestWriteTypeStatsTmpNameNotShared(t *testing.T) {
	dir := t.TempDir()
	// 占住旧实现会用的固定临时名（用一个目录，确保不是普通文件可覆盖）。
	if err := os.Mkdir(filepath.Join(dir, typeStatsFileName+".tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	types := []TypeStat{{Ext: "mkv", Files: 3, Bytes: 300}}
	if _, err := writeTypeStats(dir, types, 123); err != nil {
		t.Fatalf("固定临时名被占用时写入不应失败（应使用唯一临时名）：%v", err)
	}
	got, at, err := loadTypeStats(dir)
	if err != nil {
		t.Fatalf("写后应能读回：%v", err)
	}
	if at != 123 || len(got) != 1 || got[0].Ext != "mkv" {
		t.Fatalf("读回内容不对：at=%d got=%+v", at, got)
	}
}

// TestWriteTypeStatsConcurrentNoLeftover 回归 E11（类型分布缓存并发写）：
// 并发写同一份类型分布缓存，最终文件必须能解析、且目录里不留 .tmp 残骸。
func TestWriteTypeStatsConcurrentNoLeftover(t *testing.T) {
	dir := t.TempDir()
	mk := func(n int) []TypeStat {
		cnt := 400
		if n%2 == 0 {
			cnt = 8
		}
		out := make([]TypeStat, 0, cnt)
		for i := 0; i < cnt; i++ {
			out = append(out, TypeStat{Ext: fmt.Sprintf("e%d-%d-%s", n, i, strings.Repeat("x", 200)), Files: int64(i), Bytes: int64(i * 10)})
		}
		return out
	}
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, _ = writeTypeStats(dir, mk(n), int64(n+1))
		}(i)
	}
	wg.Wait()

	types, at, err := loadTypeStats(dir)
	if err != nil {
		t.Fatalf("并发写后缓存应可解析，实际 %v", err)
	}
	if at <= 0 || (len(types) != 400 && len(types) != 8) {
		t.Fatalf("并发写后应是某一次完整结果：at=%d len=%d", at, len(types))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("写入后不应残留临时文件 %q", e.Name())
		}
	}
}

// TestCleanStaleProbeMarkCorrupt 回归 E11（损坏标记不当结论）：
// 标记文件是半截 JSON 时，清理函数必须把它删掉，且日志里不能出现 pid=0。
func TestCleanStaleProbeMarkCorrupt(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, _ := newHealthTestEngine(t)

	logDir := t.TempDir()
	if err := applog.Init(logDir, logDir); err != nil {
		t.Fatal(err)
	}
	// 测试里没有 main.go 的 log.SetOutput(applog.Out())，这里补上才能把 applog.Info
	// 真正写进 verify.log，否则只能从 stderr 看到、读文件为空。
	prevOut := log.Writer()
	log.SetOutput(applog.Out())
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		_ = applog.Close()
	})

	dataDir := e.cfg.Get().DataDir
	if dataDir == "" {
		t.Skip("测试引擎没有 DataDir")
	}
	p := filepath.Join(dataDir, "auto_probe.state")
	// 半截 JSON：模拟断电写了一半。
	if err := os.WriteFile(p, []byte(`{"pid": 12`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.cleanStaleProbeMark()
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("损坏的标记文件应被删除：%v", err)
	}
	// 日志里不能出现假的 pid=0（旧实现把零值当结论）。
	applog.Flush()
	logs, err := os.ReadFile(applog.Path())
	if err != nil {
		t.Fatalf("读取日志失败：%v", err)
	}
	text := string(logs)
	if strings.Contains(text, "pid=0") {
		t.Fatalf("损坏标记不应产生 pid=0 的结论，实际日志含：%s", text)
	}
	if !strings.Contains(text, "标记文件损坏") {
		t.Fatalf("应记录「标记文件损坏」，实际日志：%s", text)
	}
}
