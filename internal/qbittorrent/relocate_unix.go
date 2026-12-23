//go:build unix

package qbittorrent

import (
	"errors"
	"syscall"
)

// sourceOpenFlags open a payload source without following a symlink leaf and
// without blocking if a FIFO was swapped in (CORE-4900).
const sourceOpenFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

// holdAdmittedOpen keeps each admitted payload open until it is relocated, so
// its inode number cannot be reused by a replacement (CORE-4900).
const holdAdmittedOpen = true

// isNoFollowRefusal reports the error O_NOFOLLOW gives for a symlink leaf.
func isNoFollowRefusal(err error) bool {
	return errors.Is(err, syscall.ELOOP)
}

// isCrossDevice reports whether a link error is EXDEV (the source and
// destination live on different filesystems), which is the signal to fall back
// to a copy. Any other link error is a real failure.
func isCrossDevice(err error) bool {
	return errors.Is(err, syscall.EXDEV)
}
