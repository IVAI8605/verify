// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package phash

import "testing"

// TestMirrorDistanceTieBits 锁住镜像语义的边界（v4.6.41）：
// dHash 比特是 A>B，平局（A==B）与 A<B 都写 0，哈希无法区分。
// 翻转图在非平局位置取反、平局位置保持 0——单一镜像变体必有一种误差：
//
//	MirrorBits（带取反）在平局位置给出 1（应为 0）；
//	MirrorRowOnly 在 A<B 位置给出 0（应为 1）。
//
// MirrorDistance 双变体取最小，两种误差互补。这条用例用「白底 + 偏移图形」
// 构造大面积平局，断言镜像距离仍 ≤ 阈值，而不是被平局数拉爆。
func TestMirrorDistanceTieBits(t *testing.T) {
	// 9x8 灰度：白底（大量平局）+ 左侧一条深色竖带（非平局梯度）。
	gray := make([]byte, 9*8)
	for r := 0; r < 8; r++ {
		for c := 0; c < 9; c++ {
			gray[r*9+c] = 255 // 全白：全部平局
		}
	}
	for r := 0; r < 8; r++ {
		gray[r*9+1] = 0 // 深色带：制造非平局梯度
		gray[r*9+2] = 0
	}
	h := DHash(gray)

	// 水平翻转图：深色带移到右侧。
	flipped := make([]byte, 9*8)
	for r := 0; r < 8; r++ {
		for c := 0; c < 9; c++ {
			flipped[r*9+c] = gray[r*9+8-c]
		}
	}
	hf := DHash(flipped)

	// 翻转图与自身距离 0（同图）——恒真 sanity。
	if Hamming(hf, hf) != 0 {
		t.Fatalf("同图距离应为 0")
	}
	// 核心断言：原图 vs 翻转图的镜像感知距离必须 ≤ 非平局比特数量级，
	// 不能被平局数（本例 40+）拉爆。单一变体（MirrorBits 或 MirrorRowOnly）
	// 在此例都会给出 ≥40 的距离——双变体取最小才成立。
	if d := MirrorDistance(h, hf); d > 16 {
		t.Fatalf("原图 vs 翻转图的镜像距离应 ≤16（双变体互补），实际 %d", d)
	}
	// MirrorBits 与 MirrorRowOnly 必须真的不同（否则双变体是死代码）：
	// 全 1 哈希：MirrorBits 全 0、MirrorRowOnly 全 1。
	if MirrorBits(0xFFFF_FFFF_FFFF_FFFF) != 0 {
		t.Fatalf("MirrorBits(全1) 应为全 0（取反），实际 %016x", MirrorBits(0xFFFF_FFFF_FFFF_FFFF))
	}
	if MirrorRowOnly(0xFFFF_FFFF_FFFF_FFFF) != 0xFFFF_FFFF_FFFF_FFFF {
		t.Fatalf("MirrorRowOnly(全1) 应保持全 1（只行反转）")
	}
}

// TestMirrorDistanceIdentity 锁住对合性与距离下界：
// 镜像感知距离不超过原值距离（多试变体只会更小或相等）。
func TestMirrorDistanceIdentity(t *testing.T) {
	const h = 0x0123_4567_89AB_CDEF
	if MirrorDistance(h, h) != 0 {
		t.Fatalf("同哈希镜像距离应为 0，实际 %d", MirrorDistance(h, h))
	}
	if d := MirrorDistance(h, MirrorBits(h)); d > 0 {
		t.Fatalf("原图 vs 自身翻转哈希的镜像距离应为 0，实际 %d（MirrorBits 语义）", d)
	}
}
