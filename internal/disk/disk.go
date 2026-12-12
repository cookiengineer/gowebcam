package disk

import (
	"syscall"
)

// FreeMB returns the free space available to unprivileged users in MiB.
func FreeMB(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize) / 1024 / 1024, nil
}
