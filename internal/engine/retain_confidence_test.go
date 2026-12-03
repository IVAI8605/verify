// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件回归 v4.6.26（第十五轮审计，中危）：
// 置信分级此前判的是「第一名本身损坏」（条件正好反了）——损坏文件总分仍可能
// 最高（4K 损坏 vs 未分析的好文件），此时它被标成「建议保留」+ high 置信，
// 用户一点就把好的那份清掉、留下坏的。

import "testing"

// TestRetainSuggestBrokenTopNotHigh 第一名本身损坏：不能 high、不能「保留完好的那份」。
func TestRetainSuggestBrokenTopNotHigh(t *testing.T) {
	files := []RetainFile{
		{Path: "/vol1/a/4k.mkv", Name: "4k.mkv", Width: 3840, Height: 2160, BitRate: 50000000, Broken: true},
		{Path: "/vol1/b/good.mkv", Name: "good.mkv", Broken: false},
	}
	sug := RetainSuggest(files)
	if sug.Retain != "/vol1/a/4k.mkv" {
		t.Fatalf("总分最高的仍是损坏那份（4K 质量分高），实际 %s", sug.Retain)
	}
	if sug.Confidence == "high" {
		t.Fatalf("第一名本身损坏时不能给 high 置信：%+v", sug)
	}
	if sug.Reason == "候选中有损坏文件，保留完好的那份" {
		t.Fatalf("第一名就是坏的，不能写「保留完好的那份」：%q", sug.Reason)
	}
}

// TestRetainSuggestBrokenCandidateHigh 有损坏候选且第一名完好：才 high。
func TestRetainSuggestBrokenCandidateHigh(t *testing.T) {
	files := []RetainFile{
		{Path: "/vol1/b/good.mkv", Name: "good.mkv", Broken: false},
		{Path: "/vol1/a/bad.mkv", Name: "bad.mkv", Broken: true},
	}
	sug := RetainSuggest(files)
	if sug.Confidence != "high" {
		t.Fatalf("有损坏候选且第一名完好应为 high，实际 %q（%s）", sug.Confidence, sug.Reason)
	}
	if sug.Retain != "/vol1/b/good.mkv" {
		t.Fatalf("应保留完好的那份，实际 %s", sug.Retain)
	}
}
