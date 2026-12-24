//go:build unix

package encderiv

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// errStageLockHeld means another open file, here or in another process, holds
// the lock.
var errStageLockHeld = unix.EWOULDBLOCK

func lockStageFile(lock *os.File) error {
	for {
		err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// dropStageLock removes a held lock file, then lets the lock go, so no one can
// lock a file that is about to lose its name.
func dropStageLock(lock *os.File) {
	_ = os.Remove(lock.Name())
	_ = lock.Close()
}
