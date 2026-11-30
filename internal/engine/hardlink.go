package engine

import (
	"fmt"
	"os"
	"syscall"
)

// hardlinkBlocked 判断路径是否为硬链接（链接数 > 1 的普通文件）。
// allow 为 true 时直接放行；非硬链接、或 Lstat 出错（含路径不存在）返回 ""，
// 交给后续校验去报错。命中硬链接时返回中文提示，链接数为 st.Nlink。
func hardlinkBlocked(path string, allow bool) string {
	if allow {
		return ""
	}
	info, err := os.Lstat(path)
	if err != nil {
		return ""
	}
	if !info.Mode().IsRegular() {
		return ""
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if ok && st.Nlink > 1 {
		return fmt.Sprintf("硬链接文件（链接数 %d），已跳过", st.Nlink)
	}
	return ""
}
