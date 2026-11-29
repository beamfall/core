package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
)

func TestStartupFailsClosedWhenArtworkScratchCannotBeErased(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("scratch directory permissions do not obstruct root")
	}
	cfg := testConfig(t)
	dir := filepath.Join(cfg.DataDir, "cache", "manual-artwork-staging", "image-interrupted")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "source")
	if err := os.WriteFile(source, []byte("stranded plaintext upload"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // G302: set the scratch directory read-only to obstruct removal.
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // G302: restore owner-only directory access for test cleanup.

	box, err := New(t.Context(), cfg, discardLogger(), nil)
	if box != nil {
		_ = box.Close()
		t.Fatal("startup accepted an unerased artwork upload")
	}
	if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "manual artwork normalization scratch") {
		t.Fatalf("startup did not fail on artwork scratch cleanup: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("fault did not retain the plaintext fixture: %v", err)
	}
}

func TestStartupRemovesInterruptedArtworkScratch(t *testing.T) {
	cfg := testConfig(t)
	paths := []string{
		filepath.Join(cfg.DataDir, "artwork", ".manual-artwork-scratch", "image-interrupted", "source"),
		filepath.Join(cfg.DataDir, "artwork", ".manual-artwork-scratch", ".image-fingerprint-aborted.tmp"),
		filepath.Join(cfg.DataDir, "cache", "manual-artwork-staging", "image-interrupted", "source"),
		filepath.Join(cfg.DataDir, "artwork-publications", "orphaned-library", "unreferenced-stage"),
		filepath.Join(cfg.DataDir, "artwork-publications", "finished-library", "stranded-after-publication"),
	}
	for _, path := range paths {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("stranded plaintext artwork"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	box, err := New(t.Context(), cfg, discardLogger(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = box.Close() })
	for _, path := range paths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("startup retained the interrupted scratch file %s: %v", path, err)
		}
	}
}

func TestTrashedManualArtworkIsPurgedBeforeSeal(t *testing.T) {
	ctx := t.Context()
	cfg := testConfig(t)
	cfg.SeedDevelopmentData = true
	box, err := New(ctx, cfg, discardLogger(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = box.Close() })
	st := box.store
	art := artwork.NewService(st, nil, cfg.DataDir)
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	const (
		id      store.MediaID   = "media-alpha"
		library store.LibraryID = "library-local"
		slot                    = artwork.SlotPoster
	)
	data := []byte("manual artwork pinned before trash")
	if err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		MediaID: id, Slot: slot, SourceURL: artwork.UploadedSourceURL(data), Filter: &filter,
		WithArtworkLock: func(run func() error) error { return art.WithManualArtworkLock(ctx, id, slot, run) },
		ApplyArtwork: func() (func() error, error) {
			return art.ApplyAuthorizedManualArtwork(ctx, id, slot, data)
		},
		KeepOriginal: func() {
			if err := art.KeepAuthorizedArtworkOriginal(id, data); err != nil {
				t.Error(err)
			}
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.TrashMedia(ctx, id, filter); err != nil {
		t.Fatal(err)
	}
	path := art.ArtworkPath(id, slot)
	got, err := os.ReadFile(path) // #nosec G304 -- server-derived path under the test data directory.
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("fixture did not retain the pinned image in trash: %q, %v", got, err)
	}
	if _, err := art.UploadedCandidate(id, artwork.UploadedSourceURL(data)); err != nil {
		t.Fatalf("fixture did not retain the upload original in trash: %v", err)
	}
	if err := st.SetLibraryBacking(ctx, library, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := box.libEncrypt.Provision(string(library), libencrypt.UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	cipher := appLibEncryptDBCipher{manager: box.libEncrypt}
	if err := st.UnsealEncryptedLibraryDB(ctx, library, cipher); err != nil {
		t.Fatal(err)
	}
	if err := st.SealEncryptedLibraryDB(ctx, library, cipher); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("plaintext artwork or upload originals survive sealing: %v", err)
	}
}

func TestStartupDoesNotRepublishAnUnlockedArtworkCandidate(t *testing.T) {
	ctx := t.Context()
	cfg := testConfig(t)
	st, err := store.Open(ctx, cfg.DataDir, store.Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	art := artwork.NewService(st, nil, cfg.DataDir)
	filter := store.LibraryFilter{AllLibraries: true}
	const id store.MediaID = "media-alpha"
	const slot = artwork.SlotPoster
	const sourceURL = "https://images.example.test/picked.jpg"
	if err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		MediaID: id, Slot: slot, SourceURL: sourceURL, Filter: &filter,
		WithArtworkLock: func(run func() error) error { return art.WithManualArtworkLock(ctx, id, slot, run) },
		ApplyArtwork: func() (func() error, error) {
			return art.ApplyAuthorizedManualArtwork(ctx, id, slot, []byte("old pick"))
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetMediaFieldLock(ctx, id, store.ArtworkLockField(slot), false, filter); err != nil {
		t.Fatal(err)
	}
	if err := art.RevertManualArtwork(ctx, id, slot); err != nil {
		t.Fatal(err)
	}
	candidate, err := st.ArtworkCandidate(ctx, store.ArtworkCandidateID(id, slot, sourceURL), filter)
	if err != nil || !candidate.Applied {
		t.Fatalf("fixture did not leave an applied candidate after the unlock: %+v, %v", candidate, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	box, err := New(ctx, cfg, discardLogger(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = box.Close() })
	for _, path := range []string{art.ArtworkPath(id, slot), art.ArtworkPath(id, slot) + ".manual"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("startup recreated reverted artwork or its marker: %v", err)
		}
	}
	manual, err := box.store.ArtworkSlotManual(ctx, id, slot)
	if err != nil || manual {
		t.Fatalf("startup recreated manual provenance: %t, %v", manual, err)
	}
}
