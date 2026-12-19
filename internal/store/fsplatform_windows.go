//go:build windows

package store

import (
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

// sharingAll lets other handles read, write, rename and delete the file while
// this one is open, as os.Root opens do. os.Open and os.CreateTemp omit
// FILE_SHARE_DELETE, so a file they hold open cannot be renamed or removed.
const sharingAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

// openSharingDelete opens name for reading so that it can still be renamed or
// removed while open: a verified-copy move holds its source open until the
// source is removed (CORE-4770).
func openSharingDelete(name string) (*os.File, error) {
	return openWindowsFile(name, windows.GENERIC_READ, windows.OPEN_EXISTING)
}

// createTempSharingDelete creates a new file in dir, named as os.CreateTemp
// names it, that can be renamed while open: a verified-copy move publishes
// its copy by renaming it while it is still open (CORE-4770).
func createTempSharingDelete(dir, pattern string) (*os.File, error) {
	prefix, suffix := pattern, ""
	if i := strings.LastIndex(pattern, "*"); i >= 0 {
		prefix, suffix = pattern[:i], pattern[i+1:]
	}
	for range 10000 {
		// The same at-most-ten-digit token os.CreateTemp uses, so a temporary
		// name is no longer than the one it replaced.
		name := filepath.Join(dir, prefix+strconv.FormatUint(uint64(rand.Uint32()), 10)+suffix) //nolint:gosec // G404: uniqueness comes from CREATE_NEW, as in os.CreateTemp; the name is not a secret.
		file, err := openWindowsFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.CREATE_NEW)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return file, err
	}
	return nil, &os.PathError{Op: "createtemp", Path: filepath.Join(dir, pattern), Err: os.ErrExist}
}

// openWindowsFile opens name through its extended-length form, as os.Open
// does, so deep Library paths open without long-path support enabled. The
// returned file keeps name as its Name.
func openWindowsFile(name string, access, disposition uint32) (*os.File, error) {
	extended, err := normalizeWindowsPath(name)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	path, err := windows.UTF16PtrFromString(extended)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	handle, err := windows.CreateFile(path, access, sharingAll, nil, disposition, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	return os.NewFile(uintptr(handle), name), nil
}
