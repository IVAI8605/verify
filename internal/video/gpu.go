// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package video

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"verify/internal/applog"
)

// 硬件解码后端名。与 ffmpeg 的 -hwaccel / -init_hw_device 取值一一对应。
const (
	BackendNone  = ""
	BackendCUDA  = "cuda"  // NVIDIA（NVDEC）
	BackendQSV   = "qsv"   // Intel 核显
	BackendVAAPI = "vaapi" // Intel 老世代 / AMD
)

// GPU 厂商（取自 /sys/class/drm/<node>/device/vendor）。
const (
	KindNVIDIA = "nvidia"
	KindIntel  = "intel"
	KindAMD    = "amd"
)

// 已知厂商 PCI vendor ID。
const (
	vendorNVIDIA = 0x10de
	vendorIntel  = 0x8086
	vendorAMD    = 0x1002
	vendorASPEED = 0x1a03
)

// GPUDevice 是一块渲染节点的探测结果。
//
// v4.9.0（C74）：旧实现只看「render 节点存在」+「ffmpeg -hwaccels 里有没有 qsv」。
// 后者是编译期能力清单，飞牛通版 ffmpeg 在任何机器上都会列出 qsv，于是 N 卡/AMD
// 机器上也被判成「有核显」——每抽一帧先失败一次再回退软解。现在改为读设备
// vendor 判断厂商，再对该节点实跑一次设备初始化，跑通才算可用。
type GPUDevice struct {
	Node    string `json:"node"`
	Vendor  uint16 `json:"vendor"`
	Kind    string `json:"kind"`
	Decoder string `json:"decoder"`
	Note    string `json:"note,omitempty"`
}

// kindOfVendor 把 PCI vendor ID 映射成厂商名；未知或不做编解码的设备（如 ASPEED
// 管理芯片）返回空串，调用方直接跳过。
func kindOfVendor(v uint16) string {
	switch v {
	case vendorNVIDIA:
		return KindNVIDIA
	case vendorIntel:
		return KindIntel
	case vendorAMD:
		return KindAMD
	default:
		return ""
	}
}

// gpuPriority 是选中顺序：NVIDIA 的 NVDEC 并发与环境适配最好，其次是 Intel 核显，
// 最后是 AMD。同一厂商有多块卡时按节点名（renderD128 < renderD129）取第一个。
func gpuPriority(kind string) int {
	switch kind {
	case KindNVIDIA:
		return 0
	case KindIntel:
		return 1
	case KindAMD:
		return 2
	default:
		return 9
	}
}

// vendorOf 读 sysfs 里的厂商 ID。读不到返回 0（当作未知设备跳过）。
// 抽成字段是为了测试可注入——单测没有真实 /sys/class/drm。
func defaultVendorOf(node string) (uint16, bool) {
	b, err := os.ReadFile(filepath.Join("/sys/class/drm", filepath.Base(node), "device", "vendor")) // #nosec G304 -- 固定内核接口路径
	if err != nil {
		return 0, false
	}
	var v uint16
	if _, err := fmt.Sscanf(strings.TrimSpace(string(b)), "0x%x", &v); err != nil {
		return 0, false
	}
	return v, true
}

// enumerateRenderNodes 列出所有渲染节点。用 glob 而不是写死 renderD128/129：
// 双 GPU 机器上节点号由内核按注册顺序分配，第三块卡可能是 renderD130。
func enumerateRenderNodes() []string {
	nodes, err := filepath.Glob("/dev/dri/renderD*")
	if err != nil {
		return nil
	}
	sort.Strings(nodes)
	return nodes
}

// probeDecodeBackend 对一块卡实跑一次设备初始化，跑通才返回后端名。
//
// 判据是 -init_hw_device 的退出码，而不是 -hwaccels 的输出：后者只说明这份 ffmpeg
// 编译时带了哪些加速器。实测（ffmpeg 8.1.1 / P630 机器）：qsv 与 vaapi 初始化返回 0，
// 无 N 卡时 cuda 返回 255 并报 "Cannot load libcuda.so.1"。
func (r *Runner) probeDecodeBackend(ctx context.Context, dev GPUDevice) (string, string) {
	run := r.runProbe
	if run == nil {
		run = r.probeExec
	}
	init := func(args ...string) error {
		base := []string{"-v", "error"}
		base = append(base, args...)
		base = append(base, "-f", "lavfi", "-i", "testsrc=d=0.1:s=64x64:r=5",
			"-frames:v", "1", "-f", "null", "-")
		out, err := run(ctx, base...)
		if err != nil && len(out) > 0 {
			// 把 ffmpeg 的原始原因带回给日志，否则只剩「设备不可用」没法排查。
			return fmt.Errorf("%w（%s）", err, truncate(strings.TrimSpace(string(out)), 120))
		}
		return err
	}
	switch dev.Kind {
	case KindNVIDIA:
		// 不做 /dev/nvidia* 存在性前置判断：节点命名随驱动版本变化，直接让 ffmpeg
		// 初始化，失败时 stderr 里会明确写「Cannot load libcuda.so.1」（驱动没装）。
		if err := init("-init_hw_device", "cuda=hw"); err != nil {
			return "", "CUDA/NVDEC 不可用：" + err.Error()
		}
		return BackendCUDA, ""
	case KindIntel:
		if err := init("-init_hw_device", "qsv=hw"); err == nil {
			return BackendQSV, ""
		} else {
			// Gen12 之前核显走 oneVPL 会报 unsupported，回退 VAAPI 原生通道。
			if err2 := init("-init_hw_device", "vaapi=hw:"+dev.Node); err2 != nil {
				return "", "QSV 与 VAAPI 均不可用：" + err.Error()
			}
			return BackendVAAPI, ""
		}
	case KindAMD:
		if err := init("-init_hw_device", "vaapi=hw:"+dev.Node); err != nil {
			return "", "VAAPI 初始化失败：" + err.Error()
		}
		return BackendVAAPI, ""
	}
	return "", "未知厂商"
}

// probeExec 执行一次探测命令，stdout/stderr 都落到临时文件。
//
// 为什么不用管道（r.runFFmpeg）：os/exec 用管道时会另起 goroutine 拷贝，Wait 必须
// 等它结束；ffmpeg 若被包装脚本拉起子进程并持有写端，即使主进程被 ctx 杀掉，
// Wait 仍会阻塞满子进程的生命周期，超时形同虚设（v4.6.x 已在 -hwaccels 探测上踩过）。
// 真实文件描述符交给子进程就没有拷贝 goroutine，Kill 后 Wait 立即返回。
func (r *Runner) probeExec(ctx context.Context, args ...string) ([]byte, error) {
	f, err := os.CreateTemp("", "verify-hwprobe-*")
	if err != nil {
		return nil, err
	}
	name := f.Name()
	defer func() { _ = os.Remove(name) }()
	cmd := exec.CommandContext(ctx, r.FFmpeg, args...) // #nosec G204 -- 可执行文件为探测到的 ffmpeg 绝对路径，参数为常量与设备节点
	cmd.Stdout = f
	cmd.Stderr = f
	runErr := cmd.Run()
	if cerr := f.Close(); cerr != nil && runErr == nil {
		runErr = cerr
	}
	b, rerr := os.ReadFile(name) // #nosec G304 -- 自己刚创建的临时文件
	if rerr != nil {
		return nil, runErr
	}
	return b, runErr
}

// detectHW 的探测主流程（由 detectHW 持锁调用）。
//
// 结果约定：
//   - RenderNode / GPUBackend / GPUKind 是最终选中的那一块；
//   - GPUDevices 是全部探到的设备（含不可用的，带 Note 说明原因），供状态页展示；
//   - HWMode 保留旧语义（仅当后端是 qsv 时为 "qsv"），让调用方平滑过渡。
func (r *Runner) detectGPU(ctx context.Context) {
	r.HWMode = ""
	r.RenderNode = ""
	r.GPUBackend = ""
	r.GPUKind = ""
	r.GPUNote = ""
	r.GPUDevices = nil

	nodes := r.renderNodes
	if len(nodes) == 0 {
		nodes = enumerateRenderNodes()
	}
	if r.FFmpeg == "" || len(nodes) == 0 {
		if len(nodes) == 0 {
			r.GPUNote = "没有 /dev/dri/renderD* 渲染节点"
		}
		return
	}

	vendorOf := r.vendorOf
	if vendorOf == nil {
		vendorOf = defaultVendorOf
	}
	best := -1
	for _, n := range nodes {
		st, err := os.Stat(n)
		if err != nil || st.IsDir() {
			continue
		}
		dev := GPUDevice{Node: n}
		if v, ok := vendorOf(n); ok {
			dev.Vendor = v
		}
		dev.Kind = kindOfVendor(dev.Vendor)
		if dev.Kind == "" {
			// ASPEED 之类的 BMC 显示芯片：只做基础显示，不参与编解码，跳过且不报错。
			continue
		}
		dev.Decoder, dev.Note = r.probeDecodeBackend(ctx, dev)
		r.GPUDevices = append(r.GPUDevices, dev)
		if dev.Decoder == "" {
			continue
		}
		if best < 0 || gpuPriority(dev.Kind) < gpuPriority(r.GPUDevices[best].Kind) {
			best = len(r.GPUDevices) - 1
		}
	}
	if best < 0 {
		if len(r.GPUDevices) > 0 {
			r.GPUNote = r.GPUDevices[0].Note
		} else {
			r.GPUNote = "未识别到可用的显卡（没有 NVIDIA/Intel/AMD 渲染节点）"
		}
		applog.Info("未启用硬件解码：%s", r.GPUNote)
		return
	}
	sel := r.GPUDevices[best]
	r.RenderNode = sel.Node
	r.GPUBackend = sel.Decoder
	r.GPUKind = sel.Kind
	if sel.Decoder == BackendQSV {
		r.HWMode = "qsv"
	}
	applog.Info("硬件解码可用：%s %s（%s）", sel.Kind, sel.Decoder, sel.Node)
}

// hwDecodeArgs 按后端生成抽帧的硬解参数与滤镜前缀。
// vaapi 需要 -vaapi_device 绑到具体节点；cuda 需要显式 hwaccel_output_format，
// 否则 ffmpeg 会把帧下载回内存，后面的 hwdownload 过滤链就对不上。
func hwDecodeArgs(backend, node, vf string) ([]string, string) {
	switch backend {
	case BackendCUDA:
		return []string{"-hwaccel", "cuda", "-hwaccel_output_format", "cuda"},
			"hwdownload,format=nv12," + vf
	case BackendVAAPI:
		return []string{"-vaapi_device", node, "-hwaccel", "vaapi", "-hwaccel_output_format", "vaapi"},
			"hwdownload,format=nv12," + vf
	case BackendQSV:
		return []string{"-hwaccel", "qsv"}, "hwdownload,format=nv12," + vf
	}
	return nil, vf
}

// BackendName 把后端标识翻成给人看的中文名（日志与状态页共用）。
func BackendName(backend string) string {
	switch backend {
	case BackendCUDA:
		return "NVIDIA NVDEC"
	case BackendQSV:
		return "Intel QSV"
	case BackendVAAPI:
		return "VAAPI"
	}
	return "软件"
}
