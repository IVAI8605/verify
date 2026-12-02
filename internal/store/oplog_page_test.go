// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"testing"

	"verify/internal/oplog"
)

// TestListOpsPageSizeClamp 回归 v4.6.13：契约口径是「超上界自动钳到 200」，
// 旧实现静默回落 50，调用方拿到 50 条会以为分页正常。
func TestListOpsPageSizeClamp(t *testing.T) {
	s := openHealthStore(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		e := oplog.New("trash_delete")
		e.Summary = "测试"
		e.TargetCount = 1
		if err := s.InsertOp(ctx, e, oplog.DefaultDetailLimit); err != nil {
			t.Fatal(err)
		}
	}
	for _, ps := range []int{0, 201, 500} {
		rows, total, err := s.ListOps(ctx, OpQuery{Page: 1, PageSize: ps})
		if err != nil {
			t.Fatalf("page_size=%d 不应报错：%v", ps, err)
		}
		if total != 3 {
			t.Fatalf("total 应为 3，实际 %d", total)
		}
		if len(rows) != 3 {
			t.Fatalf("page_size=%d 钳到 200 后应返回全部 3 条，实际 %d", ps, len(rows))
		}
	}
}
