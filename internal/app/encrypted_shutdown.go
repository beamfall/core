package app

import (
	"context"
	"errors"

	"github.com/beamfall/core/internal/libencrypt"
)

// Seal through the ordinary lease and WAL checkpoint path. Never log cipher
// errors here, which can include sensitive working paths. Keep trying peers.
func (a *App) sealEncryptedLibraries() error {
	var failed bool
	for _, id := range a.store.BeginEncryptedLibraryShutdown() {
		err := a.libEncrypt.SealPrepared(string(id), func(c libencrypt.OperationCipher) error {
			return a.store.SealEncryptedLibraryDB(context.Background(), id, appOperationDBCipher{cipher: c})
		})
		// A previously sealed manager can skip the callback.
		if err != nil || a.store.EncryptedLibraryDBRegistered(id) {
			failed = true
		}
	}
	if failed {
		return errors.New("encrypted library shutdown checkpoint failed")
	}
	return nil
}
