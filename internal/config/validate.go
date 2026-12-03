// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package config

// 本文件是 v3.0.0 新增的配置校验单点（设计文档 §1.4）。
// Load（从磁盘读）与 Replace（设置页保存）此前各自维护一份字段范围校验，
// 新增字段容易漏改其中一处。现在两条路径统一走 validateConfig，
// 后续加字段只需要改这里一次。
//
// 两个入口的差异只有一处：PathMaps 格式非法时，
// Load 属于读旧配置、要防御性丢弃坏条目；Replace 是用户主动保存、要报错拦住。
// 用 strict 参数区分，避免把两种语义混在一起。

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"strconv"
	"strings"
	"verify/internal/applog"

	"verify/internal/fname"
	"verify/internal/health"
	"verify/internal/volpath"
)

// ValidationError 表示配置值本身不合法（用户输入问题），与落盘 / 序列化失败区分。
// v3.17.3（F-02）：扫描根校验失败此前落到 handler 的 500 分支，接口看着像服务端故障，
// 实际是请求参数问题；调用方据此返回 400。
type ValidationError struct{ msg string }

func (e *ValidationError) Error() string { return e.msg }

// 定时重扫与撤销预算的边界（v4.6.2）。8760 = 一年：再长等于「永不重扫」，
// 而溢出会让 time.Duration 变负数、time.NewTicker panic。
const (
	maxFullRescanHours       = 8760
	maxRenameUndoMinutes     = 1440
	defaultRenameUndoMinutes = 240
)

// validateAddr 校验监听地址：host:port 或 :port，端口 1–65535；空串视为未设，合法。
// 允许主机名（localhost），也允许 IPv6 字面量的 [::1]:port 写法。
// 只做「能拿去 ListenAndServe」的最低限度检查：不做 DNS 解析，不限定具体网卡。
func validateAddr(addr string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return nil
	}
	// net.SplitHostPort 对 "18898"（缺冒号）、"127.0.0.1:"（空端口）都会报错，
	// 但它也接受 ":http" 这种服务名端口，所以端口还要自己判数字。
	// 主机名允许为空（所有网卡）、localhost 或具体 IP，不额外限制，故直接丢弃。
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("监听地址必须是 host:port 或 :port 形式（如 :18898），实际 %q", addr)
	}
	n, cerr := strconv.Atoi(port)
	if cerr != nil || n < 1 || n > 65535 {
		return fmt.Errorf("监听端口必须是 1–65535 的整数，实际 %q", port)
	}
	return nil
}

// asValidationError 把校验错误包装成 ValidationError，保留原始中文提示。
func asValidationError(err error) error {
	if err == nil {
		return nil
	}
	return &ValidationError{msg: err.Error()}
}

// validateConfig 集中所有字段范围校验和规范化，原地修改传入的 Config。
// strict=false（Load）遇到坏的 PathMaps 静默丢弃；strict=true（Replace）返回错误。
func validateConfig(c *Config, strict bool) error {
	if c.HashWorkers < 1 || c.HashWorkers > 32 {
		c.HashWorkers = 4
	}
	// v4.7.0：轮询/自动巡检间隔与批量在宽松 Load 路径也钳制——此前只在 web 保存时钳，
	// 手改 config.json 写 -5 / 999999 时 /api/status 原样回显，界面显示的是假设置
	// （watch/autoprobe 内部会回落默认，但界面与实际不一致）。
	if c.PollMinutes < 1 || c.PollMinutes > 1440 {
		c.PollMinutes = 10
	}
	if c.BrokenAutoIdleMinutes < 1 || c.BrokenAutoIdleMinutes > 1440 {
		c.BrokenAutoIdleMinutes = 10
	}
	if c.BrokenAutoBatch < 1 || c.BrokenAutoBatch > 5000 {
		c.BrokenAutoBatch = 200
	}
	// v3.7.0：操作记录配置范围。旧 config.json 缺这些字段时保留 Default 里的值。
	if c.OpLogRetentionDays < 0 || c.OpLogRetentionDays > 3650 {
		c.OpLogRetentionDays = 180
	}
	if c.OpLogDetailLimit < 0 || c.OpLogDetailLimit > 1000 {
		c.OpLogDetailLimit = 200
	}
	c.ExcludePaths = NormalizePaths(c.ExcludePaths)
	c.ProtectPaths = NormalizePaths(c.ProtectPaths)
	// v3.17.3（F-02）：扫描根必须是 /vol<数字> 下的路径。此前 Volumes 直接来自
	// 设置页与 config.json，填 /etc 就能把任意目录变成受管卷，ValidPath 的卷前缀
	// 判定随之失效（改名、隔离、永久删除都会对系统目录开放）。
	// 空列表表示自动发现 /vol*，保持合法。
	if len(c.Volumes) > 0 {
		vols := make([]string, 0, len(c.Volumes))
		for _, v := range c.Volumes {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			if !volpath.IsCleanVolRoot(v) {
				if strict {
					return fmt.Errorf("扫描根必须是 /vol 下的目录：%s", v)
				}
				// v4.6.15：宽松模式（启动 Load）丢弃非法卷必须留痕——此前静默 continue，
				// 该卷的索引与用户标签会在下次扫描收尾被 DeleteMissing 连带清掉，全程无告警。
				applog.Warn("配置中的扫描根不是 /volN 目录，已忽略：%s", v)
				continue
			}
			vols = append(vols, path.Clean(v))
		}
		c.Volumes = vols
	}
	c.MatchMode = NormalizeMatchMode(c.MatchMode)
	c.MatchKinds = NormalizeMatchKinds(c.MatchKinds)
	// v3.8.0：搜索规则按固定顺序归一化；严格模式下非法值直接报错。
	// v3.10.10（P2-9）：strict 必须先校验原始值再规范化。NormalizeSearchRules 会把
	// 未知 base 静默改成 all，先规范化会让「保存非法值要报错」的承诺永不触发。
	if strict && c.SearchRules != nil {
		if err := ValidateSearchRules(c.SearchRules); err != nil {
			return err
		}
	}
	c.SearchRules = NormalizeSearchRules(c.SearchRules)
	if c.SearchRules != nil {
		if err := ValidateSearchRules(c.SearchRules); err != nil {
			if strict {
				return err
			}
			c.SearchRules = nil
		}
	}
	// 预设同理：先校验原始规则，避免被 NormalizeSearchRules 抹成 all 后漏判。
	// 无名预设会被 NormalizeSearchPresets 丢弃，无需校验。
	if strict {
		for i := range c.SearchPresets {
			if strings.TrimSpace(c.SearchPresets[i].Name) == "" {
				continue
			}
			if err := ValidateSearchRules(&c.SearchPresets[i].Rules); err != nil {
				return err
			}
		}
	}
	c.SearchPresets = NormalizeSearchPresets(c.SearchPresets)
	// v3.6.0：自定义组合没勾任何类型时退回全部，避免结果页全空且无提示
	if c.MatchMode == MatchModeCustom && len(c.MatchKinds) == 0 {
		c.MatchMode = MatchModeAll
	}
	// v3.10.10（P2-8）：宽松模式逐条跳过坏映射，而不是把整张表清空——
	// 一条手输错误的路径映射不该让其余映射全部失效。
	pm := NormalizePathMapsLenient(c.PathMaps)
	if strict {
		strictPM, err := NormalizePathMaps(c.PathMaps)
		if err != nil {
			return err
		}
		pm = strictPM
	}
	c.PathMaps = pm
	if c.AudioThreshold <= 0 || c.AudioThreshold > 1 {
		c.AudioThreshold = 0.82
	}
	if c.PHashHamming < 0 || c.PHashHamming > 64 {
		c.PHashHamming = 10
	}
	if c.MinSize < 0 {
		c.MinSize = 1
	}
	if c.VideoWorkers < 1 || c.VideoWorkers > 4 {
		c.VideoWorkers = 2
	}
	if c.IntroSeconds < 1 || c.IntroSeconds > 300 {
		c.IntroSeconds = 10
	}
	if c.ImgHamming < 0 || c.ImgHamming > 64 {
		c.ImgHamming = 10
	}
	if c.IgnoreIntroSeconds < 0 || c.IgnoreIntroSeconds > 3600 {
		c.IgnoreIntroSeconds = 0
	}
	if c.IgnoreOutroSeconds < 0 || c.IgnoreOutroSeconds > 3600 {
		c.IgnoreOutroSeconds = 0
	}
	c.AudioWindowSeconds = normalizeAudioWindow(c.AudioWindowSeconds)
	// v4.6.2（I1）：full_rescan_hours 必须钳在 [0, 8760]（一年）。
	// 旧实现完全不校验：hours > 2562047 时 time.Duration(hours)*time.Hour 溢出为负数，
	// engine 的 time.NewTicker 直接 panic；坏值已经落盘，于是每次启动都崩，
	// 用户只能手改 config.json 才能启动。0 表示关闭，保持合法。
	if c.FullRescanHours < 0 || c.FullRescanHours > maxFullRescanHours {
		if strict {
			return fmt.Errorf("full_rescan_hours 必须在 0–%d 之间（0 表示关闭定时重扫）", maxFullRescanHours)
		}
		c.FullRescanHours = clampInt(c.FullRescanHours, 1, 0, maxFullRescanHours)
	}
	// v4.6.2（I2）：改名撤销预算限定 [1, 1440] 分钟。旧实现无校验，
	// 0/负数在 engine 里被当成「用兜底 4 小时」，>1440 会被静默截到 24 小时，
	// 两种都与界面显示的值不一致，用户看到的设置是假的。
	// 0 按「未设」处理（与 hardlink_policy / unify_ext 的空值约定一致）：
	// 零值 Config 在严格模式下也必须合法，否则每个只关心单个字段的调用点都要先填满全部字段。
	if c.RenameUndoMinutes == 0 {
		c.RenameUndoMinutes = defaultRenameUndoMinutes
	} else if c.RenameUndoMinutes < 1 || c.RenameUndoMinutes > maxRenameUndoMinutes {
		if strict {
			return fmt.Errorf("rename_undo_minutes 必须在 1–%d 之间（分钟）", maxRenameUndoMinutes)
		}
		c.RenameUndoMinutes = defaultRenameUndoMinutes
	}
	// v4.6.2（I2）：同族扩展名归一开关只接受 off / jpg / jpeg，空串等价 off。
	// health.CheckExt 收到未知值不会报错，只是「一个族都不归一」，表现为开关静默失效。
	switch strings.TrimSpace(c.UnifyExt) {
	case "":
		c.UnifyExt = "off"
	case "off", "jpg", "jpeg":
		c.UnifyExt = strings.TrimSpace(c.UnifyExt)
	default:
		if strict {
			return fmt.Errorf("unify_ext 只能是 off / jpg / jpeg")
		}
		c.UnifyExt = "off"
	}
	// v4.6.2（I2）：监听地址必须是 host:port 或 :port，端口 1–65535；空串表示未设。
	// 宽松模式（Load）只放行不改写：坏地址让 http.ListenAndServe 自己报错，
	// 静默改端口会让「界面显示 18898、实际监听 8898」这类错位无从排查。
	if strict {
		if err := validateAddr(c.Addr); err != nil {
			return err
		}
	}
	c.MemBudgetMB = clampInt(c.MemBudgetMB, 0, 64, 65536)
	c.SearchMemLimitMB = clampInt(c.SearchMemLimitMB, 0, 64, 4096)
	c.ThumbCacheMaxMB = clampInt(c.ThumbCacheMaxMB, 0, 64, 4096)
	c.TempPatterns = health.SanitizeTempPatterns(c.TempPatterns)
	c.NoiseWords = fname.SanitizeNoiseWords(c.NoiseWords)
	switch c.VideoDensity {
	case "low", "medium", "high":
	default:
		c.VideoDensity = "medium"
	}
	// v4.6.0：硬链接策略只接受 skip / allow，空值按默认 skip 处理。
	// 严格模式（设置页保存）对非法值直接报错；宽松模式（Load）只回退 skip，
	// 不因一条旧配置拒绝启动。
	switch c.HardlinkPolicy {
	case "":
		c.HardlinkPolicy = "skip"
	case "skip", "allow":
	default:
		if strict {
			return fmt.Errorf("hardlink_policy 只能是 skip 或 allow")
		}
		c.HardlinkPolicy = "skip"
	}
	// v3.3.0：AI 连接器只接受 http/https 地址；非法地址直接清空并关闭，
	// 避免保存后在请求时才发现不可用。模型名留空回退默认值。
	c.AIEndpoint = strings.TrimRight(strings.TrimSpace(c.AIEndpoint), "/")
	if c.AIEndpoint != "" {
		u, err := url.Parse(c.AIEndpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			// v4.6.12：宽松模式（Load）只清 endpoint，不再连带把用户已开启的
			// AI 连接器关掉并落盘——否则坏 endpoint 会让开关每次重启被静默重置。
			c.AIEndpoint = ""
		}
	}
	c.AIModel = strings.TrimSpace(c.AIModel)
	if c.AIModel == "" {
		c.AIModel = "llama3.2"
	}
	return nil
}
