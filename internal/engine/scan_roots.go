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
)

// Volumes 返回参与扫描的卷列表。
func (e *Engine) Volumes() []string {
	c := e.cfg.Get()
	if len(c.Volumes) > 0 {
		return cleanVolumes(c.Volumes)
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
