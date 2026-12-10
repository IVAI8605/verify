// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package video

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// TestExtractAudioRejectsPartialOnKill 回归 I3：ffmpeg 失败但 stdout 有部分字节时，
// 旧实现直接拿残缺 PCM 当成功返回去生成指纹。修复后必须返回错误、不返回样本。
func TestExtractAudioRejectsPartialOnKill(t *testing.T) {
	r := &Runner{FFmpeg: "ffmpeg", run: func(_ context.Context, _ ...string) ([]byte, []byte, error) {
		// 2 字节残缺 PCM + 被 kill 的错误，模拟 120s 超时/取消时 ffmpeg 被杀的现场
		return []byte{0x12, 0x34}, nil, errors.New("signal: killed")
	}}
	samples, err := r.ExtractAudio(context.Background(), "/v/a.mp4", 0, 5)
	if err == nil {
		t.Fatalf("ffmpeg 被杀时应返回错误，不能把残缺 PCM 当成功: %v", samples)
	}
	if samples != nil {
		t.Fatalf("失败时不应返回样本，实际 %v", samples)
	}
}

// TestExtractAudioCancel 验证 ctx 取消时即使 ffmpeg 报错也走取消分支、不带数据。
func TestExtractAudioCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := &Runner{FFmpeg: "ffmpeg", run: func(c context.Context, _ ...string) ([]byte, []byte, error) {
		return []byte{0x01, 0x02}, nil, c.Err()
	}}
	samples, err := r.ExtractAudio(ctx, "/v/a.mp4", 0, 5)
	if err == nil || samples != nil {
		t.Fatalf("取消时应返回错误且无样本，实际 samples=%v err=%v", samples, err)
	}
}

// TestDetectHWTimeoutOnHang 回归 I5：ffmpeg 卡死时 DetectHW 必须在 5 秒内返回，
// 不能永久阻塞扫描 goroutine。用 sleep 100 的假脚本 + 伪造渲染节点触发探测。
func TestDetectHWTimeoutOnHang(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("依赖 sh 脚本")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "slow-ffmpeg.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 100\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	node := filepath.Join(dir, "renderD128")
	if err := os.WriteFile(node, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// v4.9.0：探测先读厂商再实跑；临时目录没有 sysfs，注入 Intel 让探测真走到 ffmpeg。
	r := &Runner{FFmpeg: script, renderNodes: []string{node},
		vendorOf: func(string) (uint16, bool) { return vendorIntel, true }}

	start := time.Now()
	r.DetectHW()
	elapsed := time.Since(start)
	if r.HWMode != "" {
		t.Fatalf("假脚本不应探测出硬件解码，实际 %q", r.HWMode)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("DetectHW 应在 5 秒内返回，实际耗时 %v", elapsed)
	}
}

// TestTruncateUTF8 回归 Minor：按字节截断会劈开汉字产生非法 UTF-8，改 []rune 后必须合法。
func TestTruncateUTF8(t *testing.T) {
	s := strings.Repeat("中", 200) // 600 字节中文串
	got := truncate(s, 160)
	if !utf8.ValidString(got) {
		t.Fatalf("截断后应是合法 UTF-8（按字节切会劈开汉字）")
	}
	if n := len([]rune(got)); n != 160 {
		t.Fatalf("应截到 160 个字符，实际 %d", n)
	}
}

// TestCropDetectSurfacesCorruptError 回归 Minor：cropdetect 三点全失败时要用 %w 包住
// 底层错误，文案含中文原因（stderr 含 Invalid data found → 文件损坏或格式不支持）。
func TestCropDetectSurfacesCorruptError(t *testing.T) {
	r := &Runner{FFmpeg: "ffmpeg", run: func(_ context.Context, _ ...string) ([]byte, []byte, error) {
		return nil, []byte("[mov,mp4] Invalid data found when processing input"), errors.New("exit status 1")
	}}
	_, err := r.CropDetect(context.Background(), "/v/a.mp4", 100)
	if err == nil {
		t.Fatal("三点全失败应返回错误")
	}
	if !strings.Contains(err.Error(), "文件损坏或格式不支持") {
		t.Fatalf("错误应含中文原因「文件损坏或格式不支持」，实际: %v", err)
	}
}
