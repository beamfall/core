//go:build darwin

package scan

import (
	"errors"

	"golang.org/x/sys/unix"
)

// filesystemID names the type of the filesystem dir is on. macOS builds
// f_fsid from the device number, so it identifies nothing across a remount.
func filesystemID(dir string) (string, error) {
	var stat unix.Statfs_t
	err := unix.Statfs(dir, &stat)
	for errors.Is(err, unix.EINTR) {
		err = unix.Statfs(dir, &stat)
	}
	if err != nil {
		return "", err
	}
	return unix.ByteSliceToString(stat.Fstypename[:]), nil
}
