//go:build windows

package store

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// oNoFollow is zero on Windows: os.OpenFile has no no-follow flag. Callers
// resolve symlinks first; the reparse-point refusal belongs to the Windows
// hardening work still open on CORE-1042.
const oNoFollow = 0

// freeDiskBytes reports the bytes available to the caller on the volume
// holding path.
func freeDiskBytes(path string) (int64, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var avail, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &avail, &total, &free); err != nil {
		return 0, err
	}
	return int64(avail), nil //nolint:gosec // volume sizes fit int64
}

// linkUploadAt reports the link as unavailable so the caller falls back to
// copying the part into place.
func linkUploadAt(_ string, _ *os.File, _ string) error {
	return syscall.ENOTSUP
}

// oNonblock is zero on Windows, where opening a swapped-in device or pipe name
// through an os.Root does not block the way a Unix FIFO does.
const oNonblock = 0
