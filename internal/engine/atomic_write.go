// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"os"
	"path/filepath"

	"verify/internal/applog"
)

// atomicWriteFile 原子地把 data 写到 path（E11）。
//
// 旧实现有两处各写一份：typestats_cache.go 用固定 `path+".tmp"` + os.WriteFile + Rename，
// autoprobe.go 直接 `_ = os.WriteFile` 覆盖。两者的问题：
//   - 固定临时名：两个进程/两次调用并发时互相踩，可能把半截内容 rename 成正式文件，
//     临时名被别的对象占用时整次写入直接失败；
//   - 没有 fsync：断电后可能留下空文件或半截 JSON，下次启动把它当成有效缓存；
//   - 失败不清理：写一半失败会在数据目录里留下永久残留的 .tmp。
//
// 这里统一成「同目录唯一临时名 + Write + Sync + Close + Rename + 同步目录」，
// 任何一步失败都删掉临时文件，正式文件要么是旧内容、要么是完整新内容。
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp*")
	if err != nil {
		return fmt.Errorf("创建临时文件失败（%s）：%w", dir, err)
	}
	tmpName := tmp.Name()
	// 失败路径统一清理；rename 成功后 tmpName 已不存在，removeQuiet 会忽略「不存在」。
	cleanup := true
	defer func() {
		if cleanup {
			removeQuiet(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		closeQuiet(tmp)
		return fmt.Errorf("写入临时文件失败（%s）：%w", tmpName, err)
	}
	// 内容先落盘，否则断电后可能 rename 成功但文件内容为空。
	if err := tmp.Sync(); err != nil {
		closeQuiet(tmp)
		return fmt.Errorf("同步临时文件失败（%s）：%w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭临时文件失败（%s）：%w", tmpName, err)
	}
	// CreateTemp 建的是 0600，显式套上调用方要求的权限（缓存文件一律 0600）。
	if err := os.Chmod(tmpName, perm); err != nil {
		return fmt.Errorf("设置文件权限失败（%s）：%w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("落位失败（%s）：%w", path, err)
	}
	cleanup = false
	// 目录项也要刷盘，否则崩溃后可能看不到这个文件（或仍看到旧文件）。
	syncDir(dir)
	return nil
}

// WriteFileAtomic 是 atomicWriteFile 的导出入口，供 web 层写缩略图缓存、失败明细等
// 落盘文件复用同一套「唯一临时名 + fsync + rename」逻辑，避免各处再写一份直接覆盖。
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	return atomicWriteFile(path, data, perm)
}

// closeQuiet 关闭文件并只记日志：调用方已经在返回一个更要紧的错误。
func closeQuiet(f *os.File) {
	if err := f.Close(); err != nil {
		applog.Warn("关闭临时文件失败（%s）：%v", f.Name(), err)
	}
}

// removeQuiet 删除文件并只记日志：「已经不存在」属正常情况，不算失败。
func removeQuiet(path string) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		applog.Warn("清理临时文件失败（%s）：%v", path, err)
	}
}
