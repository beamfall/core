package qbittorrent

import (
	"os"

	"golang.org/x/sys/unix"
)

// symlinkFreeIdentity opens root with O_NOFOLLOW_ANY, so a symlink in any
// component fails the open, and returns the identity of the directory
// reached. Only the root itself must be readable; the ancestors need search
// access.
func symlinkFreeIdentity(root string) (os.FileInfo, error) {
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW_ANY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: root, Err: err}
	}
	file := os.NewFile(uintptr(fd), root)
	defer func() { _ = file.Close() }()
	return file.Stat()
}
