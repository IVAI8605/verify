// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 E3：清理计划把「真失败」并进「跳过」，且定时执行失败被写成成功。
//
// 旧行为：res.Skipped += len(tr.Failed)、没有 Failed 字段、Groups 对全失败组也 ++，
// RunCleanupPlan 只看 runErr（而 executeCleanupPlan 恒返回 nil），于是「全部失败」
// 在计划页显示成「移入隔离区 0 个文件」的成功记录。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"verify/internal/store"
)

// seedHashedFile 造一个真实文件并入库、写入指定哈希，返回文件行 ID。
func seedHashedFile(t *testing.T, st *store.Store, root, name string, size int64, hash string) (string, int64) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	id, err := st.UpsertOne(context.Background(), store.FileInfo{
		Path: p, Volume: root, Name: name, Size: info.Size(),
		Mtime: info.ModTime().UnixNano(), Ext: filepath.Ext(p),
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetHash(context.Background(), id, hash); err != nil {
		t.Fatal(err)
	}
	return p, id
}

// TestCleanupPlanCountsRealFailuresAsFailed 回归 E3：
// 一组文件里被选中的那份在入库后 mtime 变了 → 隔离复核拒绝 → 该组移入隔离区失败。
// 断言：Failed > 0、Skipped 不因失败而增大、Trashed==0、Groups==0（全失败组不计）。
func TestCleanupPlanCountsRealFailuresAsFailed(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, st := newHealthTestEngine(t)
	ctx := context.Background()
	// 清理计划要拿 IO 独占组；本用例只验统计口径，关掉闸门避免与 New() 起的
	// 后台 goroutine 互斥（闸门语义由 taskguard_* 用例覆盖）。
	conf := *e.cfg.Get()
	conf.TaskGuardEnabled = false
	if err := e.cfg.Replace(&conf); err != nil {
		t.Fatal(err)
	}

	// 同哈希两条：largest_size 保留大的，小的那条会被移入隔离区。
	big, _ := seedHashedFile(t, st, root, "big.bin", 200, "hash-dup")
	small, _ := seedHashedFile(t, st, root, "small.bin", 100, "hash-dup")
	_ = big

	// 让 small 的 mtime 与索引不一致：隔离前的复核会判「文件在索引后被修改」。
	info, err := os.Stat(small)
	if err != nil {
		t.Fatal(err)
	}
	later := info.ModTime().Add(60 * 1e9)
	if err := os.Chtimes(small, later, later); err != nil {
		t.Fatal(err)
	}

	plan := &store.CleanupPlan{
		Name: "t", Enabled: true, Schedule: "daily 03:00", MatchMode: "exact",
		RetainStrategy: "largest_size",
	}
	if err := st.SaveCleanupPlan(ctx, plan); err != nil {
		t.Fatal(err)
	}
	res, err := e.RunCleanupPlan(ctx, plan.ID)
	if err != nil {
		t.Fatalf("计划执行本身不应报错（失败应体现在结果里）：%v", err)
	}
	if res.Failed != 1 {
		t.Fatalf("被拒的 1 个文件应计入 Failed，实际 %+v", res)
	}
	if res.Skipped != 0 {
		t.Fatalf("真失败不应并进 Skipped，实际 Skipped=%d（%+v）", res.Skipped, res)
	}
	if res.Trashed != 0 {
		t.Fatalf("该组一个文件都没移走，Trashed 应为 0，实际 %d", res.Trashed)
	}
	if res.Groups != 0 {
		t.Fatalf("全失败组不应计入 Groups，实际 %d", res.Groups)
	}
	// 计划表里不能把这次执行写成成功。
	saved, err := st.GetCleanupPlan(ctx, plan.ID)
	if err != nil || saved == nil {
		t.Fatalf("读取计划失败：%v", err)
	}
	if saved.LastError == "" {
		t.Fatalf("部分失败必须写入 last_error，实际 result=%q", saved.LastResult)
	}
	if !strings.Contains(saved.LastResult, "失败") {
		t.Fatalf("last_result 应注明失败条数，实际 %q", saved.LastResult)
	}
}

// TestCleanupPlanGroupsCountsOnlyTrashedGroups 回归 E3 的 Groups 口径：
// 一组成功、一组全失败时，Groups 只算成功那组。
func TestCleanupPlanGroupsCountsOnlyTrashedGroups(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, st := newHealthTestEngine(t)
	ctx := context.Background()
	conf := *e.cfg.Get()
	conf.TaskGuardEnabled = false
	if err := e.cfg.Replace(&conf); err != nil {
		t.Fatal(err)
	}

	// 组 1：可正常隔离（小文件保持索引一致）。
	seedHashedFile(t, st, root, "ok-big.bin", 200, "hash-ok")
	seedHashedFile(t, st, root, "ok-small.bin", 100, "hash-ok")
	// 组 2：被选中的小文件 mtime 与索引不一致，隔离必失败。
	seedHashedFile(t, st, root, "bad-big.bin", 200, "hash-bad")
	badSmall, _ := seedHashedFile(t, st, root, "bad-small.bin", 100, "hash-bad")
	info, err := os.Stat(badSmall)
	if err != nil {
		t.Fatal(err)
	}
	later := info.ModTime().Add(60 * 1e9)
	if err := os.Chtimes(badSmall, later, later); err != nil {
		t.Fatal(err)
	}

	plan := &store.CleanupPlan{
		Name: "t2", Enabled: true, Schedule: "daily 03:00", MatchMode: "exact",
		RetainStrategy: "largest_size",
	}
	if err := st.SaveCleanupPlan(ctx, plan); err != nil {
		t.Fatal(err)
	}
	res, err := e.RunCleanupPlan(ctx, plan.ID)
	if err != nil {
		t.Fatalf("计划执行本身不应报错：%v", err)
	}
	if res.Trashed != 1 {
		t.Fatalf("应只有 1 个文件成功移入隔离区，实际 %+v", res)
	}
	if res.Failed != 1 {
		t.Fatalf("应记录 1 个失败，实际 %+v", res)
	}
	if res.Groups != 1 {
		t.Fatalf("Groups 只应算真正移走文件的那 1 组，实际 %d", res.Groups)
	}
	if res.Skipped != 0 {
		t.Fatalf("Skipped 不应包含失败，实际 %d", res.Skipped)
	}
}
