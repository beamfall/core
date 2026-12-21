package qbittorrent

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// skipOpenat2 forces the component-by-component open, so tests can run the
// path a kernel without openat2 takes.
var skipOpenat2 bool

// symlinkFreeOpen resolves root with openat2 and RESOLVE_NO_SYMLINKS, so a
// symlink in any component fails the open, and returns the directory reached,
// open, for the caller to close. A kernel without openat2 (before 5.6), or a
// sandbox that blocks it, gets the same result from openComponents. Both use
// O_PATH, so the ancestors need only search access.
func symlinkFreeOpen(root string) (*os.File, error) {
	if !skipOpenat2 {
		fd, err := unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{
			Flags:   unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC,
			Resolve: unix.RESOLVE_NO_SYMLINKS,
		})
		if err == nil {
			return os.NewFile(uintptr(fd), root), nil
		}
		if !errors.Is(err, unix.ENOSYS) && !errors.Is(err, unix.EPERM) {
			return nil, &os.PathError{Op: "openat2", Path: root, Err: err}
		}
	}
	return openComponents(root)
}

// openComponents opens the absolute path root one component at a time, each
// relative to the directory before it, with O_NOFOLLOW and O_DIRECTORY: a
// component that is a symlink fails its open, and none is resolved again by
// path.
func openComponents(root string) (*os.File, error) {
	const flags = unix.O_PATH | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	if !strings.HasPrefix(root, "/") {
		return nil, &os.PathError{Op: "open", Path: root, Err: unix.EINVAL}
	}
	fd, err := unix.Open("/", flags, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: "/", Err: err}
	}
	for _, name := range strings.Split(strings.Trim(root, "/"), "/") {
		if name == "" {
			continue
		}
		if name == "." || name == ".." {
			_ = unix.Close(fd)
			return nil, &os.PathError{Op: "openat", Path: root, Err: unix.EINVAL}
		}
		next, err := unix.Openat(fd, name, flags, 0)
		_ = unix.Close(fd)
		if err != nil {
			return nil, &os.PathError{Op: "openat", Path: root, Err: err}
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), root), nil
}
