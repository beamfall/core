//go:build darwin

package store

import (
	"errors"

	"golang.org/x/sys/unix"
)

// FilesystemID names the type of the filesystem dir is on. macOS builds
// f_fsid from the device number, so it identifies nothing across a remount.
func FilesystemID(dir string) (string, error) {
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
