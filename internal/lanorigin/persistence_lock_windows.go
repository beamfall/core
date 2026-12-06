//go:build windows

package lanorigin

import (
	"context"
	"errors"
	"math"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

type storeLock struct {
	file       *os.File
	overlapped windows.Overlapped
}

// lock polls LockFileEx in fail-immediately mode so context cancellation stays
// observable. A blocking LockFileEx call cannot be cancelled safely without
// overlapped-I/O completion ownership that os.File does not expose.
func (s *EncryptedStore) lock(ctx context.Context) (*storeLock, error) {
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(ErrStoreUnavailable, err)
	}
	file, err := s.openLockFile()
	if err != nil {
		return nil, err
	}
	lock := &storeLock{file: file}
	for {
		lockErr := windows.LockFileEx(
			windows.Handle(file.Fd()),
			windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
			0,
			math.MaxUint32,
			math.MaxUint32,
			&lock.overlapped,
		)
		if lockErr == nil {
			return lock, nil
		}
		// This handle is synchronous (os.OpenFile does not request
		// FILE_FLAG_OVERLAPPED), so only ERROR_LOCK_VIOLATION means ordinary
		// contention. Treat every other result, including IO_PENDING, as a hard
		// failure instead of risking reuse of an in-flight OVERLAPPED operation.
		if !errors.Is(lockErr, windows.ERROR_LOCK_VIOLATION) {
			_ = file.Close()
			return nil, ErrStoreUnavailable
		}
		timer := time.NewTimer(5 * time.Millisecond)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			_ = file.Close()
			return nil, errors.Join(ErrStoreUnavailable, ctx.Err())
		case <-timer.C:
		}
	}
}

func unlockStore(lock *storeLock) {
	if lock == nil || lock.file == nil {
		return
	}
	_ = windows.UnlockFileEx(
		windows.Handle(lock.file.Fd()),
		0,
		math.MaxUint32,
		math.MaxUint32,
		&lock.overlapped,
	)
	_ = lock.file.Close()
}
