package engine

import (
	"os"
	"testing"
	"verify/internal/config"
)

func TestTypeStatsCacheRoundTrip(t *testing.T) {
	dir := t.TempDir()
	types := []TypeStat{{Ext: "mp4", Files: 3, Bytes: 100}, {Ext: "jpg", Files: 2, Bytes: 40}}
	at, err := saveTypeStats(dir, types)
	if err != nil {
		t.Fatalf("保存失败：%v", err)
	}
	if at <= 0 {
		t.Fatalf("时间戳无效：%d", at)
	}
	got, gotAt, err := loadTypeStats(dir)
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if gotAt != at || len(got) != len(types) || got[0].Ext != "mp4" || got[0].Files != 3 {
		t.Fatalf("回读不一致：at=%d types=%+v", gotAt, got)
	}
	if info, err := os.Stat(typeStatsPath(dir)); err != nil {
		t.Fatalf("缓存文件不存在：%v", err)
	} else if info.Mode().Perm()&0o077 != 0 {
		// 部分文件系统（NAS 上的非 POSIX 卷）会把 0600 报成 0700，只要求组/其他人不可读写。
		t.Fatalf("缓存不应允许组或其他用户访问，实际 %o", info.Mode().Perm())
	}
}

func TestTypeStatsCacheIndexOnly(t *testing.T) {
	dir := t.TempDir()
	types := []TypeStat{{Ext: "jpg", Files: 1, Bytes: 5}}
	if at, err := writeTypeStats(dir, types, 0); err != nil || at != 0 {
		t.Fatalf("索引来源不应带时间：at=%d err=%v", at, err)
	}
	got, gotAt, err := loadTypeStats(dir)
	if err != nil || gotAt != 0 || len(got) != 1 || got[0].Ext != "jpg" {
		t.Fatalf("索引来源回读失败：types=%+v at=%d err=%v", got, gotAt, err)
	}
}

func TestTypeStatsCacheMissingAndCorrupt(t *testing.T) {
	dir := t.TempDir()
	if types, at, err := loadTypeStats(dir); err != nil || len(types) != 0 || at != 0 {
		t.Fatalf("无缓存时应返回空，实际 types=%+v at=%d err=%v", types, at, err)
	}
	if err := os.WriteFile(typeStatsPath(dir), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadTypeStats(dir); err == nil {
		t.Fatal("损坏缓存应返回错误")
	}
}

// TestTypeStatsCacheEmptyScan 守住「扫描完成但确实没有文件」：空数组也要落盘并带回
// 时间戳，重启后不能把更早的旧图表/索引结果重新显示出来。
func TestTypeStatsCacheEmptyScan(t *testing.T) {
	dir := t.TempDir()
	at, err := saveTypeStats(dir, nil)
	if err != nil || at <= 0 {
		t.Fatalf("空扫描结果应带时间落盘：at=%d err=%v", at, err)
	}
	got, gotAt, err := loadTypeStats(dir)
	if err != nil || len(got) != 0 || gotAt != at {
		t.Fatalf("空扫描结果回读失败：types=%+v at=%d err=%v", got, gotAt, err)
	}
	if _, err := os.Stat(typeStatsPath(dir)); err != nil {
		t.Fatalf("空扫描结果应写入缓存文件：%v", err)
	}
	// 索引来源的空结果没有意义，不允许用 at=0 的空数组伪装成有效缓存。
	if at, err := writeTypeStats(dir, nil, 0); err != nil || at != 0 {
		t.Fatalf("索引来源空结果不应写盘：at=%d err=%v", at, err)
	}
}

// TestPersistTypeStatsEmptyScan 验证枚举到 0 个文件时也会写空缓存，
// 否则重启后会把更早一次的旧图表重新显示出来。
func TestPersistTypeStatsEmptyScan(t *testing.T) {
	dir := t.TempDir()
	m, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{cfg: m}
	e.persistTypeStats()
	st := e.State()
	if st.TypesAt <= 0 {
		t.Fatalf("空扫描应记录时间戳：%d", st.TypesAt)
	}
	got, gotAt, err := loadTypeStats(dir)
	if err != nil || len(got) != 0 || gotAt != st.TypesAt {
		t.Fatalf("空扫描缓存回读失败：types=%+v at=%d err=%v", got, gotAt, err)
	}
}

// TestLoadCachedTypeStatsEmptyScan 验证启动恢复不会把「0 个文件」当成缓存缺失，
// 否则会回填索引并让刚被清空的概览图重新出现旧数据。
func TestLoadCachedTypeStatsEmptyScan(t *testing.T) {
	dir := t.TempDir()
	m, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	at, err := saveTypeStats(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{cfg: m}
	e.loadCachedTypeStats()
	st := e.State()
	if st.TypesAt != at || st.LastScan != at || len(st.Types) != 0 {
		t.Fatalf("空扫描缓存恢复错误：types=%+v types_at=%d last_scan=%d", st.Types, st.TypesAt, st.LastScan)
	}
}
