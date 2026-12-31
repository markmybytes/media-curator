//go:build !windows

package fileops

import "syscall"

// DiskFree returns the free bytes available on the volume holding path.
var DiskFree = diskFree

func diskFree(path string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}
