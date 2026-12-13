//go:build unix

package playback

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

const (
	scratchOpenRead    = unix.O_RDONLY
	scratchOpenReadDir = unix.O_RDONLY | unix.O_DIRECTORY
)

var (
	errScratchSymlinkLoop = unix.ELOOP
	errScratchNotDir      = unix.ENOTDIR
)

func openScratchFile(path string, flags int) (*os.File, error) {
	fd, err := unix.Open(path, flags|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

func lockScratchRoot(lock *os.File) error {
	return unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

func unlockScratchFile(lock *os.File) error {
	return unix.Flock(int(lock.Fd()), unix.LOCK_UN)
}

func statScratchSpace(path string) (scratchSpace, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return scratchSpace{}, err
	}
	if stat.Bsize <= 0 {
		return scratchSpace{}, fmt.Errorf("scratch filesystem reported invalid block size %d", stat.Bsize)
	}
	blockSize := uint64(stat.Bsize)
	total, ok := saturatingUint64Mul(uint64(stat.Blocks), blockSize)
	if !ok {
		return scratchSpace{}, fmt.Errorf("scratch filesystem capacity overflows byte accounting")
	}
	available, ok := saturatingUint64Mul(uint64(stat.Bavail), blockSize)
	if !ok || available > total {
		return scratchSpace{}, fmt.Errorf("scratch filesystem reported invalid available capacity")
	}
	return scratchSpace{total: total, available: available}, nil
}
