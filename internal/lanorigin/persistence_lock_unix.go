//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package lanorigin

import (
	"context"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

type storeLock struct {
	file *os.File
}

func (s *EncryptedStore) lock(ctx context.Context) (*storeLock, error) {
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(ErrStoreUnavailable, err)
	}
	file, err := s.openLockFile()
	if err != nil {
		return nil, err
	}
	for {
		lockErr := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if lockErr == nil {
			return &storeLock{file: file}, nil
		}
		if !errors.Is(lockErr, unix.EWOULDBLOCK) && !errors.Is(lockErr, unix.EAGAIN) {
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
	_ = unix.Flock(int(lock.file.Fd()), unix.LOCK_UN)
	_ = lock.file.Close()
}
