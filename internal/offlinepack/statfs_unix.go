//go:build unix

package offlinepack

import "syscall"

// diskFreeBytes reports the bytes an unprivileged writer can still create on
// the volume holding path.
func diskFreeBytes(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil //nolint:gosec // statfs counts are non-negative
}
