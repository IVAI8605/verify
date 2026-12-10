// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

import (
	"strings"
	"testing"

	"verify/internal/video"
)

// TestEncoderChain 回归 C74：候选链必须按探测到的显卡生成，NVIDIA 优先，
// 且永远以 libx265 收尾兜底。
func TestEncoderChain(t *testing.T) {
	cases := []struct {
		name  string
		kinds []string
		want  []string
	}{
		{"N卡机器", []string{video.KindNVIDIA}, []string{"hevc_nvenc", "libx265"}},
		{"核显机器", []string{video.KindIntel}, []string{"hevc_qsv", "hevc_vaapi", "libx265"}},
		{"A卡机器", []string{video.KindAMD}, []string{"hevc_vaapi", "libx265"}},
		{"双卡机器", []string{video.KindIntel, video.KindNVIDIA}, []string{"hevc_nvenc", "hevc_qsv", "hevc_vaapi", "libx265"}},
		{"无卡机器", nil, []string{"libx265"}},
		{"重复厂商标记", []string{video.KindIntel, video.KindIntel}, []string{"hevc_qsv", "hevc_vaapi", "libx265"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := encoderChain(c.kinds)
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Fatalf("期望 %v，实际 %v", c.want, got)
			}
		})
	}
}

// TestQualityParamsNVENC NVENC 必须用恒定质量（vbr + cq），不能退化成固定码率。
func TestQualityParamsNVENC(t *testing.T) {
	args := strings.Join(qualityParams("hevc_nvenc", "balanced"), " ")
	for _, want := range []string{"hevc_nvenc", "-rc vbr", "-cq 26", "-b:v 0"} {
		if !strings.Contains(args, want) {
			t.Fatalf("NVENC 参数缺少 %q：%s", want, args)
		}
	}
	// 软编分支不能被影响。
	if !strings.Contains(strings.Join(qualityParams("libx265", "balanced"), " "), "libx265") {
		t.Fatal("软编参数被改坏")
	}
}
