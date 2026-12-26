//go:build windows

package encderiv

import (
	"os"

	syswindows "golang.org/x/sys/windows"
)

// errStageLockHeld means another open file, here or in another process, holds
// the lock.
var errStageLockHeld = syswindows.ERROR_LOCK_VIOLATION

func lockStageFile(lock *os.File) error {
	return syswindows.LockFileEx(syswindows.Handle(lock.Fd()), syswindows.LOCKFILE_EXCLUSIVE_LOCK|syswindows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(syswindows.Overlapped))
}

// dropStageLock lets a held lock go, then removes its file: Windows refuses to
// remove an open one, which also keeps this from removing one a server has
// open.
func dropStageLock(lock *os.File) {
	_ = lock.Close()
	_ = os.Remove(lock.Name())
}
