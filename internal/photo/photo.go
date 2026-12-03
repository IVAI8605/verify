// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

// Package photo 为静态图片计算 4 方向 dHash 感知指纹，供相似图片查重使用。
//
// 安全模型（x/image 官方建议）：先 DecodeConfig 校验尺寸再 Decode，
// 防止超大声明尺寸的图片在解码阶段吃掉数 GB 内存。
// 格式按文件内容自动识别（标准库与 x/image 的 init 注册），
// 不信任扩展名；无法解码的格式（HEIC/AVIF 等）返回错误由调用方记 img_error。
package photo

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/gif"
	_ "image/jpeg" // 注册 JPEG 解码器
	_ "image/png"  // 注册 PNG 解码器
	"io"
	"math/bits"
	"os"

	_ "golang.org/x/image/bmp"  // 注册 BMP 解码器
	_ "golang.org/x/image/tiff" // 注册 TIFF 解码器
	_ "golang.org/x/image/webp" // 注册 WebP（静态）解码器

	"golang.org/x/image/draw"

	"verify/internal/phash"
)

// MaxPixels 是单张图片参与指纹计算的最大像素数（约 10000×10000）。
// 超过即视为解码炸弹风险，跳过并记 img_error。
const MaxPixels = 100_000_000

// maxDecodeBytes 是单张图片允许解码的原始字节上限（512MB）。
// MaxPixels 只约束文件头**声明**的尺寸；声明 10×10 实际 600MB 的 PNG、
// 或 800MB 未压缩 TIFF，Decode 仍会把整份数据读进内存。这里按真实文件大小兜住。
const maxDecodeBytes = 512 << 20

// MaxDecodeBytes 导出同一上限，供健康检测等其它包复用，避免各自写死。
const MaxDecodeBytes = maxDecodeBytes

// grayW/grayH 是灰度采样尺寸：dHash 输入 9×8，为支持 4 方向旋转多采样一行/列到 9×9。
const (
	grayW = 9
	grayH = 9
)

// FP 是一张图片的指纹：4 个方向（0°/90°/180°/270°）的 dHash 与原始尺寸。
type FP struct {
	Hashes [4]uint64
	W      int
	H      int
}

// Distance 计算两张图 4 方向指纹的最小汉明距离。
// 比对同时考虑对方的水平镜像形态（位运算现场变换，不占存储），
// 因此「原图 vs 水平翻转」与「原图 vs 旋转」都能得到小距离。
func Distance(a, b [4]uint64) int {
	md := 64
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			if d := phash.Hamming(a[i], b[j]); d < md {
				md = d
			}
			// v4.6.41：镜像分支双变体——平局位置 MirrorBits 给 1（错）、
			// A<B 位置 MirrorRowOnly 给 0（错），互补取最小。
			if d := phash.MirrorDistance(a[i], b[j]); d < md {
				md = d
			}
		}
	}
	return md
}

// ErrLowInfo 表示图片信息量过低，dHash 塌缩为全 0/全 1 常量，
// 与任何其他塌缩图的距离都≈0——把它们判相似会混入「构图完全不同」的图，
// 造成误删风险（审查 C-2）。此类图片不参与相似聚类，由调用方记 img_error。
// 注意判定对象是**哈希熵**而非灰度级数：棋盘格只有 2 个灰度级但梯度丰富，
// dHash 正常；纯色图灰度级少且无梯度，4 方向哈希全为常量。
var ErrLowInfo = errors.New("低信息量图片（纯色或近纯色），不参与相似比对")

// Fingerprint 计算图片指纹。调用方负责控制并发（解码大图内存开销显著）。
func Fingerprint(path string) (FP, error) {
	var fp FP
	f, err := os.Open(path) // #nosec G304 -- 路径来自扫描索引而非用户请求
	if err != nil {
		return fp, err
	}
	defer func() { _ = f.Close() }()

	// v4.6.x（C2）：先看真实文件大小。DecodeConfig 只读文件头声明的尺寸，
	// 声明 10×10 实际 600MB 的图片能骗过 MaxPixels，但绝不该把 600MB 读进内存。
	if fi, statErr := f.Stat(); statErr == nil && fi.Size() > maxDecodeBytes {
		return fp, fmt.Errorf("图片文件 %d 字节超过解码上限 %d 字节，跳过", fi.Size(), maxDecodeBytes)
	}

	// 先 DecodeConfig 拿真实尺寸，超限直接拒绝，避免 Decode 吃内存。
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return fp, fmt.Errorf("无法识别的图片格式: %w", err)
	}
	fp.W, fp.H = cfg.Width, cfg.Height
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return fp, fmt.Errorf("非法图片尺寸 %dx%d", cfg.Width, cfg.Height)
	}
	if int64(cfg.Width)*int64(cfg.Height) > MaxPixels {
		return fp, fmt.Errorf("图片尺寸 %dx%d 超过 %d 像素上限，跳过", cfg.Width, cfg.Height, MaxPixels)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fp, err
	}

	img, err := decodeAnimationSafe(f)
	if err != nil {
		return fp, err
	}
	if img == nil {
		return fp, fmt.Errorf("动画图片不支持指纹计算")
	}

	gray := toGray(img, grayW, grayH)
	fp.Hashes = fourWayHashes(gray)
	// 信息量守卫（审查 C-2）：4 方向哈希全部塌缩（全 0 或全 1）的图无区分能力
	if lowInformationHashes(fp.Hashes) {
		return fp, ErrLowInfo
	}
	return fp, nil
}

// lowInformationHashes 判断 4 方向哈希是否全部塌缩：
// 每个方向哈希的 popcount 都为 0 或 64（无任何梯度信息）。
func lowInformationHashes(hs [4]uint64) bool {
	// v4.6.23：至少要 3 个方向有熵。此前只在「四个方向全塌缩」时才拒绝，
	// 而 Distance 取 4×4×2 的最小值——两张各自某一方向退化的图（如横向条纹，
	// 正向与 180° 都是 0）汉明距离恒为 0，会被判成极相似而误并组。
	informative := 0
	for _, h := range hs {
		c := bits.OnesCount64(h)
		if c != 0 && c != 64 {
			informative++
		}
	}
	return informative < 3
}

// gifFrameCount 只走 GIF 块结构数图像描述块数量，不解码任何像素。
// 结构：头(6) + 逻辑屏幕(7) + [全局调色板] + 若干块；0x21 是扩展块（带子块链），
// 0x2C 是图像描述块（后跟局部调色板与 LZW 数据子块），0x3B 结束。
func gifFrameCount(data []byte) int {
	if len(data) < 13 || string(data[:3]) != "GIF" {
		return 0
	}
	p := 13
	if data[10]&0x80 != 0 { // 全局调色板标志
		p += 3 * (1 << ((data[10] & 0x07) + 1))
	}
	skipSubBlocks := func(i int) int {
		for i < len(data) {
			n := int(data[i])
			i++
			if n == 0 {
				return i
			}
			i += n
		}
		return i
	}
	frames := 0
	for p < len(data) {
		switch data[p] {
		case 0x3B: // trailer
			return frames
		case 0x21: // 扩展块：标签 + 子块链
			if p+1 >= len(data) {
				return frames
			}
			p = skipSubBlocks(p + 2)
		case 0x2C: // 图像描述块
			frames++
			if frames > 1 {
				return frames
			}
			if p+10 > len(data) {
				return frames
			}
			flags := data[p+9]
			p += 10
			if flags&0x80 != 0 { // 局部调色板
				p += 3 * (1 << ((flags & 0x07) + 1))
			}
			p++ // LZW 最小码长
			p = skipSubBlocks(p)
		default:
			return frames
		}
	}
	return frames
}

// decodeAnimationSafe 解码图片；动画 GIF 返回 (nil, nil) 由调用方按不支持处理。
// 动画 WebP 在 x/image/webp 直接报错，同样归入不支持。
func decodeAnimationSafe(f *os.File) (image.Image, error) {
	// 防御性第二道：即便 Stat 与声明尺寸都通过，也限制实际读入的字节数。
	data, err := io.ReadAll(io.LimitReader(f, maxDecodeBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxDecodeBytes {
		return nil, fmt.Errorf("图片数据超过解码上限 %d 字节，跳过", maxDecodeBytes)
	}
	// GIF 需要显式判帧数：Decode 只取首帧，动画图首帧与大量截图误判相似，整类跳过。
	if _, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && format == "gif" {
		// v4.6.23：不要用 DecodeAll 数帧。它会把每一帧都解出来常驻内存，
		// 帧数完全不受 maxDecodeBytes 约束（纯色整屏帧的 LZW 只有几十 KB）——
		// 10000×10000 屏幕 + 100 帧的小文件就能分配 ~10GB，直接把进程打爆。
		// 这里只按块头数图像描述块（0x2C），全程不解 LZW，内存 O(1)。
		if gifFrameCount(data) > 1 {
			return nil, nil
		}
		g, err := gif.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("无法解码: %w", err)
		}
		return g, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		// 动画 WebP 等解码器直接报错；区分不出来源，统一归为不支持。
		return nil, fmt.Errorf("无法解码: %w", err)
	}
	return img, nil
}

// toGray 把任意图像缩放为 w×h 的 8 位灰度阵（行主序）。
// 使用 ApproxBiLinear：感知哈希对精度不敏感，速度优先。
func toGray(img image.Image, w, h int) []byte {
	dst := image.NewGray(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	return dst.Pix[:w*h]
}

// fourWayHashes 从 9×9 灰度阵计算 0°/90°/180°/270° 四个方向的 dHash。
// 全部在 9×9 小矩阵上做转置/翻转，零额外解码与缩放开销。
func fourWayHashes(gray []byte) [4]uint64 {
	// d0 用左上 9×8 子阵（标准 dHash 输入）。
	g0 := make([]byte, 9*8)
	for r := 0; r < 8; r++ {
		copy(g0[r*9:(r+1)*9], gray[r*grayW:(r+1)*grayW])
	}
	// 90°：转置阵（行主序 grayT[c*9+r] = gray[r*9+c]）。
	g90 := make([]byte, 9*9)
	for r := 0; r < 9; r++ {
		for c := 0; c < 9; c++ {
			g90[c*9+r] = gray[r*9+c]
		}
	}
	// 180°：中心对称。
	g180 := make([]byte, 9*9)
	for r := 0; r < 9; r++ {
		for c := 0; c < 9; c++ {
			g180[r*9+c] = gray[(8-r)*9+(8-c)]
		}
	}
	// 270°：转置 + 中心对称。
	g270 := make([]byte, 9*9)
	for r := 0; r < 9; r++ {
		for c := 0; c < 9; c++ {
			g270[r*9+c] = g90[(8-r)*9+(8-c)]
		}
	}
	return [4]uint64{
		phash.DHash(g0),
		phash.DHash(g90[:9*8]),
		phash.DHash(g180[:9*8]),
		phash.DHash(g270[:9*8]),
	}
}
