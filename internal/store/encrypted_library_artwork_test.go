package store_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestEncryptedLibraryUnsealPurgesTrashedMediaArtwork(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		name := "purge"
		if blocked {
			name = "refuse and retry on removal failure"
		}
		t.Run(name, func(t *testing.T) {
			if blocked && os.Geteuid() == 0 {
				t.Skip("root can remove files from a read-only directory")
			}
			ctx := t.Context()
			dataDir := storetest.MigratedDataDir(t)
			st, err := store.Open(ctx, dataDir, store.Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()

			const libraryID store.LibraryID = "library-local"
			const mediaID store.MediaID = "media-alpha"
			svc := artwork.NewService(st, nil, dataDir)
			poster := svc.PosterPath(mediaID)
			otherPoster := svc.PosterPath("media-archive")
			for _, path := range []string{poster, otherPoster} {
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("plaintext artwork fixture"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := st.TrashMedia(ctx, mediaID, store.LibraryFilter{AllLibraries: true}); err != nil {
				t.Fatal(err)
			}
			if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
				t.Fatal(err)
			}
			st.SetEncryptedDerivativeReconciler(artworkPurgeReconciler{svc})
			mediaDir := filepath.Dir(poster)
			if blocked {
				restorePermissions := func() {
					// #nosec G302 -- the owner needs search permission on this test directory.
					if err := os.Chmod(mediaDir, 0o700); err != nil && !errors.Is(err, fs.ErrNotExist) {
						t.Error(err)
					}
				}
				t.Cleanup(restorePermissions)
				// #nosec G302 -- retain owner search permission so unlinking the poster is the failure.
				if err := os.Chmod(mediaDir, 0o500); err != nil {
					t.Fatal(err)
				}
				err := st.UnsealEncryptedLibraryDB(ctx, libraryID, initialArtworkDBCipher{})
				var removalErr *fs.PathError
				if !errors.Is(err, fs.ErrPermission) || !errors.As(err, &removalErr) || (removalErr.Path != poster && removalErr.Path != filepath.Base(mediaDir)) {
					t.Fatalf("unseal = %v, want permission error removing %s", err, poster)
				}
				if st.EncryptedLibraryDBRegistered(libraryID) {
					t.Fatal("Library registered despite failed artwork removal")
				}
				if _, err := os.Stat(poster); err != nil {
					t.Fatalf("unremovable poster missing before retry: %v", err)
				}
				restorePermissions()
			}
			if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, initialArtworkDBCipher{}); err != nil {
				t.Fatalf("unseal: %v", err)
			}
			if !st.EncryptedLibraryDBRegistered(libraryID) {
				t.Fatal("Library stayed sealed after successful purge")
			}
			if _, err := os.Stat(mediaDir); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("trashed Media artwork directory survived unseal: stat = %v", err)
			}
			if _, err := os.Stat(otherPoster); err != nil {
				t.Fatalf("artwork for another Library did not survive: %v", err)
			}
		})
	}
}

// The app reconciler calls the same artwork service for each Media in the inventory.
type artworkPurgeReconciler struct{ *artwork.Service }

func (r artworkPurgeReconciler) ReconcileEncryptedDerivatives(_ context.Context, _ store.LibraryID, keys []store.MediaDerivativeKey) error {
	for _, key := range keys {
		if err := r.PurgeMediaArtwork(key.MediaID); err != nil {
			return err
		}
	}
	return nil
}

// This fixture starts with a new protected catalog, with no prior ciphertext.
type initialArtworkDBCipher struct{}

func (initialArtworkDBCipher) UnsealDBFile(_ context.Context, _ store.LibraryID, ciphertextPath, _ string) error {
	if _, err := os.Stat(ciphertextPath); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return errors.New("expected no existing ciphertext")
}

func (initialArtworkDBCipher) SealDBFile(context.Context, store.LibraryID, string, string) error {
	return errors.New("unexpected seal")
}
