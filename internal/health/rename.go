// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package health

import (
	"path/filepath"
	"strings"
	"time"
)

// BuildExtTarget 依据扩展名检测结论生成完整目标文件名（v4.2.0）。
//
// 与 BuildTarget 的差别：多重扩展名要连主干里残留的已知扩展名一起剥掉，
// 而 BuildTarget 只换最后一个扩展名（video.mp4.avi → video.mp4.mp4）。
// 检测阶段已经把目标名算进 ExtFinding.FixName，这里只做存在性判断。
//
// 返回 false 表示没有可执行的目标（内容无法识别、目标与原名相同等）。
func BuildExtTarget(f ExtFinding) (string, bool) {
	if f.FixName == "" {
		return "", false
	}
	return f.FixName, true
}

// BuildTarget 依据检测结论生成修正后的文件名（不含目录）。
//
// 返回 false 表示不需要改动或无法给出安全的目标名——重命名是破坏性操作，
// 宁可不动，也不要在信息不足时猜一个名字。
func BuildTarget(kind Kind, name, suggestExt string, opt NameOptions) (string, bool) {
	switch kind {
	case KindExt:
		if suggestExt == "" {
			return "", false
		}
		// 扩展名检测只换最后一个扩展名，主干原样保留。
		// video.mp4.avi → video.mp4.png 这类多重扩展名的情况，
		// 主干里的 mp4 属于名不副实但无法判断用户意图，不动它。
		base := strings.TrimSuffix(name, filepath.Ext(name))
		if base == "" {
			return "", false
		}
		target := base + "." + strings.ToLower(suggestExt)
		if target == name {
			return "", false
		}
		return target, true

	case KindName:
		target := NormalizeName(name, opt)
		if target == "" || target == name {
			return "", false
		}
		return target, true
	}
	return "", false
}

// UniquePath 在目标已存在时追加 _1、_2 等后缀，绝不覆盖。
//
// exists 由调用方提供，便于测试与在真实文件系统上做原子性更好的判断。
func UniquePath(dir, name string, exists func(string) bool) string {
	candidate := filepath.Join(dir, name)
	if !exists(candidate) {
		return candidate
	}
	base := strings.TrimSuffix(name, filepath.Ext(name))
	ext := filepath.Ext(name)
	for i := 1; i <= 999; i++ {
		candidate = filepath.Join(dir, base+"_"+itoa(i)+ext)
		if !exists(candidate) {
			return candidate
		}
	}
	// v4.6.34：退化名也必须过 exists——此前直接返回 _999_dup，该名已存在时
	// 会被 rename 覆盖（planHealthRenames 的 used map 也不含它，两个文件
	// 可能都算出同一个退化名）。
	for i := 1; i <= 999; i++ {
		candidate = filepath.Join(dir, base+"_999_dup_"+itoa(i)+ext)
		if !exists(candidate) {
			return candidate
		}
	}
	// 兜底：再撞就用纳秒时间戳（同一纳秒内不可能有两个文件同时改名）。
	return filepath.Join(dir, base+"_999_dup_"+itoa(int(time.Now().UnixNano()%1_000_000_000))+ext)
}

// itoa 是极简的正整数转字符串，避免为几个字符引入 strconv 之外的分支。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [4]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
