package qbittorrent

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// symlinkFreeIdentity resolves root with openat2 and RESOLVE_NO_SYMLINKS, so
// a symlink in any component fails the open, and returns the identity of the
// directory reached. The O_PATH open needs only search access to the
// ancestors. A kernel without openat2 (before 5.6), or a sandbox that blocks
// it, falls back to the component walk.
func symlinkFreeIdentity(root string) (os.FileInfo, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) {
		return nil, errNoSymlinkFreeOpen
	}
	if err != nil {
		return nil, &os.PathError{Op: "openat2", Path: root, Err: err}
	}
	file := os.NewFile(uintptr(fd), root)
	defer func() { _ = file.Close() }()
	return file.Stat()
}
