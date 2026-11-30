// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package store

// 本文件是第二轮修 bug（store 层）回归共用的失败注入工具。

import "testing"

// failOn 让指定表上的指定操作一律 ABORT（BEFORE 触发器）。
// 用 SQLite 触发器注入失败，不往生产代码里留测试钩子，失败点就是真实的 SQL 错误出口，
// 与 engine 侧 dir_move_failure_test 同一手法。
func failOn(t *testing.T, s *Store, name, event, table, when string) {
	t.Helper()
	ddl := `CREATE TRIGGER ` + name + ` BEFORE ` + event + ` ON ` + table
	if when != "" {
		ddl += ` WHEN ` + when
	}
	ddl += ` BEGIN SELECT RAISE(ABORT, 'injected failure'); END;`
	if _, err := s.DB().Exec(ddl); err != nil {
		t.Fatalf("注入失败（%s）：%v", name, err)
	}
}
