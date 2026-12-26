//go:build linux

package watcher

import "golang.org/x/sys/unix"

func detectRemoteOrFUSE(path string) (string, bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return "", false
	}
	return classifyLinuxFSType(int64(st.Type))
}
