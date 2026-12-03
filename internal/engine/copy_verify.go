// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"lukechampine.com/blake3"

	"verify/internal/applog"
	"verify/internal/hashx"
)

// 跨卷移动（v4.2.0，2026-11-25 建议 6）。
//
// 背景：应用内的 MoveFiles / MoveDir 原先只做同卷 os.Rename，跨卷直接拒绝，
// 本次手工把 68GB 文件搬到另一个卷只能绕到系统层。这里补上跨卷降级：
//   复制（写入目标卷）→ 校验（大小 + BLAKE3 全量哈希）→ 删源
// 顺序刻意是「先完全复制并校验成功，才删源」——trim-cli 那次事故正是
// 跨卷 mv 失败时把源删了只留半截副本，这个顺序保证任何一步失败源文件都还在。

// copyBufSize 是跨卷复制的读写缓冲。
const copyBufSize = 1 << 20

// moveFileAcross 把 src 移到 dst：同卷走原子 rename，跨卷自动降级为复制+校验+删源。
// 目标已存在时一律失败（绝不覆盖），与 renameNoOverwrite 语义一致。
func moveFileAcross(src, dst string) error {
	err := renameNoOverwrite(src, dst)
	if err == nil {
		return nil
	}
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	return copyFileVerified(src, dst, true)
}

// moveDirAcross 把目录整体移到 dst：同卷 rename，跨卷递归复制+校验+删源。
func moveDirAcross(src, dst string) error {
	err := renameNoOverwrite(src, dst)
	if err == nil {
		return nil
	}
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	return copyTreeVerified(src, dst)
}

// copyFileVerified 复制单个文件并校验；removeSrc 为真时校验通过后删除源文件。
//
// 校验用「复制时对源字节流做 BLAKE3」+「重读目标文件做 BLAKE3」两份一致，
// 只多读一遍目标文件，不重复读源，68GB 文件也只需一次源读 + 一次目的读。
func copyFileVerified(src, dst string, removeSrc bool) error {
	sfi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !sfi.Mode().IsRegular() {
		return errors.New("源不是普通文件，无法跨卷复制")
	}
	if err := ensureFreeSpace(filepath.Dir(dst), sfi.Size()); err != nil {
		return err
	}
	in, err := os.Open(src) // #nosec G304 -- 路径来自索引/请求校验后的受管卷路径
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, sfi.Mode().Perm())
	if err != nil {
		return err
	}
	hasher := blake3.New(32, nil)
	buf := make([]byte, copyBufSize)
	n, copyErr := io.CopyBuffer(io.MultiWriter(out, hasher), in, buf)
	cleanup := func() { _ = os.Remove(dst) }
	if copyErr != nil {
		_ = out.Close()
		cleanup()
		return fmt.Errorf("复制到目标卷失败：%w", copyErr)
	}
	// v4.2.1（审查修复 H2）：删源前必须把目标数据真正落盘。
	// 下面 hashx.FullHash 读回的是页缓存，校验通过≠已写盘；断电时会出现
	// 「源已 unlink、目标半截/为空」——正是本次要根治的那类事故。
	if err := out.Sync(); err != nil {
		_ = out.Close()
		cleanup()
		return fmt.Errorf("同步目标文件到磁盘失败：%w", err)
	}
	if closeErr := out.Close(); closeErr != nil {
		cleanup()
		return fmt.Errorf("写入目标文件失败：%w", closeErr)
	}
	if n != sfi.Size() {
		cleanup()
		return fmt.Errorf("复制后大小不一致（%d != %d）", n, sfi.Size())
	}
	got, err := hashx.FullHash(dst)
	if err != nil {
		cleanup()
		return fmt.Errorf("校验目标文件失败：%w", err)
	}
	if got != hex.EncodeToString(hasher.Sum(nil)) {
		cleanup()
		return errors.New("复制校验失败：目标文件与源文件内容不一致，已保留源文件")
	}
	// 权限位按源文件还原：OpenFile 的 mode 受进程 umask 影响，显式 chmod 才准。
	if err := os.Chmod(dst, sfi.Mode().Perm()); err != nil {
		applog.Warn("跨卷复制后设置权限失败（%s）：%v", dst, err)
	}
	// v4.2.1（审查修复 H3）：尽力还原属主/属组。内容校验一致不代表元数据一致，
	// 多用户 NAS 上属主变成运行进程（通常 root）会破坏共享访问。非 root 时失败只记日志。
	if uid, gid, ok := ownerOf(sfi); ok {
		if err := os.Lchown(dst, uid, gid); err != nil {
			applog.Warn("跨卷复制后还原属主失败（%s）：%v", dst, err)
		}
	}
	// 保真修改时间：跨卷后探测缓存、文件查重都按 mtime 判断「文件是否变过」，
	// 不改回来会让刚搬过去的文件全部被当成新文件重算一遍。
	if err := os.Chtimes(dst, time.Now(), sfi.ModTime()); err != nil {
		applog.Warn("跨卷复制后设置修改时间失败（%s）：%v", dst, err)
	}
	if !removeSrc {
		return nil
	}
	// 目录项（文件名）也要落盘，否则崩溃后目标路径可能不存在而源已删。
	syncDir(filepath.Dir(dst))
	if err := os.Remove(src); err != nil {
		// 目标已经是完整副本，删源失败不算数据丢失，但必须报出来让用户知道有两个副本。
		return fmt.Errorf("复制校验已完成，但删除源文件失败（源仍在 %s）：%w", src, err)
	}
	return nil
}

// copyTreeVerified 递归复制目录树并校验，全部成功后才删除源目录。
// 任何一步失败都会清掉半成品目标目录并保留源目录。
//
// 只支持普通文件与目录：遇到符号链接/设备文件等直接报错，
// 因为跨卷复制无法保证这些特殊文件的语义，宁可让用户改走同卷或手工处理。
// emptyDir 判断目录当前是否为空（v4.6.30）。
func emptyDir(p string) bool {
	entries, err := os.ReadDir(p)
	if err != nil {
		return false
	}
	return len(entries) == 0
}

func copyTreeVerified(src, dst string) error {
	sfi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !sfi.IsDir() {
		return errors.New("源不是目录")
	}
	// v4.2.1（审查修复 H1）：根目标必须用 Mkdir 原子占位，已存在就失败。
	// 旧实现 walk 里 MkdirAll 对已存在的目标目录返回成功，随后任一步失败就
	// RemoveAll(dst)，会把「不是本次创建、里面可能有用户文件」的目标目录整个删掉。
	// 跨设备下 renameat2(RENAME_NOREPLACE) 返回 EXDEV 而非 EEXIST（实测），
	// 所以预检与这里之间被外部建出同名目录时，只有这一步能挡住。
	if err := os.Mkdir(dst, sfi.Mode().Perm()|0o700); err != nil {
		if os.IsExist(err) {
			return errors.New("目标位置已存在同名目录（拒绝覆盖）")
		}
		return fmt.Errorf("创建目标目录失败：%w", err)
	}
	// v4.6.30：清理只删「本次创建」的路径。此前 createdRoot 恒真、注释承诺的
	// 护栏不存在——Mkdir 与遍历之间外部进程往 dst 写入的文件会被 RemoveAll(dst)
	// 一并删掉。逐条记录本次产物，失败时由深到浅清理，再视空目录决定是否删根。
	createdTargets := []string{dst}
	cleanup := func() {
		// 先删本次创建的深层路径；根目录只在清空后删——外部进程在
		// Mkdir 与遍历之间写入的文件不能被连带删除。
		for i := len(createdTargets) - 1; i >= 1; i-- {
			_ = os.RemoveAll(createdTargets[i])
		}
		if emptyDir(dst) {
			_ = os.Remove(dst)
		}
	}
	// 先按整棵树的逻辑大小做一次总量检查，避免复制到一半才 ENOSPC 白跑。
	if total, terr := treeLogicalSize(src); terr == nil {
		if err := ensureFreeSpace(filepath.Dir(dst), total); err != nil {
			cleanup()
			return err
		}
	}
	var copied []copiedSrc
	var dirs []string
	// createdTargets 记录本次在目标侧创建的路径（v4.6.30）。
	walkErr := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(src, p)
		if rerr != nil {
			return rerr
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if rel == "." {
				return nil // 根目录已由 os.Mkdir 建好
			}
			fi, serr := os.Stat(p)
			if serr != nil {
				return serr
			}
			if err := os.Mkdir(target, fi.Mode().Perm()|0o700); err != nil {
				return fmt.Errorf("创建子目录失败（%s）：%w", target, err)
			}
			createdTargets = append(createdTargets, target)
			if uid, gid, ok := ownerOf(fi); ok {
				if err := os.Lchown(target, uid, gid); err != nil {
					applog.Warn("跨卷复制后还原目录属主失败（%s）：%v", target, err)
				}
			}
			dirs = append(dirs, p)
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("包含非普通文件（%s），跨卷移动暂不支持", p)
		}
		if err := copyFileVerified(p, target, false); err != nil {
			return err
		}
		createdTargets = append(createdTargets, target)
		if fi, e := d.Info(); e == nil {
			copied = append(copied, copiedSrc{path: p, size: fi.Size(), mod: fi.ModTime()})
		}
		return nil
	})
	if walkErr != nil {
		cleanup()
		return walkErr
	}
	// v4.6.10（数据安全）：只删本次已复制成功的源条目，绝不 RemoveAll 整个源目录。
	// WalkDir 只枚举遍历瞬间的条目；大目录复制期间用户/进程新写入的文件不会被复制，
	// 旧实现最后 os.RemoveAll(src) 会把它们永久删除（不进隔离区、无审计）。
	// 逐条删除前复核 size+mtime 未变，防止删掉复制期间被就地修改的新内容。
	for _, c := range copied {
		fi, err := os.Lstat(c.path)
		if err != nil {
			continue // 已不存在
		}
		if !fi.Mode().IsRegular() || fi.Size() != c.size || !fi.ModTime().Equal(c.mod) {
			applog.Warn("跨卷移动：源文件在复制后已变化，保留不删（%s）", c.path)
			continue
		}
		if err := os.Remove(c.path); err != nil {
			applog.Warn("跨卷移动：删除源文件失败（%s）：%v", c.path, err)
		}
	}
	// 目录由深到浅删除；仍含复制后新增内容的目录（非空）会保留，不丢数据。
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Remove(dirs[i]); err != nil && !os.IsNotExist(err) {
			// ENOTEMPTY 说明复制期间有新增内容，保留该目录即可；其它错误记日志。
			if !errors.Is(err, syscall.ENOTEMPTY) {
				applog.Warn("跨卷移动：删除源目录失败（%s）：%v", dirs[i], err)
			}
		}
	}
	if err := os.Remove(src); err != nil && !os.IsNotExist(err) {
		applog.Warn("跨卷移动：源目录仍有未复制内容，已保留（%s）：%v", src, err)
	}
	return nil
}

// copiedSrc 记录跨卷复制时源文件的 stat 快照，供删源前复核是否被改动。
type copiedSrc struct {
	path string
	size int64
	mod  time.Time
}

// treeLogicalSize 汇总目录树的逻辑大小（用于复制前总量空间检查）。
func treeLogicalSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			fi, e := d.Info()
			if e != nil {
				return e
			}
			total += fi.Size()
		}
		return nil
	})
	return total, err
}

// ownerOf 取文件的 uid/gid；拿不到时返回 ok=false，不猜。
func ownerOf(fi os.FileInfo) (uid, gid int, ok bool) {
	if st, sok := fi.Sys().(*syscall.Stat_t); sok {
		return int(st.Uid), int(st.Gid), true
	}
	return 0, 0, false
}

// ensureFreeSpace 在复制前粗查目标卷剩余空间，避免复制到一半把盘写满。
// 拿不到 statfs 时放行（不做猜测式拒绝），真正的失败仍由复制步骤报出。
func ensureFreeSpace(dir string, need int64) error {
	var sf syscall.Statfs_t
	if err := syscall.Statfs(dir, &sf); err != nil {
		return nil
	}
	// 在 uint64 域相乘，避免 int64 转换时的符号/溢出误判（G115）。
	// Bsize 在 linux/amd64 是有符号类型，先判正再转；Bavail 本身是无符号块数。
	if sf.Bsize <= 0 {
		return nil
	}
	freeU64 := sf.Bavail * uint64(sf.Bsize) // #nosec G115 -- Bsize 已判正，转换不会溢出
	// 超出 int64 表示范围的卷按「空间充足」放行：这种卷远大于任何单文件需求。
	if freeU64 > uint64(math.MaxInt64) {
		return nil
	}
	free := int64(freeU64)
	// 留 64MB 余量，避免刚好写满导致后续操作全部失败。need 为负或超大时按充足放行，
	// 避免出现负数加法把比较翻转成「永远不足」。
	if need < 0 || need > int64(math.MaxInt64)-64<<20 {
		return nil
	}
	want := need + 64<<20
	if free < want {
		return fmt.Errorf("目标卷剩余空间不足：需要约 %d MB，可用 %d MB", want>>20, free>>20)
	}
	return nil
}
