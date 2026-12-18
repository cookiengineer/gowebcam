package disk

import (
	"syscall"
)

// FreeBytes returns the free space available to unprivileged users in bytes.
func FreeBytes(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

// FreeMB returns the free space available to unprivileged users in MiB.
func FreeMB(path string) (uint64, error) {
	free, err := FreeBytes(path)
	if err != nil {
		return 0, err
	}
	return free / 1024 / 1024, nil
}
