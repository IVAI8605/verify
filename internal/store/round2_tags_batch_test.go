// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package store

// 本文件是第二轮修 bug（store 层）标签与批量写的回归：
//
//	I3 UpsertVideoTag 用 LastInsertId 拿到别的表的 rowid
//	I6 ResetVideoAnalysis 的 IN (...) 不分片 → too many SQL variables
//	M1 ComputeFileTags 中途 Commit 失败留半套标签
//	M2 purgeStaleRenamePlans 吞掉全部错误
//	M4 UpdateProbePathsBatch 单事务无分片
//	M5 LatestTrashByOrig 无索引（EXPLAIN 全表扫）

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// TestUpsertVideoTagReturnsOwnID 回归 I3：
// ON CONFLICT(name) DO UPDATE 走 UPDATE 分支时 LastInsertId 不更新，
// 返回的是该连接上一次 INSERT 的 rowid（可能是 files/audit_log 的）。
// 用 MaxOpenConns(1) 把连接钉死，让「上次 INSERT 的 rowid」可复现。
func TestUpsertVideoTagReturnsOwnID(t *testing.T) {
	ctx := context.Background()
	s := openHealthStore(t)
	s.DB().SetMaxOpenConns(1)

	idA, err := s.UpsertVideoTag(ctx, "剧集名", TagModeExact, TagSourceDirname, "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertVideoTag(ctx, "年份", TagModeExact, TagSourceDirname, "", true, 1); err != nil {
		t.Fatal(err)
	}
	// 在同一连接上写 7 行 files，把 LastInsertId 顶到 files 的 rowid。
	for i := 0; i < 7; i++ {
		if _, err := s.DB().ExecContext(ctx,
			`INSERT INTO files(path,name,size,status) VALUES(?,?,1,'active')`,
			fmt.Sprintf("/vol1/tag/f%d.mkv", i), fmt.Sprintf("f%d.mkv", i)); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.UpsertVideoTag(ctx, "剧集名", TagModeSimilar, TagSourceDirname, "", false, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got != idA {
		t.Fatalf("同名 upsert 应返回原 ID %d，实际 %d（拿到的是别的表的 rowid）", idA, got)
	}
	// 返回值必须真的存在，且名字对得上
	var name string
	if err := s.DB().QueryRowContext(ctx, `SELECT name FROM video_tags WHERE id=?`, got).Scan(&name); err != nil {
		t.Fatalf("返回的 ID %d 在 video_tags 里查不到：%v", got, err)
	}
	if name != "剧集名" {
		t.Fatalf("返回的 ID 属于标签 %q，不是「剧集名」", name)
	}
}

// TestResetVideoAnalysisChunked 回归 I6：
// 一次绑定全部 ID，失败数超过 SQLite 变量上限时直接报 too many SQL variables，
// 接口回 409 且一条都没清。分片后 4 万个 ID 必须正常返回。
func TestResetVideoAnalysisChunked(t *testing.T) {
	ctx := context.Background()
	s := openHealthStore(t)
	const n = 40000
	ids := make([]int64, n)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	if _, err := s.ResetVideoAnalysis(ctx, ids); err != nil {
		t.Fatalf("4 万个 ID 应分片执行，实际报错：%v", err)
	}
	// 空集合仍是「作用于全部视频」，行为不变
	if _, err := s.ResetVideoAnalysis(ctx, nil); err != nil {
		t.Fatalf("空集合走全量分支，不该报错：%v", err)
	}
}

// TestComputeFileTagsFailureLeavesNoHalfSet 回归 M1：
// 旧实现按 5000 条中途 Commit 后重开事务，失败时留半套标签却报「已保存」。
// 改成幂等分片（每片先 DELETE 本片 file_id 再插入），失败时清空该标签并返回错误，
// 结果要么全空、要么与 vals 完全一致。
func TestComputeFileTagsFailureLeavesNoHalfSet(t *testing.T) {
	ctx := context.Background()
	s := openHealthStore(t)
	// 5001 个文件跨过 5000 条分片边界
	const n = 5001
	ids := make([]int64, 0, n)
	for i := 0; i < n; i++ {
		dir := fmt.Sprintf("/vol1/tag/%05d", i)
		res, err := s.DB().ExecContext(ctx,
			`INSERT INTO files(path,name,size,status) VALUES(?,?,1,'active')`, dir+"/f.mkv", "f.mkv")
		if err != nil {
			t.Fatal(err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	tagID, err := s.UpsertVideoTag(ctx, "剧集名", TagModeExact, TagSourceDirname, "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	// 让第 2 片（第 5001 个文件）的插入失败
	failOn(t, s, "fail_ft_insert", "INSERT", "file_tags", fmt.Sprintf("NEW.file_id = %d", ids[n-1]))

	if _, err := s.ComputeFileTags(ctx, tagID); err == nil {
		t.Fatal("第 2 片失败必须返回错误，不能报「已保存」")
	}
	left := countRows(t, s, `SELECT COUNT(*) FROM file_tags WHERE tag_id=?`, tagID)
	if left != 0 && left != n {
		t.Fatalf("失败后该标签应全空或完整，实际残留 %d 条", left)
	}
}

// TestPurgeStaleRenamePlansReportsError 回归 M2：
// 旧实现查询失败直接 return、Exec 与 Commit 都 `_, _ =`、也没有 rows.Err()，
// 清理失败完全静默。改为返回 error 供调用方记日志。
func TestPurgeStaleRenamePlansReportsError(t *testing.T) {
	ctx := context.Background()
	s := openHealthStore(t)
	// 一条过期且没有 pending 明细的计划
	res, err := s.DB().ExecContext(ctx,
		`INSERT INTO rename_plans(created_at,total,status) VALUES(?,?,'planned')`, int64(1000), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := res.LastInsertId(); err != nil {
		t.Fatal(err)
	}
	if err := s.purgeStaleRenamePlans(ctx, 2000); err != nil {
		t.Fatalf("正常清理不该报错：%v", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM rename_plans`); n != 0 {
		t.Fatalf("过期计划应被删除，实际还剩 %d 条", n)
	}

	// 再放一条（带一条已完成的明细，BEFORE DELETE 触发器才会逐行触发），
	// 并让明细删除失败：必须把错误交回去
	res2, err := s.DB().ExecContext(ctx,
		`INSERT INTO rename_plans(created_at,total,status) VALUES(?,?,'planned')`, int64(1000), 1)
	if err != nil {
		t.Fatal(err)
	}
	planID, err := res2.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().ExecContext(ctx,
		`INSERT INTO rename_plan_items(plan_id,idx,old_path,old_name,new_name,state)
		 VALUES(?,0,'/v/a.txt','a.txt','b.txt','done')`, planID); err != nil {
		t.Fatal(err)
	}
	failOn(t, s, "fail_plan_items_del", "DELETE", "rename_plan_items", "")
	if err := s.purgeStaleRenamePlans(ctx, 2000); err == nil {
		t.Fatal("删除明细失败必须返回错误，不能静默吞掉")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM rename_plans`); n != 1 {
		t.Fatalf("失败后应整体回滚、计划保留，实际 %d 条", n)
	}
}

// TestUpdateProbePathsBatchChunked 回归 M4：
// 单事务绑定全部路径，跨过 1000 条后要分片，与 RenameFilePathsBatch 同口径。
func TestUpdateProbePathsBatchChunked(t *testing.T) {
	ctx := context.Background()
	s := openHealthStore(t)
	const n = 2500
	pairs := make([][2]string, 0, n)
	for i := 0; i < n; i++ {
		old := fmt.Sprintf("/vol1/old/%05d.mkv", i)
		nw := fmt.Sprintf("/vol1/new/%05d.mkv", i)
		if err := s.SaveProbeCache(ctx, []ProbeEntry{{Path: old, Size: int64(i), Status: ProbeOK}}); err != nil {
			t.Fatal(err)
		}
		pairs = append(pairs, [2]string{old, nw})
	}
	if err := s.UpdateProbePathsBatch(ctx, pairs); err != nil {
		t.Fatalf("分片改写失败：%v", err)
	}
	if c := countRows(t, s, `SELECT COUNT(*) FROM probe_cache WHERE path LIKE '/vol1/new/%'`); c != n {
		t.Fatalf("应改写 %d 条，实际 %d", n, c)
	}
	if c := countRows(t, s, `SELECT COUNT(*) FROM probe_cache WHERE path LIKE '/vol1/old/%'`); c != 0 {
		t.Fatalf("旧路径应全部改写走，实际还剩 %d", c)
	}
	// 大小与状态跟着文件走，不能被清空
	var size int64
	if err := s.DB().QueryRowContext(ctx,
		`SELECT size FROM probe_cache WHERE path='/vol1/new/01234.mkv'`).Scan(&size); err != nil {
		t.Fatal(err)
	}
	if size != 1234 {
		t.Fatalf("探测结论应随路径保留，实际 size=%d", size)
	}
}

// TestQuarantineOrigIndexPlan 回归 M5：
// LatestTrashByOrig 按 orig_path 取最近一条，没有索引时 trim/transcode 替换路径
// 每文件一次全表扫。迁移里补 idx_quarantine_orig，计划必须命中它。
func TestQuarantineOrigIndexPlan(t *testing.T) {
	s := openHealthStore(t)
	rows, err := s.DB().Query(`EXPLAIN QUERY PLAN SELECT id,orig_path,trash_path,volume,size,COALESCE(hash,''),
		deleted_at,COALESCE(reason,'') FROM quarantine WHERE orig_path=? ORDER BY id DESC LIMIT 1`, "/vol1/a.mkv")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(plan, "\n")
	if !strings.Contains(joined, "idx_quarantine_orig") {
		t.Fatalf("LatestTrashByOrig 应命中 idx_quarantine_orig，实际计划：\n%s", joined)
	}
	if strings.Contains(joined, "SCAN quarantine") {
		t.Fatalf("仍在全表扫 quarantine，实际计划：\n%s", joined)
	}
}
