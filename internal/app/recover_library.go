package app

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"

	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
)

// RecoverOfflineLibrary operates exclusively on an unpublished private copy.
func RecoverOfflineLibrary(ctx context.Context, stage string, id store.LibraryID, password, key string) error {
	if err := store.CheckStagedRecoveryLogs(ctx, stage); err != nil {
		return err
	}
	st, err := store.Open(ctx, stage, store.Options{RequireExisting: true, EnableEncryptedLibraryDBLifecycle: true, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		return err
	}
	err = func() error {
		if e := st.VerifyAdminPassword(ctx, password); e != nil {
			return e
		}
		ids, e := st.EncryptedLibraryIDs(ctx)
		if e != nil || !slices.Contains(ids, id) {
			return errors.New("unknown encrypted library")
		}
		manager := libencrypt.NewManager(secretFiles{dir: filepath.Join(stage, "secrets"), dataDir: stage})
		defer manager.Seal(string(id))
		return manager.RecoveryUnsealPrepared(string(id), key, func(c libencrypt.OperationCipher) error {
			return st.RecoverStagedLibrary(ctx, id, appOperationDBCipher{cipher: c})
		})
	}()
	if err = errors.Join(err, st.Close()); err != nil {
		return err
	}
	return store.FinishLibraryRecovery(ctx, stage)
}
