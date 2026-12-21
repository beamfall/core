package app

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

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
		secrets := secretFiles{dir: filepath.Join(stage, "secrets"), dataDir: stage}
		// Rotation journals may name absolute paths outside this copy. Refuse
		// every pending rotation, including legacy and orphaned owners, before
		// any key operation or later startup could replay one.
		refs, e := secrets.SecretRefs("")
		if e != nil {
			return e
		}
		for _, ref := range refs {
			name := strings.ToLower(ref)
			if strings.HasPrefix(name, "libenc-rewrap-journal-") || (strings.HasPrefix(name, "libenc-v2-") && strings.HasSuffix(name, "-rewrap-journal")) {
				return errors.New("pending library rotation")
			}
		}
		owners, e := st.LibraryEncryptionOwners(ctx)
		if e != nil {
			return e
		}
		ownerIDs := make([]string, len(owners))
		for i, owner := range owners {
			ownerIDs[i] = string(owner)
		}
		manager := libencrypt.NewManager(secrets)
		if _, e = manager.MigrateLegacyRefs(ownerIDs); e != nil {
			return e
		}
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
