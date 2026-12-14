// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

// Package phash 提供感知哈希（dHash）的基础运算，供视频与图片指纹共用。
// 图片方向哈希、旋转与镜像的矩阵级处理见 internal/photo。
package phash

import "math"

// DHash 从 9x8 灰度图计算差异哈希（64 位）。
// 行主序 gray[r*9+c]，比较相邻列亮度得 64 位水平梯度。
func DHash(gray []byte) uint64 {
	if len(gray) < 9*8 {
		return 0
	}
	var h uint64
	for r := 0; r < 8; r++ {
		for c := 0; c < 8; c++ {
			if gray[r*9+c] > gray[r*9+c+1] {
				h |= 1 << bitIndex(r, c)
			}
		}
	}
	return h
}

// bitIndex 把 0..7 的行列坐标换成 0..63 的比特位。
//
// 单独抽出来是为了让「取值范围」显式可见：gosec 的 G115 看到裸的
// `uint(r*8+c)` 会报整数溢出转换（它无法证明 r、c 非负）；收进这里之后
// 只需在函数内做一次无符号转换，调用点全是 uint。
func bitIndex(r, c int) uint {
	// r、c 由调用点的循环约束在 0..7，r*8+c 恒为 0..63
	return uint(r*8 + c) // #nosec G115 -- 见上：调用方保证 0..7
}

// Hamming 返回两个 64 位哈希的汉明距离（不同比特数）。
func Hamming(a, b uint64) int {
	d := 0
	v := a ^ b
	for v != 0 {
		v &= v - 1
		d++
	}
	return d
}

// MirrorRowOnly 只逐行反转比特序、不取反（v4.6.41 补）。
// dHash 比特是 A>B：平局（A==B）与 A<B 都写 0，哈希无法区分。
// 翻转图在非平局位置取反、平局位置保持 0——MirrorBits（带取反）在平局
// 位置给出 1（错），MirrorRowOnly 在 A<B 位置给出 0（错）。两种误差互补，
// 比对时两个变体都试、取最小（见 MirrorDistance）。
func MirrorRowOnly(v uint64) uint64 {
	var out uint64
	for r := 0; r < 8; r++ {
		for c := 0; c < 8; c++ {
			if v&(uint64(1)<<bitIndex(r, c)) != 0 {
				out |= 1 << bitIndex(r, 7-c)
			}
		}
	}
	return out
}

// MirrorDistance 两个哈希的镜像感知距离：原值 / 带取反镜像 / 只行反转，
// 三者取最小。单一变体在大面积平局（截图、白底）或大面积 A<B 的图上
// 都会失真，双变体互补。
func MirrorDistance(a, b uint64) int {
	m := Hamming(a, b)
	if d := Hamming(a, MirrorBits(b)); d < m {
		m = d
	}
	if d := Hamming(a, MirrorRowOnly(b)); d < m {
		m = d
	}
	return m
}

// MirrorBits 返回水平翻转图的 dHash：逐行反转比特序后**整体取反**。
// 数学关系：hash(翻转图) = MirrorBits(hash(原图))；对合性是 MirrorBits(MirrorBits(x)) == x。
// v4.6.40：此前漏了取反——「原图 vs 水平翻转图」的汉明距离实测 13–19 而非
// 恒 0，翻转图判不成相似组（漏报方向，文档明示要覆盖的能力）。
// 全程在 uint64 上做位运算，不经过 byte 截断，避免整数溢出转换。
func MirrorBits(v uint64) uint64 {
	var out uint64
	for r := 0; r < 8; r++ {
		for c := 0; c < 8; c++ {
			if v&(uint64(1)<<bitIndex(r, c)) != 0 {
				out |= 1 << bitIndex(r, 7-c)
			}
		}
	}
	return out ^ 0xFFFF_FFFF_FFFF_FFFF
}

// toSigned 把指纹字节按 int8 语义还原为有符号数值，避免 byte -> int8 的溢出转换。
func toSigned(v byte) float64 {
	if v >= 128 {
		return float64(int(v) - 256)
	}
	return float64(int(v))
}

// Cosine 计算两个 int8 指纹（byte 承载）的余弦相似度。
func Cosine(a, b []byte) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := 0; i < len(a); i++ {
		x := toSigned(a[i])
		y := toSigned(b[i])
		dot += x * y
		na += x * x
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
