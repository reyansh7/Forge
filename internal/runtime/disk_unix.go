//go:build !windows

package runtime

import "syscall"

// FreeDiskMB is the space an unprivileged process can still write on the
// filesystem holding path. ok is false when it cannot be read.
func FreeDiskMB(path string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return int64(uint64(st.Bavail) * uint64(st.Bsize) >> 20), true
}
