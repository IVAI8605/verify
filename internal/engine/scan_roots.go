// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

// 本文件集中「扫描根 / 受管卷」的判定（v4.9.8）。从 engine.go 拆出来，
// 一是这段语义改过一次（空配置不再回退全盘），值得单独成篇；
// 二是 engine.go 已到体量红线（G63），新增代码不该继续往里堆。

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"verify/internal/applog"
	"verify/internal/fsbrowse"
)

// Volumes 返回参与扫描的卷列表。
//
// v4.9.17：飞牛上再叠一道「必须在官方授权清单内」的过滤。理由与 fsbrowse 的授权发现一致——
// 「能读」不等于「已授权」，而扫描就是把目录读一遍。未授权的配置项留着只会让扫描报 EACCES，
// 用户看到的却是一堆莫名其妙失败的目录（2026-12-14 真机：应用设置里暂无授权记录）。
func (e *Engine) Volumes() []string {
	c := e.cfg.Get()
	if len(c.Volumes) > 0 {
		return e.authorizedOnly(cleanVolumes(c.Volumes))
	}
	// v1.30.1：统一 VERIFY_ 前缀；DUP_CLEAN_ 为改名前的旧前缀，继续兼容
	env := os.Getenv("VERIFY_SCAN_ROOTS")
	if env == "" {
		env = os.Getenv("DUP_CLEAN_SCAN_ROOTS")
	}
	if env != "" {
		return cleanVolumes(strings.Split(env, string(os.PathListSeparator)))
	}
	// v4.9.8（D-06）：空配置不再回退到 /vol*。
	//
	// 旧实现把「没配置扫描目录」当成「自动发现全部卷」，于是一个全新安装、
	// 一个「用户刚清空扫描目录」都会退化成扫全盘。实测（2026-12-11）索引从 194
	// 涨到 1382，多出来的是 /vol02 —— 那不是飞牛存储卷，而是系统盘根目录下的
	// 普通目录（755/777，任何用户可读），连授权都不需要就被当成了受管卷。
	//
	// 现在语义只有一条：扫描目录 = 用户配置的目录。没配置就没有扫描根，
	// 由调用方提示「请先添加扫描目录」（扫描/健康/体检入口都已加同样的判断）。
	return nil
}

// authorizedOnly 在飞牛平台上把不在授权清单内的目录剔掉；非飞牛环境原样返回。
//
// 只对「用户配置的扫描目录」做过滤，因为扫描就是把这些目录读一遍；
// 未授权的目录读不了，留着只会让用户在扫描结果里看到一堆 EACCES。
func (e *Engine) authorizedOnly(vols []string) []string {
	if !fsbrowse.UnderFnOS() {
		return vols
	}
	out := make([]string, 0, len(vols))
	for _, v := range vols {
		if fsbrowse.UnderAuthorized(v) {
			out = append(out, v)
			continue
		}
		applog.Warn("扫描目录不在飞牛授权范围内，已跳过：%s（先到「系统设置 → 应用 → 查重助手」授权）", v)
	}
	return out
}

// AccessRoots 是「文件访问」的合法根集合：扫描目录 ∪ 飞牛授权目录。
//
// 为什么不能直接用 Volumes()：Volumes() 是**扫描**语义——没配置扫描目录就是空集
// （v4.9.8 D-06 故意的，防止空配置退化成扫全盘）。但文件访问不该受这个限制：
// 用户刚在飞牛里授权了 /vol6/1000/x、还没添加扫描目录时，那个目录里的文件本该能预览、
// 能生成缩略图。用 Volumes() 判定就会把已授权目录一起判死，raw/thumb/preview 全 400
// （2026-12-14 走查 #20 实测踩到）。
//
// 非飞牛环境没有授权概念，直接等同 Volumes()。
func (e *Engine) AccessRoots() []string {
	if !fsbrowse.UnderFnOS() {
		return e.Volumes()
	}
	vols := e.Volumes()
	roots := fsbrowse.DiscoverAuthorizedRoots()
	if len(roots) == 0 {
		return vols
	}
	seen := make(map[string]bool, len(vols)+len(roots))
	out := make([]string, 0, len(vols)+len(roots))
	for _, v := range append(append([]string{}, vols...), roots...) {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func cleanVolumes(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		if st, err := os.Stat(v); err != nil || !st.IsDir() { // #nosec G703 -- v 来自 DUP_CLEAN_SCAN_ROOTS 或 /vol* 通配，均在受管卷范围内
			continue
		}
		seen[v] = true
		out = append(out, filepath.Clean(v))
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// errNoScanRoots 是「还没有配置扫描目录」的统一错误（v4.9.8 / D-06）。
// 扫描、健康检测、索引体检都用同一句话，避免各处口径不一致。
var errNoScanRoots = fmt.Errorf("还没有扫描目录：请先到「设置 → 路径与安全」添加要扫描的文件夹（飞牛只允许读被授权过的目录，先在「系统设置 → 应用 → 查重助手」授权）")
