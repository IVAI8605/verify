// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"verify/internal/applog"
	"verify/internal/health"
	"verify/internal/store"
	"verify/internal/taskguard"
	"verify/internal/video"
)

// 批量转码 H.265 MP4（v1.17 引入 17.3-17.5）。
//
// 编码器（决策 C6）：启动任务时探测 hevc_qsv（root 上下文试跑），失败回退 libx265，
// 再失败报错。画质三档：高保真 CRF20/slow、均衡 CRF24/medium（默认）、省空间 CRF28/fast；
// 硬编用 -global_quality 20/26/28。音轨全部转 AAC 128k（决策 C3 不丢轨）；
// 文本字幕 mov_text 内封（决策 C4），图形字幕自动丢弃并注明；-movflags +faststart。

// TranscodeTask 是队列中的一个转码任务（内存态，替换完成即终态）。
type TranscodeTask struct {
	ID   int64  `json:"id"`
	Path string `json:"path"`
	Name string `json:"name"`
	// Status 取值：waiting|running|done|failed|cancelled|skipped。
	// skipped（E7b）表示编码成功但按策略跳过了替换（如硬链接未放行），
	// 既不是失败也不是完成，界面需单独给标签。
	Status   string  `json:"status"`
	Progress float64 `json:"progress"` // 0-100（解析 stderr time=）
	Output   string  `json:"output,omitempty"`
	Error    string  `json:"error,omitempty"`
	Replaced bool    `json:"replaced"`
	// v3.23.0：非 .mp4 源扩展名与容器不符。最终文件落在 <主名>.mp4，
	// FinalPath 告诉界面实际路径，RenamedExt 让文案明确「已转为 .mp4」。
	FinalPath  string `json:"final_path,omitempty"`
	RenamedExt bool   `json:"renamed_ext"`
	// AllowHardlink 是入队时快照的硬链接放行决定（v4.6.0）。替换原文件时
	// 传给 trashFilesLocked，避免放行过的硬链接转码在替换阶段被误判失败。不对外暴露。
	AllowHardlink bool `json:"-"`
}

// TranscodeQueueResult 是转码入队结果（v4.6.0）。
// Queued 是本次调用实际入队的任务数（E7c：不再混入历史已完成任务）；
// Skipped 是硬链接等按策略跳过、未入队的条目，格式「路径：原因」。
type TranscodeQueueResult struct {
	Queued  int      `json:"queued"`
	Skipped []string `json:"skipped,omitempty"`
}

// TranscodeQueue 是进程内转码队列（设计文档 17.5.3：不持久化，重启未完成任务自然消失）。
type TranscodeQueue struct {
	mu      sync.Mutex
	tasks   []*TranscodeTask
	running bool
	cancel  context.CancelFunc
	encoder string // 探测缓存：hevc_qsv|libx265|未探测为空
	nextID  int64
	// cancelOne 保存正在运行任务的单独取消函数（v3.10.8 新增）：
	// 以前只有整批 cancel，用户想放弃一条慢任务只能把整队停掉。
	cancelOne map[int64]context.CancelFunc
}

// encoderChain 按探测到的显卡厂商生成编码器候选顺序（去重）。
// v4.9.0：有 NVIDIA 先试 NVENC；Intel 试 QSV；任一 VAAPI 设备（Intel 老世代 / AMD）
// 试 hevc_vaapi；最后 libx265 软编兜底。纯函数，便于单测断言顺序。
func encoderChain(kinds []string) []string {
	has := func(k string) bool {
		for _, x := range kinds {
			if x == k {
				return true
			}
		}
		return false
	}
	chain := make([]string, 0, 4)
	seen := map[string]bool{}
	add := func(e string) {
		if !seen[e] {
			seen[e] = true
			chain = append(chain, e)
		}
	}
	if has(video.KindNVIDIA) {
		add("hevc_nvenc")
	}
	if has(video.KindIntel) {
		add("hevc_qsv")
	}
	if has(video.KindIntel) || has(video.KindAMD) {
		add("hevc_vaapi")
	}
	add("libx265")
	return chain
}

// TranscodeEncoder 探测可用编码器（C1/C6）。
//
// v4.9.0（C74）：候选链改为按实际探测到的显卡生成。旧实现写死
// 「qsv → qsv/i965 → vaapi → libx265」，N 卡机器上前三级全部试跑失败，
// 白白多花几秒才落到软编，而且完全没有 NVENC 路径。
func (e *Engine) TranscodeEncoder() string {
	// v4.9.17：探测要跑 ffmpeg（最长 45 秒），**绝不能持着 tq.mu 做**。
	// 旧实现用 defer 解锁把整段探测关在锁里：探测期间转码进度不更新、队列查不动、
	// 页面像卡死（进度写入在 transcode.go 的 worker 里也要这把锁）。
	// 改法：先查缓存 → 锁外探测 → 回填（并发时先到先得，后到的复用已有结果）。
	e.tq.mu.Lock()
	if e.tq.encoder != "" {
		cached := e.tq.encoder
		e.tq.mu.Unlock()
		return cached
	}
	e.tq.mu.Unlock()

	probed := e.probeTranscodeEncoder()

	e.tq.mu.Lock()
	if e.tq.encoder == "" {
		e.tq.encoder = probed
	}
	out := e.tq.encoder
	e.tq.mu.Unlock()
	return out
}

// probeTranscodeEncoder 逐级试跑探测可用编码器。**调用方不得持有 tq.mu**。
// 结果只回给调用方，写缓存由 TranscodeEncoder 在锁内做（先到先得）。
func (e *Engine) probeTranscodeEncoder() string {
	if !e.RunnerAvailable() {
		return "none"
	}
	snap := e.RunnerSnapshot()
	kinds := make([]string, 0, len(snap.GPUDevices))
	for _, d := range snap.GPUDevices {
		kinds = append(kinds, d.Kind)
	}
	chain := encoderChain(kinds)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	tmp := filepath.Join(e.cfg.Get().DataDir, "cache", "qsv_probe.mp4")
	_ = os.MkdirAll(filepath.Dir(tmp), 0o750)
	defer func() { _ = os.Remove(tmp) }()

	lavfi := []string{"-v", "error", "-nostdin", "-f", "lavfi", "-i", "testsrc=duration=1:size=640x360:rate=15"}
	try := func(label string, env []string, args []string) bool {
		cmd := exec.CommandContext(ctx, snap.FFmpeg, args...) // #nosec G204 -- 可执行文件为探测到的 ffmpeg，参数为常量与受管路径
		if len(env) > 0 {
			cmd.Env = append(os.Environ(), env...)
		}
		var eb bytes.Buffer
		cmd.Stderr = &eb
		if err := cmd.Run(); err != nil {
			applog.Info("%s 试跑失败：%v，stderr: %s", label, err, eb.String())
			return false
		}
		return true
	}
	probe := func(enc string) bool {
		switch enc {
		case "hevc_nvenc":
			// -rc vbr + -cq：NVENC 的恒定质量模式，-b:v 0 让码率不封顶。
			args := append(append([]string{}, lavfi...),
				"-c:v", "hevc_nvenc", "-preset", "p4", "-rc", "vbr", "-cq", "26", "-b:v", "0", "-y", tmp)
			return try("hevc_nvenc", nil, args)
		case "hevc_qsv":
			// fnOS ffmpeg 走 oneVPL(libmfx-gen)，仅支持 Gen12+；老世代要靠 i965 驱动再试。
			args := append(append([]string{}, lavfi...), "-c:v", "hevc_qsv", "-global_quality", "26", "-y", tmp)
			if try("hevc_qsv(默认iHD)", nil, args) {
				return true
			}
			return try("hevc_qsv(i965)", []string{"LIBVA_DRIVER_NAME=i965"}, args)
		case "hevc_vaapi":
			node := snap.RenderNode
			if node == "" {
				node = "/dev/dri/renderD128"
			}
			args := append([]string{"-v", "error", "-nostdin", "-vaapi_device", node,
				"-f", "lavfi", "-i", "testsrc=duration=1:size=640x360:rate=15"},
				"-vf", "format=nv12,hwupload", "-c:v", "hevc_vaapi", "-qp", "26", "-y", tmp)
			return try("hevc_vaapi", nil, args)
		case "libx265":
			args := []string{"-v", "error", "-nostdin", "-f", "lavfi", "-i", "testsrc=duration=1:size=320x240:rate=15",
				"-c:v", "libx265", "-crf", "28", "-preset", "ultrafast", "-y", tmp}
			return try("libx265", nil, args)
		}
		return false
	}
	for _, enc := range chain {
		if probe(enc) {
			applog.Info("转码编码器探测：%s", enc)
			return enc
		}
	}
	applog.Info("转码编码器探测：none（没有可用编码器，回退软编）")
	return "none"
}

// qualityParams 画质三档（设计文档 17.3）：返回 (vcodecArgs)。
func qualityParams(encoder, quality string) []string {
	q := map[string]string{"high": "20", "balanced": "26", "compact": "28"}[quality]
	if q == "" {
		q = "26"
	}
	switch encoder {
	case "hevc_qsv":
		return []string{"-c:v", "hevc_qsv", "-global_quality", q}
	case "hevc_vaapi":
		// VAAPI 原生编码（v1.23.2）：oneVPL 运行时不支持 Gen12 前的 iGPU（如 Kaby Lake），
		// hevc_qsf 不可用；hevc_vaapi 走 VAAPI E1 通道不受限。QP 即恒定质量模式。
		return []string{"-c:v", "hevc_vaapi", "-qp", q}
	case "hevc_nvenc":
		// v4.9.0：NVIDIA NVENC 恒定质量。p4 是 Ada 世代的中档预设，画质/速度平衡。
		return []string{"-c:v", "hevc_nvenc", "-rc", "vbr", "-cq", q, "-b:v", "0", "-preset", "p4"}
	}
	preset := map[string]string{"high": "slow", "balanced": "medium", "compact": "fast"}[quality]
	if preset == "" {
		preset = "medium"
	}
	crf := map[string]string{"high": "20", "balanced": "24", "compact": "28"}[quality]
	if crf == "" {
		crf = "24"
	}
	return []string{"-c:v", "libx265", "-crf", crf, "-preset", preset}
}

var transcodeTimeRe = regexp.MustCompile(`time=(\d+):(\d+):(\d+\.\d+)`)

// transcodeOne 转码单个文件；进度经 progress 回调（0-100）。
func (e *Engine) transcodeOne(ctx context.Context, t *TranscodeTask, quality, maxRes, encoder string, progress func(float64)) error {
	fi, err := os.Stat(t.Path)
	if err != nil {
		return fmt.Errorf("源文件不存在")
	}
	// v4.6.37：空间粗查按源大小 1×——CRF 24 的 x265 输出通常明显小于源，
	// 2× 会把「空间够用」的转码假拒绝（4K 高码率源尤甚）。
	if err := ensureFreeSpace(filepath.Dir(t.Path), fi.Size()); err != nil {
		return fmt.Errorf("磁盘空间不足（预计需要 %.1f GB）：请清理空间后重试", float64(fi.Size())/1e9)
	}
	// 预期输出时长：用 ffprobe 读源时长（进度分母）
	srcDur := probeDuration(ctx, e.RunnerSnapshot().FFprobe, t.Path)
	dir := filepath.Dir(t.Path)
	ext := filepath.Ext(t.Path)
	stem := strings.TrimSuffix(filepath.Base(t.Path), ext)
	// v3.10.8（P2-15）：固定临时名会让并发转码/上次残留互相覆盖，第二次转码可能直接
	// 读到上一个任务的中间产物。改用唯一临时名；CreateTemp 同时充当目录可写性探测
	//（run-as=package：源目录未获 fnOS 授权或只读时在这里提前给出中文指引，
	// 而不是让用户面对 ffmpeg 的 exit 243）。
	tmpFile, terr := os.CreateTemp(dir, stem+"_h265_tmp*.mp4")
	if terr != nil {
		return fmt.Errorf("输出目录不可写（%s）：请在 fnOS 应用设置中把该目录授权为读写后重试", dir)
	}
	tmp := tmpFile.Name()
	_ = tmpFile.Close()
	_ = os.Remove(tmp)
	defer func() { _ = os.Remove(tmp) }()

	args := []string{"-v", "error", "-nostdin"}
	isVaapi := encoder == "hevc_vaapi"
	if isVaapi {
		// VAAPI 原生编码：绑定渲染节点，帧需上传显存（v1.23.2）
		node := e.RunnerSnapshot().RenderNode
		if node == "" {
			node = "/dev/dri/renderD128"
		}
		args = append(args, "-vaapi_device", node)
	}
	args = append(args, "-i", t.Path)
	// v4.6.11：字幕按类型分流。旧实现 -map 0 强转 -c:s mov_text，PGS/VOBSUB 等
	// 图形字幕无法编码成 mov_text，ffmpeg 直接失败；附件/数据流也可能让 mp4 封装失败。
	// 图形字幕存在时整条字幕轨丢弃（与文件头注释一致），否则只映射文本字幕。
	hasBitmapSub := hasBitmapSubtitle(ctx, e.RunnerSnapshot().FFprobe, t.Path)
	if hasBitmapSub {
		args = append(args, "-map", "0:v?", "-map", "0:a?", "-sn")
	} else {
		args = append(args, "-map", "0:v?", "-map", "0:a?", "-map", "0:s?")
	}
	args = append(args, qualityParams(encoder, quality)...)
	if maxRes == "1080" {
		if isVaapi {
			// hw 帧缩放走 scale_vaapi；过滤图逗号需转义
			args = append(args, "-vf", `format=nv12,hwupload,scale_vaapi=w=-2:h=min(1080\,ih)`)
		} else {
			args = append(args, "-vf", "scale=-2:'min(1080,ih)'")
		}
	} else if isVaapi {
		args = append(args, "-vf", "format=nv12,hwupload")
	}
	// 音轨全部转 AAC 128k（决策 C3）；文本字幕 mov_text 内封（决策 C4）
	// v3.23.0：加 -progress pipe:2。原实现靠 stderr 的 time= 行算进度，
	// 但 -v error 下面根本不会输出统计行，进度条永远停在 0。
	args = append(args, "-c:a", "aac", "-b:a", "128k")
	if !hasBitmapSub {
		args = append(args, "-c:s", "mov_text")
	}
	args = append(args, "-progress", "pipe:2", "-nostats",
		"-movflags", "+faststart", "-y", tmp)
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, e.RunnerSnapshot().FFmpeg, args...) // #nosec G204 -- 参数为常量与受管路径
	// v4.9.0：ffmpeg 退出后强制收尾 I/O。
	//
	// 实测（2026-12-11）：QSV 初始化失败时 ffmpeg 主进程已经退出、ps 里看不到它，
	// 但 cmd.Wait() 一直不返回——因为它还在等 stderr pipe 读到 EOF，而某个
	// 继承了该 fd 的子进程/线程没关写端。结果是任务永远停在 running、progress 0，
	// ffmpeg-exclusive 独占槽也一直不释放，之后所有视频功能（转码/分析/裁剪）全部被挡；
	// 只有重启应用或调 cancel（触发 context 取消）才能解开。
	// WaitDelay 是 Go 1.20 为此提供的机制：进程退出后最多再等这么久就关掉 pipe。
	cmd.WaitDelay = 10 * time.Second
	stderr, perr := cmd.StderrPipe()
	if perr != nil {
		// 旧实现忽略了这个错误：拿不到 stderr 就收不到进度与失败原因。
		return fmt.Errorf("无法读取 ffmpeg 输出（%v）", perr)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 ffmpeg 失败：%w", err)
	}
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line := sc.Text()
			// v3.23.0：-progress pipe:2 的 out_time_us 是微秒，不依赖日志级别。
			if v, ok := strings.CutPrefix(line, "out_time_us="); ok {
				us, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
				if srcDur > 0 && us >= 0 {
					p := float64(us) / 1e6 / srcDur * 100
					if p > 100 {
						p = 100
					}
					if p >= 0 {
						progress(p)
					}
				}
				continue
			}
			m := transcodeTimeRe.FindStringSubmatch(line)
			if m == nil || srcDur <= 0 {
				continue
			}
			mm, _ := strconv.Atoi(m[1])
			ss, _ := strconv.Atoi(m[2])
			sec, _ := strconv.ParseFloat(m[3], 64)
			done := float64(mm*3600+ss*60) + sec
			p := done / srcDur * 100
			if p > 100 {
				p = 100
			}
			progress(p)
		}
	}()
	// v4.9.0：等 ffmpeg 结束，但**不允许无限等 I/O 收尾**。
	//
	// 实测（2026-12-11，QSV 初始化失败）：ffmpeg 主进程已退出、ps 里查不到、
	// 也没有子进程，但 cmd.Wait() 一直不返回——它卡在等 stderr 管道读到 EOF。
	// 后果是任务永远 running、progress 0，ffmpeg-exclusive 独占槽不释放，
	// 之后所有视频功能（转码/分析/裁剪）全被挡住，只有重启应用才能恢复。
	// cmd.WaitDelay（Go 1.20+）在该场景下没有生效，所以这里自己判：
	// 用 signal 0 探进程是否还活着，已退出却仍等不到 Wait 就放弃等待。
	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()
	var waitExecErr error
	finished := false
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for !finished {
		select {
		case waitExecErr = <-waitErr:
			finished = true
		case <-cctx.Done():
			// 上下文取消：CommandContext 会发 kill，等它收尾（同样给上限）
			select {
			case werr := <-waitErr:
				// errcheck：这里必须消费 Wait 的返回值。取消场景下错误不作为结果上报，
				// 但记一条日志，排障时能看出「是被 kill 还是自己退出的」。
				if werr != nil {
					applog.Info("转码已取消，ffmpeg 退出：%v", werr)
				}
			case <-time.After(5 * time.Second):
			}
			return fmt.Errorf("已取消")
		case <-tick.C:
			// 注意：不能用 Signal(0) 判断——僵尸进程（已退出但没被 Wait 回收）
			// 依然"存在"，signal 0 返回 nil。必须看 /proc 里的状态字符。
			if processGone(cmd.Process.Pid) {
				// 进程已经没了，但 Wait 还没返回 → 卡在收尾 I/O，别陪它耗
				select {
				case waitExecErr = <-waitErr:
				case <-time.After(5 * time.Second):
					applog.Warn("ffmpeg 已退出但输出管道未关闭，放弃等待（任务按失败处理）")
					waitExecErr = fmt.Errorf("ffmpeg 已退出但输出管道未关闭")
				}
				finished = true
			}
		}
	}
	if waitExecErr != nil {
		if cctx.Err() == context.Canceled {
			return fmt.Errorf("已取消")
		}
		return fmt.Errorf("转码失败：%s", friendlyFFmpegMsg(waitExecErr))
	}
	if srcDur > 0 {
		progress(100)
	}
	_ = fi
	// 验证：编码与时长（设计文档 17.7：ffprobe 确认编码 h265/hevc、时长偏差 <1 秒）
	got := probeCodecAndDuration(ctx, e.RunnerSnapshot().FFprobe, tmp)
	// v4.6.47：ffprobe 对输出解析失败（codec 与 duration 同时为 0，常见于 moov
	// 损坏/截断的 faststart 输出）时，编码与时长两项校验会双双静默跳过——
	// 非 H.265 或大幅截断的产物可能通过全部校验进入替换流程。直接判失败。
	// v4.6.48：ffprobe 本身缺失（RunnerAvailable 只查 FFmpeg）时全零是探测不可用，
	// 不是输出坏了——单独分支报清楚，避免误导排障。
	if e.RunnerSnapshot().FFprobe == "" {
		return fmt.Errorf("ffprobe 不可用，无法验证输出编码与时长，已放弃替换")
	}
	if got.codec == "" && got.duration <= 0 {
		return fmt.Errorf("输出无法解析（ffprobe 未取到编码与时长），已放弃替换")
	}
	if got.codec != "" && !strings.Contains(strings.ToLower(got.codec), "265") && !strings.Contains(strings.ToLower(got.codec), "hevc") {
		return fmt.Errorf("输出编码为 %s，不是 H.265", got.codec)
	}
	if srcDur > 0 && got.duration > 0 && (got.duration < srcDur-1 || got.duration > srcDur+1) {
		return fmt.Errorf("输出时长偏差超过 1 秒（%.1fs vs %.1fs）", got.duration, srcDur)
	}
	// v3.23.0：编码与时长都正常，仍可能是截断/坏帧。落位前在 10% / 50% / 90%
	// 各解 5 秒，确认输出真的能解码；失败则不替换原文件。
	if err := e.sampleCheckOutput(ctx, tmp, srcDur); err != nil {
		return err
	}
	// 落位：同目录 <主名>.mp4（冲突追加 _1）
	out := health.UniquePath(dir, stem+".mp4", func(p string) bool {
		_, err := os.Lstat(p)
		return err == nil
	})
	// P3-2（2026-11-11）：落位走 renameNoOverwrite，目标被外部进程抢占时宁可报错也不覆盖。
	if err := renameNoOverwrite(tmp, out); err != nil {
		return fmt.Errorf("输出落位失败：%w", err)
	}
	// E7a：t.Output 由 TranscodeStatus 在 tq.mu 内整拷，worker 必须在同一把锁里写，
	// 否则状态接口会读到撕裂字段（-race 直接报 data race）。
	e.tq.mu.Lock()
	t.Output = out
	e.tq.mu.Unlock()
	return nil
}

// sampleCheckOutput 在 10%、50%、90% 三个位置各解 5 秒，确认输出可解码（v3.23.0）。
// 太短的视频三处会重叠，只校验开头 5 秒。
func (e *Engine) sampleCheckOutput(ctx context.Context, path string, dur float64) error {
	if dur < 15 {
		return e.decodeSegment(ctx, path, 0)
	}
	for _, frac := range []float64{0.1, 0.5, 0.9} {
		if err := e.decodeSegment(ctx, path, dur*frac); err != nil {
			return err
		}
	}
	return nil
}

// decodeSegment 用 ffmpeg 空输出解码一小段；只要解码器报错就视为损坏。
func (e *Engine) decodeSegment(ctx context.Context, path string, at float64) error {
	args := []string{"-v", "error", "-nostdin", "-ss", strconv.FormatFloat(at, 'f', 2, 64),
		"-i", path, "-t", "5", "-f", "null", "-"}
	out, err := exec.CommandContext(ctx, e.RunnerSnapshot().FFmpeg, args...).CombinedOutput() // #nosec G204 -- 参数为常量与受管路径
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("输出解码校验失败（%.0f 秒处）：%s", at, msg)
	}
	return nil
}

// TranscodeStart 建队列并开始执行（设计文档 17.5.3：任务状态存内存）。
// v4.6.0：保留为薄包装，实际逻辑在 TranscodeStartEx，向后兼容 web 层调用。
// 返回的是本次入队数（E7c），不是队列历史累计。
func (e *Engine) TranscodeStart(paths []string, quality, maxRes string) (queued int, err error) {
	res, err := e.TranscodeStartEx(paths, quality, maxRes)
	return res.Queued, err
}

// TranscodeStartEx 是 TranscodeStart 的带选项版本（v4.6.0）：
// 硬链接文件默认跳过、不入队（写进 Skipped），放行时随任务记录 AllowHardlink 供替换阶段使用。
func (e *Engine) TranscodeStartEx(paths []string, quality, maxRes string, opts ...OpOption) (TranscodeQueueResult, error) {
	res := TranscodeQueueResult{}
	if len(paths) == 0 {
		return res, fmt.Errorf("未选择文件")
	}
	// 本次操作是否放行硬链接（请求 WithAllowHardlink 或配置 allow）。
	allow := e.opOptions(opts).AllowHardlink
	// v1.30.1 安全修复：入队前三步防线（Clean+软链接解析+卷前缀重判）。
	// 此前只做 filepath.Clean，卷内软链接指向卷外文件时 ffmpeg 会读卷外任意文件。
	valid := make([]string, 0, len(paths))
	var rejectReason string
	for _, p := range paths {
		p = filepath.Clean(p)
		// v4.6.0：硬链接文件默认跳过，不入队也不报失败；放行时 allow 为 true。
		if r := hardlinkBlocked(p, allow); r != "" {
			applog.Warn("转码入队跳过（硬链接）：%s", p)
			res.Skipped = append(res.Skipped, p+"："+r)
			continue
		}
		if !e.ValidPath(p) {
			applog.Warn("转码入队拒绝（不在受管卷内或路径无法解析）：%s", p)
			rejectReason = "所选文件不在受管卷内（或路径无法解析）"
			continue
		}
		// v3.23.0：不再只看扩展名。读 512 字节确认是确证视频容器，
		// 把 .txt 改名成 .mp4 这类文件挡在入队之前。
		if reason := e.transcodeInputReject(p); reason != "" {
			applog.Warn("转码入队拒绝（%s）：%s", p, reason)
			rejectReason = reason
			continue
		}
		valid = append(valid, p)
	}
	if len(valid) == 0 {
		// 全部按硬链接策略跳过，没有可入队的视频，这不算错误。
		if len(res.Skipped) > 0 && rejectReason == "" {
			return res, nil
		}
		if rejectReason == "" {
			rejectReason = "所选文件不在受管卷内（或路径无法解析），已全部拒绝"
		}
		return res, fmt.Errorf("没有可转码的视频：%s", rejectReason)
	}
	encoder := e.TranscodeEncoder()
	if encoder == "none" {
		return res, fmt.Errorf("无可用的 H.265 编码器（hevc_qsv 与 libx265 均不可用）")
	}
	e.tq.mu.Lock()
	enqueued := 0
	for _, p := range valid {
		e.tq.nextID++
		e.tq.tasks = append(e.tq.tasks, &TranscodeTask{ID: e.tq.nextID, Path: p, Name: filepath.Base(p), Status: "waiting", AllowHardlink: allow})
		enqueued++
	}
	if e.tq.running {
		e.tq.mu.Unlock()
		res.Queued = enqueued // E7c：只报本次入队数，不再把历史已完成任务算进去
		return res, nil       // 已有批次在跑，新任务排队等待当前批结束后的下一轮
	}
	e.tq.running = true
	ctx, cancel := context.WithCancel(context.Background())
	e.tq.cancel = cancel
	e.tq.mu.Unlock()

	// v3.18.0：转码吃解码/编码资源，与扫描 / 健康检测 / 识别竖横屏互斥。
	doneGuard, gerr := e.acquireTask(taskguard.KindTranscode, "", taskguard.GroupFFmpeg,
		taskguard.ResCPU, taskguard.ResDiskIO, taskguard.ResFFmpeg, taskguard.ResDBWrite)
	if gerr != nil {
		e.tq.mu.Lock()
		e.tq.running = false
		e.tq.cancel = nil
		for _, t := range e.tq.tasks {
			if t.Status == "waiting" {
				t.Status = "failed"
				t.Error = gerr.Error()
			}
		}
		e.tq.mu.Unlock()
		cancel()
		return res, gerr
	}

	go func() {
		// acquired 记录本 worker 是否持有 ffmpeg 闸门名额（v4.6.37）：
		// recover 里只有真持有才释放，否则会把别人手里的名额偷掉。
		acquired := false
		defer doneGuard("done")
		// v3.10.8：外层循环负责「运行期间新入队的任务」。异常退出时也必须复位队列，
		// 否则 running 永远为 true，之后所有任务只排队不执行。
		defer func() {
			if r := recover(); r != nil {
				// v4.6.37：只有本 worker 真持有名额时才释放——无条件 release 会
				// 把别人手里的闸门名额偷掉（acquire 之前 panic、或 release 之后
				// 收尾前 panic 的窗口）。
				if acquired {
					e.releaseFFmpegTask()
				}
				e.tq.mu.Lock()
				e.tq.running = false
				e.tq.cancel = nil
				e.tq.mu.Unlock()
				e.bumpVersion()
				e.Bus.Publish(Event{Type: "update"})
				applog.Warn("转码队列异常退出，已复位：%v", r)
			}
		}()
		taskID, _ := e.st.NewAuditTaskID(ctx)
		for {
			// 整批取消后不再拾取新任务：子 ctx 会继承已取消的父 ctx，
			// 否则后入队的任务会被立刻标成「已取消」，看起来像功能失灵。
			if ctx.Err() != nil {
				e.tq.mu.Lock()
				for _, t := range e.tq.tasks {
					if t.Status == "waiting" {
						t.Status = "cancelled"
						t.Error = "已取消（整批取消）"
					}
				}
				e.tq.running = false
				e.tq.cancel = nil
				e.tq.mu.Unlock()
				e.bumpVersion()
				e.Bus.Publish(Event{Type: "update"})
				return
			}
			// v3.10.8：外层循环让「运行中追加的任务」在本批结束后继续执行。
			// 以前只取一次快照，后入队且状态仍是 waiting 的任务永远没人处理。
			for _, t := range e.snapshotWaiting() {
				// 每个任务一个子 ctx：既能被整批取消，也能被「取消本条」单独中止。
				taskCtx, taskCancel := context.WithCancel(ctx)
				e.tq.mu.Lock()
				if t.Status != "waiting" { // 排队期间已被单任务取消
					e.tq.mu.Unlock()
					taskCancel()
					continue
				}
				if e.tq.cancelOne == nil {
					e.tq.cancelOne = map[int64]context.CancelFunc{}
				}
				e.tq.cancelOne[t.ID] = taskCancel
				t.Status = "running"
				t.Error = ""
				e.tq.mu.Unlock()

				e.waitIfPaused(taskCtx) // v1.21：暂停检查点（任务边界）
				// v4.9.0：上限 6×10s（原 30×10s=5 分钟，全程无提示，用户以为卡死）。
				// NAS 磁盘常年活跃（AwakeRecently 恒真），等不到真空闲；转码本身也读写盘。
				const diskWaitTries = 6
				// 磁盘让路（设计文档 18.0：每文件前采样，占用则等待）
				for i := 0; i < diskWaitTries && taskCtx.Err() == nil; i++ {
					if !e.diskBusyNow() {
						break
					}
					time.Sleep(10 * time.Second)
					// v4.6.51：等待期间重查暂停——此前 waitIfPaused 只在循环前调一次，
					// 用户点暂停后 worker 仍等盘松然后照常转码，暂停被绕过。
					e.waitIfPaused(taskCtx)
					e.setStatus(t, "running", fmt.Sprintf("磁盘正忙，等待中（%d/%d）", i+1, diskWaitTries))
					applog.Info("转码等待磁盘空闲：%s（第 %d/%d 次）", t.Path, i+1, diskWaitTries)
				}
				if taskCtx.Err() == nil {
					e.setStatus(t, "running", "") // 清掉等待提示
				}
				if taskCtx.Err() != nil {
					e.finishTranscodeTask(t.ID)
					e.setStatus(t, "cancelled", "已取消")
					continue
				}
				// v3.12.0：转码是长时 ffmpeg 任务，与损坏探测互斥；取消时按已取消收尾。
				if !e.acquireFFmpegTask(taskCtx) {
					e.finishTranscodeTask(t.ID)
					// v4.6.36：闸门冲突不是取消——标 failed 并说明占用，否则用户
					// 分不清自己取消的还是被闸门挡的。
					e.setStatus(t, "failed", "ffmpeg 正被其它任务占用，请稍后再试")
					continue
				}
				acquired = true // acquire（上方）成功后置位
				err := e.transcodeOne(taskCtx, t, quality, maxRes, encoder, func(p float64) {
					e.tq.mu.Lock()
					t.Progress = p
					e.tq.mu.Unlock()
					e.Bus.Publish(Event{Type: "transcode_progress", Data: map[string]any{"id": t.ID, "progress": p, "path": t.Path}})
				})
				e.releaseFFmpegTask()
				acquired = false // v4.6.38：释放后必须复位——否则本 worker 之后任意 panic，
				// recover 会 release 一个已经不持有的名额（偷别人的闸门计数）。
				e.finishTranscodeTask(t.ID)
				if taskCtx.Err() != nil {
					// 单任务取消或整批取消都走这里：报「已取消」而不是「失败」。
					e.setStatus(t, "cancelled", "已取消")
					continue
				}
				if err != nil {
					e.setStatus(t, "failed", err.Error())
					_ = e.st.AddAudit(ctx, store.AuditEntry{TaskID: taskID, Operation: "transcode", OriginalPath: t.Path, NewPath: ""})
					continue
				}
				// 替换：原文件走隔离区（设计文档 17.5.6）——转码产物顶替原位。
				// v3.23.0：非 .mp4 源不能把 MP4 内容塞回 .mkv 扩展名；改为落在
				// <主名>.mp4，原文件进隔离区，索引与任务文案都指向新路径。
				// v3.25.0（P1-5）：旧实现先把任务标 done 再替换。替换因为保护目录、
				// 索引缺失被跳过，或回滚失败时，界面仍显示「完成」，但原文件还在、
				// 新文件留在 _tmp 名下。现在改成替换成功才落 done，否则按失败上报。
				// E7b：只是按策略跳过硬链接（tr.Skipped 非空、Errors 为空）时，
				// 不算替换失败，单独报「已跳过」并带原因。
				// v4.6.14：替换段（隔离 → 顶替 → 索引 → 审计）整体持写锁，与 trim 同口径；
				// 旧实现只靠 trashFilesLocked 内部临时拿锁，rename 与索引写入落在锁外。
				// v4.6.24：必须包在闭包里——defer 的作用域是整个 goroutine 函数，
				// 写在循环里第一个任务解锁不了，第二个任务 lockWrites() 直接自锁
				// （opMu 不可重入），全应用写操作假死。
				replaceErr, skippedMsg := func() (string, string) {
					var replaceErr, skippedMsg string
					unlockReplace := e.lockWrites()
					defer unlockReplace()
					if reason := e.protectedReasonResolved(t.Path); reason != "" {
						replaceErr = "原文件受保护，未替换（" + reason + "）"
					} else if tr, terr := e.trashFilesNoLock(ctx, []string{t.Path}, nil, t.AllowHardlink); terr != nil {
						replaceErr = "原文件移入隔离区失败，未替换：" + terr.Error()
					} else if len(tr.Moved) == 0 {
						if len(tr.Skipped) > 0 && len(tr.Errors) == 0 {
							skippedMsg = "已跳过：" + tr.Skipped[0]
						} else {
							replaceErr = "原文件移入隔离区失败，未替换"
							if len(tr.Errors) > 0 {
								replaceErr += "：" + tr.Errors[0]
							}
						}
					} else {
						finalPath := t.Output
						renamedExt := !strings.EqualFold(filepath.Ext(t.Path), ".mp4")
						if !renamedExt {
							finalPath = t.Path
						}
						// P3-2（2026-11-11）：顶替原位改用 renameNoOverwrite；非 .mp4 源时
						// finalPath 与 t.Output 相同，由该函数的 SameFile 分支放行，不会误报冲突。
						if err := renameNoOverwrite(t.Output, finalPath); err == nil {
							_ = e.st.AddAudit(ctx, store.AuditEntry{TaskID: taskID, Operation: "transcode", OriginalPath: t.Path, NewPath: finalPath})
							e.UpdatePath(finalPath)
							// E7a：这几个字段与 TranscodeStatus 的整拷竞争，必须在 tq.mu 里写。
							e.tq.mu.Lock()
							t.Replaced = true
							t.FinalPath = finalPath
							t.RenamedExt = renamedExt
							t.Output = finalPath
							e.tq.mu.Unlock()
						} else {
							// 回滚失败不能吞掉：恢复动作可能因路径复核或卷状态被拒，
							// 此时原文件仍在隔离区，提示必须给出去处，而不是笼统写「已回滚」。
							rollback := "已回滚"
							if row, ok := e.st.LatestTrashByOrig(ctx, t.Path); ok {
								// v3.25.2（P3-5）：此处已持 FFmpeg 独占组，走无闸门版本，
								// 否则回滚会被自己的闸门判冲突，原文件就回不来了。
								rr := e.restoreNoLock(ctx, []int64{row.ID})
								if rr == nil || len(rr.Restored) == 0 {
									rollback = "回滚失败，原文件仍在隔离区，请到隔离区恢复"
									applog.Error("转码替换失败且回滚失败：%s（%v）", t.Path, err)
								}
							} else {
								rollback = "回滚失败，未找到隔离记录，请到隔离区核对"
							}
							replaceErr = "替换失败" + rollback + "：" + err.Error()
						}
					}
					return replaceErr, skippedMsg
				}()
				if skippedMsg != "" {
					// E7b：跳过硬链接时新文件已成孤儿，删不删都有风险（可能已被引用）。
					// M6：把新文件路径同时写进任务状态文案，而不是只在日志里 Warn——界面要能直接看到去哪找。
					if out := e.taskOutput(t); out != "" {
						applog.Warn("转码已跳过替换，新文件保留在：%s（原文件 %s 未动）", out, t.Path)
						e.setStatus(t, "skipped", skippedMsg+"（新文件："+out+"）")
					} else {
						e.setStatus(t, "skipped", skippedMsg)
					}
					applog.Info("转码跳过：%s（%s）", t.Path, skippedMsg)
					continue
				}
				if replaceErr != "" {
					e.setStatus(t, "failed", replaceErr)
					_ = e.st.AddAudit(ctx, store.AuditEntry{TaskID: taskID, Operation: "transcode", OriginalPath: t.Path, NewPath: ""})
					applog.Warn("转码完成但未替换：%s（%s）", t.Path, replaceErr)
					if out := e.taskOutput(t); out != "" {
						applog.Warn("未替换时新文件保留在：%s（如确认不再需要可手动删除）", out)
					}
					continue
				}
				e.setStatus(t, "done", "")
				applog.Info("转码完成：%s → %s（%s）", t.Path, e.taskOutput(t), encoder)
			}
			// 收尾与「是否还有新入队任务」放在同一把锁里判断，
			// 否则最后一条刚处理完、新任务恰好入队的瞬间会留下永远 waiting 的任务。
			e.tq.mu.Lock()
			if hasWaiting(e.tq.tasks) {
				e.tq.mu.Unlock()
				continue
			}
			e.tq.running = false
			e.tq.cancel = nil
			e.tq.mu.Unlock()
			e.bumpVersion()
			e.Bus.Publish(Event{Type: "update"})
			return
		}
	}()
	// E7c：只报本次入队数（enqueued），不再用 len(e.tq.tasks)——那会混入此前
	// 已跑完/失败的历史任务，界面显示「已加入队列 N 个」越用越大。
	res.Queued = enqueued
	return res, nil
}

// hasWaiting 判断队列里是否还有待执行任务；调用方需持有 tq.mu。
func hasWaiting(tasks []*TranscodeTask) bool {
	for _, t := range tasks {
		if t.Status == "waiting" {
			return true
		}
	}
	return false
}

// transcodeVideoContainers 是允许入队的「确证视频容器」类型（health.Sniff 的 RealType）。
// m4a 虽然也是 MP4 容器，但通常是纯音频，不作为转码输入。
var transcodeVideoContainers = map[string]bool{
	"mp4": true, "mov": true, "m4v": true, "3gp": true,
	"mkv": true, "webm": true, "avi": true,
	"mpegts": true, "flv": true, "wmv": true, "mpegps": true,
}

// transcodeInputReject 读文件头确认真实容器（v3.23.0）。
// 只看扩展名会把「.txt 改名成 .mp4」也放进队列，ffmpeg 跑到一半才失败。
//
// v3.25.0（P1-7）：rmvb/ogv/mxf/m2v 等容器没有稳定魔数，只按文件头判定会误拒。
// 文件头认不出或不是已知视频容器时，再用 ffprobe 确认是否真有视频流。
func (e *Engine) transcodeInputReject(path string) string {
	head, err := health.Head(path)
	if err != nil {
		return "读取文件头失败：" + err.Error()
	}
	finding, _ := health.CheckExt(filepath.Base(path), head, "")
	if finding.RealType == "" || !transcodeVideoContainers[finding.RealType] {
		if e.probeHasVideo(path) {
			return ""
		}
	}
	if finding.RealType == "" {
		return "无法确认是视频容器（文件头未识别，ffprobe 也未找到视频流）"
	}
	if !transcodeVideoContainers[finding.RealType] {
		return "文件内容不是视频容器（识别为 " + finding.RealType + "）"
	}
	return ""
}

// probeHasVideo 用 ffprobe 查第一个视频流（v3.25.0 P1-7，兜底识别无魔数容器）。
func (e *Engine) probeHasVideo(path string) bool {
	ffprobe := e.RunnerSnapshot().FFprobe
	if ffprobe == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, ffprobe, "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=codec_type", "-of", "csv=p=0", path).Output() // #nosec G204 -- 参数为常量与受管路径
	return err == nil && strings.Contains(string(out), "video")
}

// finishTranscodeTask 清理单任务取消函数；调用方不能持锁，避免与取消入口互相等待。
func (e *Engine) finishTranscodeTask(id int64) {
	e.tq.mu.Lock()
	delete(e.tq.cancelOne, id)
	e.tq.mu.Unlock()
}

func (e *Engine) snapshotWaiting() []*TranscodeTask {
	e.tq.mu.Lock()
	defer e.tq.mu.Unlock()
	var out []*TranscodeTask
	for _, t := range e.tq.tasks {
		if t.Status == "waiting" {
			out = append(out, t)
		}
	}
	return out
}

func (e *Engine) setStatus(t *TranscodeTask, status, msg string) {
	e.tq.mu.Lock()
	t.Status = status
	t.Error = msg
	e.tq.mu.Unlock()
}

// taskOutput 在锁内读任务输出路径（E7a：t.Output 由 worker 持锁写，读方也必须持锁）。
func (e *Engine) taskOutput(t *TranscodeTask) string {
	e.tq.mu.Lock()
	defer e.tq.mu.Unlock()
	return t.Output
}

// diskBusyNow 磁盘让路判定（设计文档 18.0 复用 DiskMonitor）。
func (e *Engine) diskBusyNow() bool {
	now := time.Now()
	e.sampleSectors()
	busy := e.diskBusy.Load()
	if busy {
		return true
	}
	if e.disk != nil && e.disk.AwakeRecently(now) {
		return true
	}
	return false
}

// TranscodeStatus 返回队列快照（设计文档 17.5.3 GET /api/transcode/status）。
//
// v3.25.0（P1-4）：返回结构体副本而不是指针切片。队列里的任务会被 worker
// 持续改写（进度、状态），调用方在锁外做 JSON 序列化时读指针会读到撕裂的字段。
func (e *Engine) TranscodeStatus() (tasks []TranscodeTask, encoder string) {
	e.tq.mu.Lock()
	defer e.tq.mu.Unlock()
	out := make([]TranscodeTask, 0, len(e.tq.tasks))
	for _, t := range e.tq.tasks {
		if t != nil {
			out = append(out, *t)
		}
	}
	return out, e.tq.encoder
}

// TranscodeCancel 取消整批（设计文档 17.5.3 POST /api/transcode/cancel）。
// 当前文件的 ffmpeg 被 ctx 杀掉、临时文件由 defer 清理（设计文档 17.7）。
func (e *Engine) TranscodeCancel() {
	e.tq.mu.Lock()
	cancel := e.tq.cancel
	e.tq.mu.Unlock()
	if cancel != nil {
		applog.Info("转码任务已请求取消")
		cancel()
	}
}

// TranscodeCancelJob 取消单条任务（v3.10.8 新增）：排队中的直接标取消，
// 运行中的只中止它自己的 ffmpeg，队列里其余任务继续。
// 返回 false 表示任务不存在或已处于终态。
func (e *Engine) TranscodeCancelJob(id int64) bool {
	e.tq.mu.Lock()
	var task *TranscodeTask
	for _, t := range e.tq.tasks {
		if t.ID == id {
			task = t
			break
		}
	}
	if task == nil {
		e.tq.mu.Unlock()
		return false
	}
	switch task.Status {
	case "waiting":
		task.Status = "cancelled"
		task.Error = "已取消（未开始）"
		e.tq.mu.Unlock()
		applog.Info("转码任务 %d 已在排队中取消：%s", id, task.Path)
		return true
	case "running":
		cancel := e.tq.cancelOne[id]
		e.tq.mu.Unlock()
		if cancel == nil {
			return false
		}
		applog.Info("转码任务 %d 已请求取消：%s", id, task.Path)
		cancel()
		return true
	default:
		e.tq.mu.Unlock()
		return false
	}
}

// probeDuration ffprobe 读源时长（秒）；失败返回 0（进度退化为不定）。
func probeDuration(ctx context.Context, ffprobe, path string) float64 {
	if ffprobe == "" {
		return 0
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, ffprobe, "-v", "error", "-show_entries",
		"format=duration", "-of", "default=nw=1", path).Output() // #nosec G204 -- 参数为常量与受管路径
	if err != nil {
		return 0
	}
	for _, ln := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(ln, "duration=") {
			d, _ := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(ln, "duration=")), 64)
			return d
		}
	}
	return 0
}

type probeInfo struct {
	codec    string
	duration float64
}

// probeCodecAndDuration ffprobe 读视频编码与时长。
// bitmapSubtitleCodecs 是无法转换为 mov_text 的图形/位图字幕编码。
var bitmapSubtitleCodecs = map[string]bool{
	"hdmv_pgs_subtitle": true,
	"dvd_subtitle":      true,
	"dvb_subtitle":      true,
	"xsub":              true,
}

// hasBitmapSubtitle 用 ffprobe 查是否存在图形字幕。存在时调用方应丢弃整条字幕轨，
// 否则 -c:s mov_text 会因「only possible from text to text」让整次转码失败。
func hasBitmapSubtitle(ctx context.Context, ffprobe, path string) bool {
	if ffprobe == "" {
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, ffprobe, "-v", "error", "-select_streams", "s",
		"-show_entries", "stream=codec_name", "-of", "csv=p=0", path).Output() // #nosec G204 -- 参数为常量与受管路径
	if err != nil {
		return false
	}
	for _, ln := range strings.Split(string(out), "\n") {
		if bitmapSubtitleCodecs[strings.ToLower(strings.TrimSpace(ln))] {
			return true
		}
	}
	return false
}

func probeCodecAndDuration(ctx context.Context, ffprobe, path string) probeInfo {
	var info probeInfo
	if ffprobe == "" {
		return info
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, ffprobe, "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=codec_name", "-show_entries", "format=duration",
		"-of", "default=nw=1", path).Output() // #nosec G204 -- 参数为常量与受管路径
	if err != nil {
		return info
	}
	for _, ln := range strings.Split(string(out), "\n") {
		ln = strings.TrimSpace(ln)
		if strings.HasPrefix(ln, "codec_name=") {
			info.codec = strings.TrimPrefix(ln, "codec_name=")
		} else if strings.HasPrefix(ln, "duration=") {
			info.duration, _ = strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(ln, "duration=")), 64)
		}
	}
	return info
}

// processGone 判断进程是否已经不在了（含僵尸态）。
//
// 只用于「等子进程收尾」的看门狗：僵尸（Z）意味着进程本身已经退出、
// 只剩待回收的退出码，此时还等 I/O 就是无限等。读不到 /proc/<pid>/stat
// 也视为已退出（进程消失）。
func processGone(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	// 格式：pid (comm) state ...；comm 可能含空格与括号，取最后一个 ')' 之后。
	i := bytes.LastIndexByte(b, ')')
	if i < 0 || i+1 >= len(b) {
		return false
	}
	fields := bytes.Fields(b[i+1:])
	if len(fields) == 0 {
		return false
	}
	st := fields[0]
	return len(st) == 1 && (st[0] == 'Z' || st[0] == 'X')
}
