package p2p

import "golang.org/x/sys/windows"

// MoveFile 不替换已有目标，也支持不提供硬链接的磁盘。
func moveNew(src, dst string) error {
	from, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFile(from, to)
}
