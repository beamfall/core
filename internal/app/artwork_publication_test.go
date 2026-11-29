package app

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/store"
)

func TestStartupRecoversHealthyArtworkDespiteObstructedSlot(t *testing.T) {
	ctx := t.Context()
	cfg := testConfig(t)
	cfg.SeedDevelopmentData = true
	st, err := store.Open(ctx, cfg.DataDir, store.Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	art := artwork.NewService(st, nil, cfg.DataDir)
	filter := store.LibraryFilter{Revealed: true, AllLibraries: true}
	const slot = artwork.SlotPoster
	const badID store.MediaID = "media-alpha"
	const goodID store.MediaID = "media-archive"
	data := []byte("normalized artwork")
	for _, id := range []store.MediaID{badID, goodID} {
		dst := art.ArtworkPath(id, slot)
		obstruction := dst + ".manual"
		if err := os.MkdirAll(obstruction, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(obstruction, "child"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte("old artwork"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
			MediaID: id, Slot: slot, SourceURL: "https://images.example.test/picked.jpg", Filter: &filter,
			WithArtworkLock: func(run func() error) error { return art.WithManualArtworkLock(ctx, id, slot, run) },
			StageArtwork:    func() ([]byte, error) { return art.StageManualArtwork(ctx, id, slot, data) },
			PublishArtwork:  art.PublishAuthorizedManualArtwork,
		})
		var pathErr *os.PathError
		if !errors.As(err, &pathErr) || pathErr.Path != obstruction {
			t.Fatalf("pin for %s did not hit the obstruction: %v", id, err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(art.ArtworkPath(goodID, slot) + ".manual"); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	box, err := New(ctx, cfg, slog.New(slog.NewTextHandler(&logs, nil)), nil)
	if err != nil {
		t.Fatalf("startup with a persistent slot error: %v", err)
	}
	t.Cleanup(func() { _ = box.Close() })
	if !strings.Contains(logs.String(), "artwork publication recovery failed") {
		t.Fatalf("startup omitted the recovery failure: %s", logs.String())
	}
	reopened := artwork.NewService(box.store, nil, cfg.DataDir)
	if _, err := box.store.Media(ctx, goodID, filter); err != nil {
		t.Fatalf("healthy Media is unavailable: %v", err)
	}
	path, err := reopened.ArtworkDerivative(ctx, goodID, slot, artwork.BucketOriginal)
	if err != nil || box.store.ArtworkPublicationPending(ctx, goodID, slot) {
		t.Fatalf("healthy slot was skipped: %v", err)
	}
	got, err := os.ReadFile(path) // #nosec G304 -- server-derived path under the test data directory.
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("recovered healthy artwork = %q, %v", got, err)
	}
	if !box.store.ArtworkPublicationPending(ctx, badID, slot) {
		t.Fatal("failed artwork lost its retry intent")
	}
	if _, ok := reopened.ResolveSlot(badID, slot); ok {
		t.Fatal("failed artwork slot resolved to stale bytes")
	}
	if _, err := reopened.ArtworkDerivative(ctx, badID, slot, artwork.BucketOriginal); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed artwork derivative was available: %v", err)
	}
}
