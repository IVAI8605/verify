// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package fsbrowse

import (
	"context"
	"fmt"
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

// discoverTTL 是授权清单的缓存时长。变量而非常量：单测要把它压短，
// 才能验证「缓存过期时走后台刷新、不阻塞调用方」。
var discoverTTL = 60 * time.Second

var (
	discoverMu     sync.Mutex
	discoverCache  []string
	discoverAt     time.Time
	discoverSource string
	discoverNote   string
	refreshMu      sync.Mutex // 单飞刷新：同一时刻只允许一个查询在跑

	// apiEverOK 记录「本次进程内是否成功拿到过清单」。
	//
	// 为什么需要它（v4.10.7）：环境变量 TRIM_DATA_ACCESSIBLE_PATHS 只在进程启动时注入。
	// 用户撤销授权后如果应用没重启，env 还是旧值；此时 API 一旦失败就回落到旧 env，
	// 等于把「已撤销的目录」又列出来（通传项目实测到同样的形状：飞牛清单为空、
	// 它却按 12-10 的本地缓存继续显示，还真能写）。
	// 规则：API 成功过一次之后，失败就不再回落到 env——要么沿用上次成功的结果（标记来源），
	// 要么如实报「清单暂时不可用」，绝不拿启动时的旧值冒充当前授权。
	apiEverOK  bool
	lastGood   []string
	lastGoodAt time.Time
)

// DiscoverAuthorizedRoots 返回飞牛授权的可访问路径（真实路径，已规范化）。
// 没有授权、或不是飞牛环境（环境变量缺失）时返回空切片——绝不猜测。
func DiscoverAuthorizedRoots() []string {
	roots, _, _ := discoverWithSource(context.Background())
	return roots
}

// discoverWithSource 取授权清单，并告诉调用方「这份清单从哪儿来的」（排障用）。
//
// 顺序：① 宿主开放 API 实时查（用户刚授权就能看到，不用重启应用）
// ② 环境变量 TRIM_DATA_ACCESSIBLE_PATHS（API 不可用时的回退，只在启动时更新）
// ③ 都没有 → 无授权，返回空。任何情况下都不做「可读性探测」。
func discoverWithSource(ctx context.Context) ([]string, string, string) {
	// 快路径：缓存新鲜，直接给。
	discoverMu.Lock()
	cached, src, note, at := discoverCache, discoverSource, discoverNote, discoverAt
	discoverMu.Unlock()
	if time.Since(at) < discoverTTL {
		return cached, src, note
	}

	// 有旧值但过期：立刻返回旧清单，刷新丢到后台。
	//
	// 为什么不能在这里同步查：查宿主 API 是网络 I/O（最长 apiTimeout）。早先把它放在
	// discoverMu 锁内，缓存一过期，所有读清单的请求（状态栏、目录树、概览、每次路径校验）
	// 都排在锁后面干等，界面直接卡住；而旧清单本身完全够用——授权变更晚一两秒生效没关系。
	if !at.IsZero() {
		go refreshAuthorized(context.WithoutCancel(ctx))
		return cached, src, note
	}

	// 冷启动没有旧值可给：只能等一次查询，但用单飞保证 N 个并发请求只查一遍。
	refreshMu.Lock()
	defer refreshMu.Unlock()
	discoverMu.Lock()
	if time.Since(discoverAt) < discoverTTL {
		out, s2, n2 := discoverCache, discoverSource, discoverNote
		discoverMu.Unlock()
		return out, s2, n2
	}
	discoverMu.Unlock() // 关键：查 API 前必须放锁
	doRefreshAuthorized(ctx)
	discoverMu.Lock()
	out, s3, n3 := discoverCache, discoverSource, discoverNote
	discoverMu.Unlock()
	return out, s3, n3
}

// refreshAuthorized 后台刷新授权清单；已有刷新在跑就跳过（不排队）。
func refreshAuthorized(ctx context.Context) {
	if !refreshMu.TryLock() {
		return
	}
	defer refreshMu.Unlock()
	discoverMu.Lock()
	fresh := time.Since(discoverAt) < discoverTTL
	discoverMu.Unlock()
	if fresh {
		return
	}
	doRefreshAuthorized(ctx)
}

// doRefreshAuthorized 真正执行一次查询并写缓存。**调用方不得持有 discoverMu**。
func doRefreshAuthorized(ctx context.Context) {
	paths, err := querySharedAccessibleFolders(ctx)

	discoverMu.Lock()
	everOK, prev, prevAt := apiEverOK, lastGood, lastGoodAt
	discoverMu.Unlock()

	var cleaned []string
	source, note := "api", ""
	switch {
	case err == nil:
		// 成功：空结果也是权威答案（「现在确实一个都没授权」），不回落任何旧值
		cleaned = cleanAuthorized(paths)
		discoverMu.Lock()
		apiEverOK = true
		lastGood, lastGoodAt = cleaned, time.Now()
		discoverMu.Unlock()

	case everOK:
		// 曾经成功过、这次失败：不回落到启动时的 env（那可能是撤销前的旧值）。
		// 沿用上次成功的结果并标注来源，界面读得到、写操作仍由内核 ACL 把关。
		cleaned = prev
		source, note = "api-stale", err.Error()
		if !prevAt.IsZero() {
			note += fmt.Sprintf("（沿用 %s 查到的清单）", prevAt.Format("2006-01-02 15:04:05"))
		}

	default:
		// 从未成功过（老实例没有 token 等）：仍然用 env 兜底，与旧行为一致
		cleaned = cleanAuthorized(parseAuthorizedPaths(os.Getenv("TRIM_DATA_ACCESSIBLE_PATHS")))
		source, note = "env", err.Error()
	}

	discoverMu.Lock()
	discoverCache, discoverSource, discoverNote, discoverAt = cleaned, source, note, time.Now()
	discoverMu.Unlock()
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
	return cleanAuthorized(strings.Split(raw, ":"))
}

// cleanAuthorized 把 API 或环境变量给的清单规范化：去空白、去重、只留真实存在的目录。
func cleanAuthorized(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, part := range in {
		p := strings.TrimSpace(part)
		if p == "" || !strings.HasPrefix(p, "/") {
			continue
		}
		p = filepath.Clean(p)
		if seen[p] {
			continue
		}
		seen[p] = true
		// #nosec G703 -- p 来自飞牛授权清单/环境变量，不是请求拼接；这里只判存在性
		if st, err := os.Stat(p); err != nil || !st.IsDir() {
			continue
		}
		out = append(out, p)
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil
	}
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
	roots, source, note := discoverWithSource(context.Background())
	resp := map[string]any{
		"env":        raw,
		"authorized": roots,
		"source":     source,
		"note":       note,
	}
	if roots == nil {
		resp["authorized"] = []string{}
	}
	return resp
}
