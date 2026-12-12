//go:build windows

package playback

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	scratchOpenRead    = os.O_RDONLY
	scratchOpenReadDir = os.O_RDONLY
)

var (
	errScratchSymlinkLoop = syscall.ELOOP
	errScratchNotDir      = syscall.ENOTDIR
)

// openScratchFile opens path read-only. Windows has no no-follow flag through
// os, so a final symlink is not refused here; the reparse-point refusal is
// still open on CORE-1042.
func openScratchFile(path string, _ int) (*os.File, error) {
	return os.Open(path)
}

// lockScratchRoot takes the scratch lock with LockFileEx on the open directory
// handle; the lock follows the handle and is released by Close.
func lockScratchRoot(lock *os.File) error {
	ol := new(windows.Overlapped)
	return windows.LockFileEx(windows.Handle(lock.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol)
}

func unlockScratchFile(lock *os.File) error {
	return windows.UnlockFileEx(windows.Handle(lock.Fd()), 0, 1, 0, new(windows.Overlapped))
}

func statScratchSpace(path string) (scratchSpace, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return scratchSpace{}, err
	}
	var avail, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &avail, &total, &free); err != nil {
		return scratchSpace{}, err
	}
	if avail > total {
		return scratchSpace{}, fmt.Errorf("scratch filesystem reported invalid available capacity")
	}
	return scratchSpace{total: total, available: avail}, nil
}
