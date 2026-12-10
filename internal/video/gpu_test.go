// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package video

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeNode 造一个假的渲染节点文件（探测只 Stat 它，不 open）。
func fakeNode(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestDetectPicksBackendPerVendor 回归 C74：需要按设备厂商配后端。
// NVIDIA 节点 → cuda，Intel 节点 → qsv，AMD 节点 → vaapi。
func TestDetectPicksBackendPerVendor(t *testing.T) {
	cases := []struct {
		name    string
		vendor  uint16
		backend string
		kind    string
	}{
		{"NVIDIA", vendorNVIDIA, BackendCUDA, KindNVIDIA},
		{"Intel", vendorIntel, BackendQSV, KindIntel},
		{"AMD", vendorAMD, BackendVAAPI, KindAMD},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			node := fakeNode(t, dir, "renderD128")
			r := &Runner{FFmpeg: "ffmpeg", renderNodes: []string{node},
				vendorOf: func(string) (uint16, bool) { return c.vendor, true },
				runProbe: func(context.Context, ...string) ([]byte, error) { return nil, nil },
			}
			r.DetectHW()
			if r.GPUBackend != c.backend || r.GPUKind != c.kind {
				t.Fatalf("期望 %s/%s，实际 %q/%q（note=%s）", c.kind, c.backend, r.GPUKind, r.GPUBackend, r.GPUNote)
			}
			if r.RenderNode != node {
				t.Fatalf("选中的节点应为 %s，实际 %s", node, r.RenderNode)
			}
			// HWMode 只为兼容旧调用方保留，非 qsv 后端必须为空。
			wantHW := ""
			if c.backend == BackendQSV {
				wantHW = "qsv"
			}
			if r.HWMode != wantHW {
				t.Fatalf("HWMode 期望 %q，实际 %q", wantHW, r.HWMode)
			}
		})
	}
}

// TestDetectNoCrossVendorMismatch 回归 C74 核心：N 卡初始化失败时不能拿它的节点去试
// qsv，必须回落到真正可用的 Intel 设备上。
func TestDetectNoCrossVendorMismatch(t *testing.T) {
	dir := t.TempDir()
	nNode := fakeNode(t, dir, "renderD128") // N 卡在 128
	iNode := fakeNode(t, dir, "renderD129") // 核显在 129
	vendors := map[string]uint16{nNode: vendorNVIDIA, iNode: vendorIntel}
	var tried []string
	r := &Runner{FFmpeg: "ffmpeg", renderNodes: []string{nNode, iNode},
		vendorOf: func(n string) (uint16, bool) { return vendors[n], true },
		runProbe: func(_ context.Context, args ...string) ([]byte, error) {
			joined := strings.Join(args, " ")
			tried = append(tried, joined)
			if strings.Contains(joined, "cuda=hw") {
				return []byte("Cannot load libcuda.so.1"), errors.New("exit status 1")
			}
			return nil, nil
		},
	}
	r.DetectHW()
	if r.GPUBackend != BackendQSV || r.GPUKind != KindIntel {
		t.Fatalf("应回落到 Intel QSV，实际 %q/%q", r.GPUKind, r.GPUBackend)
	}
	if r.RenderNode != iNode {
		t.Fatalf("应选中核显节点 %s，实际 %s", iNode, r.RenderNode)
	}
	// 关键断言：N 卡节点只被试过 cuda，绝不能被拿去试 qsv。
	for _, a := range tried {
		if strings.Contains(a, "qsv=hw") && strings.Contains(a, nNode) {
			t.Fatalf("拿 N 卡节点去试 qsv 了：%s", a)
		}
	}
	if len(r.GPUDevices) != 2 {
		t.Fatalf("应记录两块设备，实际 %d", len(r.GPUDevices))
	}
	if r.GPUDevices[0].Note == "" {
		t.Fatal("N 卡不可用时应在 Note 里留下原因")
	}
}

// TestDetectSkipsUnknownVendor 管理芯片（ASPEED 0x1a03）只做显示，不该参与编解码。
func TestDetectSkipsUnknownVendor(t *testing.T) {
	dir := t.TempDir()
	node := fakeNode(t, dir, "renderD128")
	r := &Runner{FFmpeg: "ffmpeg", renderNodes: []string{node},
		vendorOf: func(string) (uint16, bool) { return vendorASPEED, true },
		runProbe: func(context.Context, ...string) ([]byte, error) { return nil, nil },
	}
	r.DetectHW()
	if r.GPUBackend != "" {
		t.Fatalf("管理芯片不该被当成解码设备，实际 %q", r.GPUBackend)
	}
	if r.GPUNote == "" {
		t.Fatal("应有不可用原因")
	}
}

// TestDetectNoNodes 无渲染节点时保持软解，且给出原因。
func TestDetectNoNodes(t *testing.T) {
	r := &Runner{FFmpeg: "ffmpeg", renderNodes: []string{filepath.Join(t.TempDir(), "nope")}}
	r.DetectHW()
	if r.GPUBackend != "" || r.HWMode != "" {
		t.Fatalf("无节点时不应有后端，实际 %q/%q", r.GPUBackend, r.HWMode)
	}
	if r.GPUNote == "" {
		t.Fatal("无节点时应记录原因")
	}
}

// TestDetectNoFFmpeg 没 ffmpeg 时不应崩，也不该有后端。
func TestDetectNoFFmpeg(t *testing.T) {
	dir := t.TempDir()
	node := fakeNode(t, dir, "renderD128")
	r := &Runner{renderNodes: []string{node},
		vendorOf: func(string) (uint16, bool) { return vendorIntel, true }}
	r.DetectHW()
	if r.GPUBackend != "" {
		t.Fatalf("没有 ffmpeg 时不该有后端，实际 %q", r.GPUBackend)
	}
}

// TestHWDecodeArgs 各后端的参数与滤镜前缀。
func TestHWDecodeArgs(t *testing.T) {
	node := "/dev/dri/renderD129"
	cases := map[string]struct {
		args   []string
		filter string
	}{
		BackendCUDA:  {[]string{"-hwaccel", "cuda", "-hwaccel_output_format", "cuda"}, "hwdownload,format=nv12,scale=9:8"},
		BackendQSV:   {[]string{"-hwaccel", "qsv"}, "hwdownload,format=nv12,scale=9:8"},
		BackendVAAPI: {[]string{"-vaapi_device", node, "-hwaccel", "vaapi", "-hwaccel_output_format", "vaapi"}, "hwdownload,format=nv12,scale=9:8"},
	}
	for backend, want := range cases {
		args, filter := hwDecodeArgs(backend, node, "scale=9:8")
		if strings.Join(args, " ") != strings.Join(want.args, " ") {
			t.Fatalf("%s 参数不符：%v", backend, args)
		}
		if filter != want.filter {
			t.Fatalf("%s 滤镜不符：%s", backend, filter)
		}
	}
	// 空后端：不加任何硬解参数，滤镜原样返回。
	if args, filter := hwDecodeArgs("", node, "scale=9:8"); len(args) != 0 || filter != "scale=9:8" {
		t.Fatalf("空后端不该产生参数，实际 %v / %s", args, filter)
	}
}

// TestKindOfVendor 厂商映射。
func TestKindOfVendor(t *testing.T) {
	cases := map[uint16]string{
		vendorNVIDIA: KindNVIDIA,
		vendorIntel:  KindIntel,
		vendorAMD:    KindAMD,
		vendorASPEED: "",
		0xffff:       "",
	}
	for v, want := range cases {
		if got := kindOfVendor(v); got != want {
			t.Fatalf("0x%04x 期望 %q，实际 %q", v, want, got)
		}
	}
}

// TestBackendName 日志文案。
func TestBackendName(t *testing.T) {
	if BackendName(BackendCUDA) != "NVIDIA NVDEC" || BackendName(BackendQSV) != "Intel QSV" ||
		BackendName(BackendVAAPI) != "VAAPI" || BackendName("") != "软件" {
		t.Fatal("后端中文名不符")
	}
}
