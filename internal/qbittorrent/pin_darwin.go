package qbittorrent

import (
	"os"

	"golang.org/x/sys/unix"
)

// symlinkFreeOpen opens root with O_NOFOLLOW_ANY, so a symlink in any
// component fails the open, and returns the directory reached, open, for the
// caller to close. Only the root itself must be readable; the ancestors need search
// access.
func symlinkFreeOpen(root string) (*os.File, error) {
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW_ANY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: root, Err: err}
	}
	return os.NewFile(uintptr(fd), root), nil
}
