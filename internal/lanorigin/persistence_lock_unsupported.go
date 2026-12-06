//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris && !windows

package lanorigin

import "context"

// Unsupported targets fail closed: no in-process mutex is substituted for the
// cross-process lock required by the durable-store contract.
type storeLock struct{}

func (*EncryptedStore) lock(context.Context) (*storeLock, error) {
	return nil, ErrStoreUnavailable
}

func unlockStore(*storeLock) {}
