package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// interruptingArtworkSealer fails its first upload seal, the way a crash part
// way through the encrypt transition leaves some members sealed and others
// still plaintext.
type interruptingArtworkSealer struct {
	appLibEncryptDBCipher
	failed *atomic.Bool
}

func (c interruptingArtworkSealer) SealObjectFile(ctx context.Context, libraryID store.LibraryID, plaintextPath, ciphertextPath, objectClass, immutableObjectID string) error {
	if strings.Contains(immutableObjectID, "/uploads/") && c.failed.CompareAndSwap(false, true) {
		return errors.New("interrupted artwork seal")
	}
	return c.appLibEncryptDBCipher.SealObjectFile(ctx, libraryID, plaintextPath, ciphertextPath, objectClass, immutableObjectID)
}

// TestEncryptLibrarySealsActiveArtworkAndKeptUploads is the CORE-3761 at-rest
// contract: encrypting a Library whose Media has an applied manager upload
// leaves its active slot original and kept upload original sealed under the
// Library key, removes every plaintext copy (scaled buckets included), and a
// transition interrupted part way finishes on the next unseal without
// sealing a member twice.
func TestEncryptLibrarySealsActiveArtworkAndKeptUploads(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		name := "one pass"
		if interrupted {
			name = "resume after interrupted seal"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			dataDir := storetest.MigratedDataDir(t)
			st, err := store.Open(ctx, dataDir, store.Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			const owner store.LibraryID = "library-local"
			const mediaID store.MediaID = "media-alpha"
			const slot = artwork.SlotPoster
			upload := []byte("manager uploaded poster")
			art := artwork.NewService(st, nil, dataDir)
			st.SetEncryptedDerivativeReconciler(newEncryptedDerivativeReconciler(art, nil, nil, nil, ""))

			if err := art.KeepUploadedCandidate(ctx, mediaID, upload); err != nil {
				t.Fatal(err)
			}
			source := artwork.UploadedSourceURL(upload)
			if err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
				WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
				MediaID:     mediaID, Slot: slot, SourceURL: source,
				Activity: store.ActivityEntry{LibraryID: owner},
				WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
					return art.WithArtworkPublication(ctx, mediaID, owner, slot, source, upload, true, apply)
				},
			}); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Dir(art.PosterPath(mediaID))
			bucket := filepath.Join(dir, "poster.w320.jpg")
			writeFile(t, bucket)
			sum := sha256.Sum256(upload)
			kept := filepath.Join(dir, "uploads", hex.EncodeToString(sum[:])+".bin")
			if got, err := os.ReadFile(art.PosterPath(mediaID)); err != nil || string(got) != string(upload) { // #nosec G304 -- fixture path under t.TempDir().
				t.Fatalf("applied poster = %q, %v", got, err)
			}

			if err := st.SetLibraryBacking(ctx, owner, false, true); err != nil {
				t.Fatal(err)
			}
			manager := libencrypt.NewManagerWithParams(memSecretStore{}, libencrypt.TestArgon2Params)
			if _, err := manager.Provision(string(owner), libencrypt.UnsealModeAuto, ""); err != nil {
				t.Fatal(err)
			}
			cipher := appLibEncryptDBCipher{manager: manager}
			if interrupted {
				var failed atomic.Bool
				err := st.UnsealEncryptedLibraryDB(ctx, owner, interruptingArtworkSealer{appLibEncryptDBCipher: cipher, failed: &failed})
				if err == nil {
					t.Fatal("interrupted seal registered the Library plane")
				}
				if !sealedArtwork(t, art.PosterPath(mediaID)) || sealedArtwork(t, kept) {
					t.Fatal("fixture did not leave a sealed poster beside a plaintext upload")
				}
			}
			if err := st.UnsealEncryptedLibraryDB(ctx, owner, cipher); err != nil {
				t.Fatal(err)
			}

			var atRest []string
			_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					rel, _ := filepath.Rel(dir, path)
					atRest = append(atRest, rel)
				}
				return nil
			})
			sort.Strings(atRest)
			want := []string{"poster.jpg", filepath.Join("uploads", filepath.Base(kept))}
			if strings.Join(atRest, ",") != strings.Join(want, ",") {
				t.Fatalf("artwork at rest = %v, want only sealed originals %v", atRest, want)
			}
			mustBeGone(t, "scaled bucket", bucket)
			for path, objectID := range map[string]string{
				art.PosterPath(mediaID): artwork.EncryptedSlotObjectID(mediaID, slot),
				kept:                    artwork.EncryptedUploadObjectID(mediaID, hex.EncodeToString(sum[:])),
			} {
				if !sealedArtwork(t, path) {
					t.Fatalf("%s is plaintext after the encrypt transition", path)
				}
				got, err := cipher.DecryptBytes(owner, path, string(libencrypt.ObjectClassGeneratedAsset), objectID)
				if err != nil || string(got) != string(upload) {
					t.Fatalf("%s decrypts to %q, %v; want the uploaded bytes", path, got, err)
				}
			}
			// The encrypted read path serves the sealed original for every bucket.
			if err := art.WithArtworkDerivative(ctx, mediaID, mediaID, owner, true, slot, "w320", func(served, path string) error {
				if served != slot || path != art.PosterPath(mediaID) {
					t.Fatalf("encrypted w320 read = %s %s, want the sealed original", served, path)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func sealedArtwork(t *testing.T, path string) bool {
	t.Helper()
	f, err := os.Open(path) // #nosec G304 -- fixture path under t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sealed, err := libencrypt.HasObjectHeader(f)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}
