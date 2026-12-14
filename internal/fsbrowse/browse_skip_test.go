package fsbrowse

import "testing"

// TestBrowsableSkipName 锁住 v4.10.0 走查发现的问题：
// 隔离区 .verify-trash 会作为普通子目录出现在「选择文件夹」里，还能被勾选加进扫描目录。
// 那等于把待恢复的文件当数据再查一遍，之后的清理还会在隔离区内部互相搬动。
func TestBrowsableSkipName(t *testing.T) {
	skip := []string{".verify-trash", ".Trash", "@eaDir", "#recycle", "@appdata", "@appcenter", "@docker"}
	for _, n := range skip {
		if !browsableSkipName(n) {
			t.Errorf("%q 应被排除在选择器之外", n)
		}
	}
	keep := []string{"照片", "Movies", "2026-备份", "verify-lab", ".hidden-but-normal"}
	for _, n := range keep {
		if browsableSkipName(n) {
			t.Errorf("%q 是普通目录，不该被排除", n)
		}
	}
}
