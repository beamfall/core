package app

import (
	"context"
	"errors"

	"github.com/beamfall/core/internal/libencrypt"
)

// Seal through the ordinary lease and WAL checkpoint path. Never log cipher
// errors here, which can include sensitive working paths. Keep trying peers.
func (a *App) sealEncryptedLibraries(ctx context.Context) error {
	// A held reader must not consume the shutdown budget of every peer.
	// The store serializes WAL checkpoints before releasing closed planes for sealing.
	ids := a.store.BeginEncryptedLibraryShutdown()
	results := make(chan bool, len(ids))
	for _, id := range ids {
		go func() {
			err := a.libEncrypt.SealPrepared(string(id), func(c libencrypt.OperationCipher) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				return a.store.SealEncryptedLibraryDB(ctx, id, appOperationDBCipher{cipher: c})
			})
			// A failed interactive seal normally leaves the key available for
			// retry. Shutdown is terminal. Revoke it without erasing recovery
			// credentials or the quarantined working files.
			if err != nil {
				a.libEncrypt.Seal(string(id))
			}
			// A previously sealed manager can skip the callback.
			results <- (err == nil && !a.store.EncryptedLibraryDBRegistered(id))
		}()
	}
	var failed bool
	for range ids {
		if !<-results {
			failed = true
		}
	}
	if failed {
		return errors.New("encrypted library shutdown checkpoint failed")
	}
	return nil
}
