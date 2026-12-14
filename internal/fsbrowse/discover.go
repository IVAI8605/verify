// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package fsbrowse

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// 授权目录的唯一真源：飞牛注入的环境变量 TRIM_DATA_ACCESSIBLE_PATHS。
//
// 官方文档（环境变量 › 网络和资源）：「用户授权的可访问路径，多个路径使用 : 分隔」。
//
// 为什么不再用「可读性探测」（v1.41.3–v4.9.16 的旧实现）：它枚举 /fs/<uid>/ftp 的共享名，
// 再判断应用能不能读，把「能读」当成「已授权」。但这两件事不等价——trimacl 对同组/管理员
// 仍可能放行，未授权的共享照样可读。2026-12-14 用户截图坐实：飞牛应用设置里「暂无授权记录」，
// 应用内却列出 3 个目录。可读是「操作系统允许」，授权是「用户点过头」，后者只能从官方清单读。
//
// 授权变化时飞牛会重启应用（实测：撤掉授权后进程环境变量即变空），所以启动时读一次就够；
// 缓存只是为了让同一进程内的多次请求不必重复解析。

const discoverTTL = 60 * time.Second

var (
	discoverMu    sync.Mutex
	discoverCache []string
	discoverAt    time.Time
)

// DiscoverAuthorizedRoots 返回飞牛授权的可访问路径（真实路径，已规范化）。
// 没有授权、或不是飞牛环境（环境变量缺失）时返回空切片——绝不猜测。
func DiscoverAuthorizedRoots() []string {
	discoverMu.Lock()
	defer discoverMu.Unlock()
	if time.Since(discoverAt) < discoverTTL {
		return discoverCache
	}
	discoverCache = parseAuthorizedPaths(os.Getenv("TRIM_DATA_ACCESSIBLE_PATHS"))
	discoverAt = time.Now()
	return discoverCache
}

// UnderFnOS 判断是否运行在飞牛平台（应用用户启动时必然带 TRIM_UID）。
//
// 用途：只有在飞牛上才用「官方授权清单」硬性过滤；本地开发 / 单测没有这套环境变量，
// 继续按配置走，否则开发机上一个目录都放不进来。
func UnderFnOS() bool { return strings.TrimSpace(os.Getenv("TRIM_UID")) != "" }

// ResetDiscoverCache 清掉缓存（设置页「刷新目录树」、目录弹窗进入口时调用）。
func ResetDiscoverCache() {
	discoverMu.Lock()
	discoverCache = nil
	discoverAt = time.Time{}
	discoverMu.Unlock()
}

// parseAuthorizedPaths 解析官方清单：冒号分隔 → 规范化 → 去重 → 只留真实存在的目录。
//
// 只留存在的目录：授权被撤销后环境变量要到应用重启才更新，期间残留的死路径会让用户
// 点进去只看到「打不开」；隐藏掉更诚实（真机实测：撤权后进程里仍是旧值）。
func parseAuthorizedPaths(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, 4)
	for _, part := range strings.Split(raw, ":") {
		p := strings.TrimSpace(part)
		if p == "" || !strings.HasPrefix(p, "/") {
			continue
		}
		p = filepath.Clean(p)
		if seen[p] {
			continue
		}
		seen[p] = true
		st, err := os.Stat(p)
		if err != nil || !st.IsDir() {
			continue
		}
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// UnderAuthorized 判断路径是否等于某个授权目录，或位于其下（按目录边界，防 /a/bc 冒充 /a/b）。
func UnderAuthorized(p string) bool {
	roots := DiscoverAuthorizedRoots()
	if len(roots) == 0 {
		return false
	}
	p = filepath.Clean(p)
	for _, r := range roots {
		if p == r || strings.HasPrefix(p, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// Diagnose 供 GET /api/diag/authz 排障：只暴露真源与解析结果，不做任何探测。
func Diagnose() map[string]any {
	raw := strings.TrimSpace(os.Getenv("TRIM_DATA_ACCESSIBLE_PATHS"))
	roots := DiscoverAuthorizedRoots()
	resp := map[string]any{
		"env":        raw,
		"authorized": roots,
		"source":     "TRIM_DATA_ACCESSIBLE_PATHS",
	}
	if roots == nil {
		resp["authorized"] = []string{}
	}
	return resp
}
