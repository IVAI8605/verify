// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package rules

import (
	"context"
	"strings"
	"testing"

	"verify/internal/config"
	"verify/internal/store"
)

func mkFile(path, name string, size int64, hash string, mtime int64) store.FileRow {
	ext := ""
	if i := len(name) - 1; i > 0 {
		for j := i; j >= 0; j-- {
			if name[j] == '.' {
				ext = name[j+1:]
				break
			}
		}
	}
	return store.FileRow{Path: path, Name: name, Size: size, Hash: hash, Mtime: mtime, Ext: ext, Volume: "/vol1", Inode: int64(len(path))}
}

func rulesOf(base string, attrs ...string) *config.SearchRules {
	return &config.SearchRules{Base: base, Attrs: attrs, NameSimilarPct: 90, FolderNameMode: "full", FolderNameDepth: 1}
}

func groupNames(groups []store.Group) map[string]int {
	out := map[string]int{}
	for _, g := range groups {
		for _, f := range g.Files {
			out[f.Name]++
		}
	}
	return out
}

// TestSizeOnly：忽略内容 + 相同文件大小，必须按大小成组，且同名不同大小不能合并。
func TestSizeOnly(t *testing.T) {
	files := []store.FileRow{
		mkFile("/vol1/a/one.bin", "one.bin", 100, "", 0),
		mkFile("/vol1/b/two.bin", "two.bin", 100, "", 0),
		mkFile("/vol1/c/three.bin", "three.bin", 200, "", 0),
	}
	groups, _ := Build(context.Background(), files, rulesOf(config.RuleBaseSize), []string{"/vol1"})
	if len(groups) != 1 || groups[0].Count != 2 {
		t.Fatalf("按大小应只成 1 组 2 个文件，实际 %+v", groups)
	}
	for _, f := range groups[0].Files {
		if f.Size != 100 {
			t.Fatalf("组内混入了不同大小的文件：%+v", f)
		}
	}
}

// TestNameAndSize：同名 + 同大小才算一组；同名不同大小要分开。
func TestNameAndSize(t *testing.T) {
	files := []store.FileRow{
		mkFile("/vol1/a/x.mkv", "x.mkv", 100, "", 0),
		mkFile("/vol1/b/x.mkv", "x.mkv", 100, "", 0),
		mkFile("/vol1/c/x.mkv", "x.mkv", 200, "", 0),
	}
	groups, _ := Build(context.Background(), files, rulesOf(config.RuleBaseAttributes, config.RuleAttrName, config.RuleAttrSize), []string{"/vol1"})
	if len(groups) != 1 || groups[0].Count != 2 {
		t.Fatalf("同名同大小应成 1 组 2 个，实际 %+v", groups)
	}
	names := groupNames(groups)
	if names["x.mkv"] != 2 {
		t.Fatalf("组内文件数不对：%+v", names)
	}
}

// TestContentAndExt：同内容但扩展名不同不能成组。
func TestContentAndExt(t *testing.T) {
	files := []store.FileRow{
		mkFile("/vol1/a/x.mkv", "x.mkv", 100, "h1", 0),
		mkFile("/vol1/b/y.mp4", "y.mp4", 100, "h1", 0),
		mkFile("/vol1/c/z.mkv", "z.mkv", 100, "h1", 0),
	}
	groups, _ := Build(context.Background(), files, rulesOf(config.RuleBaseContent, config.RuleAttrExt), []string{"/vol1"})
	if len(groups) != 1 || groups[0].Count != 2 {
		t.Fatalf("同 hash 同扩展名应成 1 组 2 个，实际 %+v", groups)
	}
	for _, f := range groups[0].Files {
		if f.Ext != "mkv" {
			t.Fatalf("扩展名条件没有生效：%+v", f)
		}
	}
}

// TestSizeTolerance：容差内的大小组可合并，但链式区间不能被吞成一组。
func TestSizeTolerance(t *testing.T) {
	files := []store.FileRow{
		mkFile("/vol1/a", "a", 100, "", 0),
		mkFile("/vol1/b", "b", 110, "", 0),
		mkFile("/vol1/c", "c", 1200, "", 0),
	}
	r := rulesOf(config.RuleBaseSize)
	r.SizeToleranceKB = 0 // 0 表示精确；100KB 容差下 100 与 110 才成组
	groups, _ := Build(context.Background(), files, r, []string{"/vol1"})
	if len(groups) != 0 {
		t.Fatalf("精确大小不应成组，实际 %+v", groups)
	}
	r.SizeToleranceKB = 1 // 1KB = 1024 字节
	groups, _ = Build(context.Background(), files, r, []string{"/vol1"})
	if len(groups) != 1 || groups[0].Count != 2 {
		t.Fatalf("1KB 容差下 100/110 应成 1 组，实际 %+v", groups)
	}
}

// TestIgnoreCopyNames：忽略“副本/xx(1)”文件名。
func TestIgnoreCopyNames(t *testing.T) {
	files := []store.FileRow{
		mkFile("/vol1/a/x.mkv", "x.mkv", 100, "h1", 0),
		mkFile("/vol1/b/x 副本.mkv", "x 副本.mkv", 100, "h1", 0),
	}
	r := rulesOf(config.RuleBaseContent)
	r.IgnoreCopyNames = true
	r.CopyPatterns = []string{"副本", "(1)"}
	groups, _ := Build(context.Background(), files, r, []string{"/vol1"})
	if len(groups) != 0 {
		t.Fatalf("带“副本”的文件应被忽略，实际 %+v", groups)
	}
}

// TestIgnoreSameFolder：整组同目录丢弃，跨目录保留。
func TestIgnoreSameFolder(t *testing.T) {
	same := []store.FileRow{
		mkFile("/vol1/a/x.bin", "x.bin", 100, "", 0),
		mkFile("/vol1/a/y.bin", "y.bin", 100, "", 0),
	}
	r := rulesOf(config.RuleBaseSize)
	r.IgnoreSameFolder = true
	if groups, _ := Build(context.Background(), same, r, []string{"/vol1"}); len(groups) != 0 {
		t.Fatalf("同目录组应被忽略，实际 %+v", groups)
	}
	cross := []store.FileRow{
		mkFile("/vol1/a/x.bin", "x.bin", 100, "", 0),
		mkFile("/vol1/b/y.bin", "y.bin", 100, "", 0),
	}
	if groups, _ := Build(context.Background(), cross, r, []string{"/vol1"}); len(groups) != 1 {
		t.Fatalf("跨目录组应保留，实际 %+v", groups)
	}
}

// TestFolderNameModes：完整名 / 顶部深度 / 搜索根三种口径。
func TestFolderNameModes(t *testing.T) {
	files := []store.FileRow{
		mkFile("/vol1/root/A/x/1.mkv", "1.mkv", 100, "", 0),
		mkFile("/vol1/root/A/y/1.mkv", "1.mkv", 100, "", 0),
	}
	r := rulesOf(config.RuleBaseAttributes, config.RuleAttrFolderName)
	r.FolderNameMode = "full"
	if groups, _ := Build(context.Background(), files, r, []string{"/vol1/root"}); len(groups) != 0 {
		t.Fatalf("完整文件夹名 x/y 不同不应成组，实际 %+v", groups)
	}
	r.FolderNameMode = "depth"
	r.FolderNameDepth = 1
	if groups, _ := Build(context.Background(), files, r, []string{"/vol1/root"}); len(groups) != 1 {
		t.Fatalf("第 1 层同为 A，应成组；实际 %+v", groups)
	}
}

// TestSimilarity：相似度百分比计算。
func TestSimilarity(t *testing.T) {
	if Similarity("abc", "abc") != 100 {
		t.Fatal("相同字符串相似度应为 100")
	}
	if got := Similarity("abcd", "abce"); got != 75 {
		t.Fatalf("abcd/abce 期望 75，实际 %d", got)
	}
}

// TestSplitBySimilarNameKeepsNumeric 回归 I6：开「相似文件名」后，主名不含字母的
// 纯数字文件（001.mkv）不能从结果里消失。2 个纯数字 + 2 个相似名同组，Files 总数应为 4。
func TestSplitBySimilarNameKeepsNumeric(t *testing.T) {
	g := store.Group{Key: "k", Kind: "name", Files: []store.FileRow{
		mkFile("/v/001.mkv", "001.mkv", 10, "", 0),
		mkFile("/v/002.mkv", "002.mkv", 10, "", 0),
		mkFile("/v/vacation2024.mp4", "vacation2024.mp4", 10, "", 0),
		mkFile("/v/vacation2025.mp4", "vacation2025.mp4", 10, "", 0),
	}}
	out := splitBySimilarName([]store.Group{g}, 90)
	total := 0
	for _, gr := range out {
		total += len(gr.Files)
	}
	if total != 4 {
		t.Fatalf("纯数字名不能丢失，Files 总数应为 4，实际 %d（组=%v）", total, out)
	}
}

// TestSplitBySimilarNamePerBucket 回归 Minor：clusters 必须建在每个桶内，
// 跨桶相似度高也不能把两个桶合并。两桶各 2 文件、跨桶相似度 95%，应输出 2 个簇。
func TestSplitBySimilarNamePerBucket(t *testing.T) {
	// 首字母不同 → 不同桶；只差 1 个字符 → 相似度 95%（20 字符取 19/20）。
	a1 := "a" + strings.Repeat("b", 19)
	a2 := "a" + strings.Repeat("b", 18) + "d"
	b1 := "c" + strings.Repeat("b", 19)
	b2 := "c" + strings.Repeat("b", 18) + "d"
	// 自检前提：跨桶相似度确实 >= 阈值，桶内也 >= 阈值。
	if Similarity(a1, b1) < 90 || Similarity(a1, a2) < 90 {
		t.Fatalf("测试构造的相似度不满足前提：ab=%d aa=%d", Similarity(a1, b1), Similarity(a1, a2))
	}
	g := store.Group{Key: "k", Kind: "name", Files: []store.FileRow{
		mkFile("/v/"+a1+".mp4", a1+".mp4", 10, "", 0),
		mkFile("/v/"+a2+".mp4", a2+".mp4", 10, "", 0),
		mkFile("/v/"+b1+".mp4", b1+".mp4", 10, "", 0),
		mkFile("/v/"+b2+".mp4", b2+".mp4", 10, "", 0),
	}}
	out := splitBySimilarName([]store.Group{g}, 90)
	if len(out) != 2 {
		t.Fatalf("分桶应输出 2 个独立簇，实际 %d 个：%v", len(out), out)
	}
	for _, gr := range out {
		if len(gr.Files) != 2 {
			t.Fatalf("每个桶应 2 个文件，实际 %d：%v", len(gr.Files), gr.Files)
		}
	}
}

// TestSplitBySimilarNameDropsSingleNumeric 回归 Minor M1：
// 纯数字/符号名的兜底组只有 1 个成员时是「单文件假重复组」——组里只有 1 个文件
// 根本谈不上重复，与相似簇「len(c)<2 就跳过」的口径必须一致。
// 旧实现只判 len(numeric) > 0，单个数字文件也会被兜底成一个独立组。
func TestSplitBySimilarNameDropsSingleNumeric(t *testing.T) {
	g := store.Group{Key: "k", Kind: "name", Files: []store.FileRow{
		mkFile("/v/001.mkv", "001.mkv", 10, "", 0),
		mkFile("/v/vacation2024.mp4", "vacation2024.mp4", 10, "", 0),
	}}
	out := splitBySimilarName([]store.Group{g}, 90)
	for _, gr := range out {
		if len(gr.Files) < 2 {
			t.Fatalf("不应产出单文件假重复组，实际组内只有 %d 个文件：%v", len(gr.Files), gr.Files)
		}
	}
}
