// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 E8：模糊/语义分组缓存命中时直接返回共享切片。
//
// 上层（web 的 sortGroups、AttachFileTags）会原地排序、原地写 Tags，
// 于是两个并发请求既会互相看到对方写了一半的标签，也会让缓存本体被排序污染。
// 修法是命中分支返回深拷贝（copyGroups），与 VideoGroups/IntroGroups 同一口径。

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"verify/internal/store"
)

// seedFuzzyFiles 造两组「主名拼音键相同」的文件，供模糊/语义分组命中。
func seedFuzzyFiles(t *testing.T, st *store.Store, root string) {
	t.Helper()
	ctx := context.Background()
	// 主名相同的两份 → 模糊键一致，能进同一组。
	for _, n := range []string{"movie.mkv", "movie.mp4"} {
		p := filepath.Join(root, n)
		if err := os.WriteFile(p, []byte(n), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpsertOne(ctx, store.FileInfo{
			Path: p, Volume: root, Name: n, Size: int64(len(n)), Mtime: 1, Ext: filepath.Ext(n),
		}, 1); err != nil {
			t.Fatal(err)
		}
	}
}

// TestFuzzyGroupsCacheReturnsCopy 回归 E8（fuzzy）：
// 两个并发调用各自原地排序并写 Tags，不得触发 data race，也不得互相污染。
func TestFuzzyGroupsCacheReturnsCopy(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, st := newHealthTestEngine(t)
	ctx := context.Background()
	seedFuzzyFiles(t, st, root)

	// 先跑一次把结果写进缓存，再并发命中缓存分支。
	if _, err := e.FuzzyGroups(ctx, true); err != nil {
		t.Fatal(err)
	}

	const workers = 2
	var wg sync.WaitGroup
	results := make([][]store.Group, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			gs, err := e.FuzzyGroups(ctx, true)
			if err != nil {
				return
			}
			// 模拟 web 层：原地排序 + 原地写 Tags（正是污染共享切片的两处写法）。
			for gi := range gs {
				for fi := range gs[gi].Files {
					gs[gi].Files[fi].Tags = []store.TagValue{{Name: "w", Value: string(rune('0' + idx))}}
				}
			}
			results[idx] = gs
		}(i)
	}
	wg.Wait()

	// 每个调用方拿到的标签必须是自己的那份，不能被另一个 goroutine 改写。
	for i, gs := range results {
		for _, g := range gs {
			for _, f := range g.Files {
				if len(f.Tags) != 1 || f.Tags[0].Value != string(rune('0'+i)) {
					t.Fatalf("第 %d 个调用方的标签被其它调用污染：%+v", i, f.Tags)
				}
			}
		}
	}

	// 缓存本体也不能被上一次调用写进 Tags：再取一次应看不到任何标签。
	again, err := e.FuzzyGroups(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range again {
		for _, f := range g.Files {
			if len(f.Tags) != 0 {
				t.Fatalf("缓存本体被上层写脏了（Tags 应始终为空）：%+v", f.Tags)
			}
		}
	}
}

// TestSemanticGroupsCacheReturnsCopy 回归 E8（semantic）：同上。
func TestSemanticGroupsCacheReturnsCopy(t *testing.T) {
	root := t.TempDir()
	useScanRoot(t, root)
	e, st := newHealthTestEngine(t)
	ctx := context.Background()
	seedFuzzyFiles(t, st, root)

	if _, err := e.SemanticGroups(ctx); err != nil {
		t.Fatal(err)
	}

	const workers = 2
	var wg sync.WaitGroup
	results := make([][]store.Group, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			gs, err := e.SemanticGroups(ctx)
			if err != nil {
				return
			}
			for gi := range gs {
				for fi := range gs[gi].Files {
					gs[gi].Files[fi].Tags = []store.TagValue{{Name: "w", Value: string(rune('0' + idx))}}
				}
			}
			results[idx] = gs
		}(i)
	}
	wg.Wait()

	for i, gs := range results {
		for _, g := range gs {
			for _, f := range g.Files {
				if len(f.Tags) != 1 || f.Tags[0].Value != string(rune('0'+i)) {
					t.Fatalf("第 %d 个调用方的标签被其它调用污染：%+v", i, f.Tags)
				}
			}
		}
	}

	again, err := e.SemanticGroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range again {
		for _, f := range g.Files {
			if len(f.Tags) != 0 {
				t.Fatalf("缓存本体被上层写脏了（Tags 应始终为空）：%+v", f.Tags)
			}
		}
	}
}
