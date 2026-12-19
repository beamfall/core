//go:build unix

package store

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// oNoFollow makes an open refuse a symlink as its final path component.
const oNoFollow = syscall.O_NOFOLLOW

// freeDiskBytes reports the bytes available to unprivileged writers on the
// filesystem holding path.
func freeDiskBytes(path string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return int64(stat.Bavail) * int64(stat.Bsize), nil //nolint:gosec // block counts fit int64 on supported filesystems
}

// linkUploadAt hard-links part to name inside the directory dirFile.
func linkUploadAt(part string, dirFile *os.File, name string) error {
	return unix.Linkat(unix.AT_FDCWD, part, int(dirFile.Fd()), name, 0) //nolint:gosec // descriptors fit int
}

// oNonblock keeps an open of an entry checked as a regular file or folder
// from blocking if a FIFO or device is swapped in at its name first.
const oNonblock = syscall.O_NONBLOCK

// openSharingDelete opens name for reading. Unix lets an open file be renamed
// or removed, so it is a plain open here.
func openSharingDelete(name string) (*os.File, error) {
	return os.Open(name) //nolint:gosec // callers pass a prepared managed move path.
}

// createTempSharingDelete creates a new temporary file in dir, as
// os.CreateTemp does.
func createTempSharingDelete(dir, pattern string) (*os.File, error) {
	return os.CreateTemp(dir, pattern)
}
