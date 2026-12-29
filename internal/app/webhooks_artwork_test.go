package app

import (
	"errors"
	"testing"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestWebhookArtworkUsesTheNotificationLibrary(t *testing.T) {
	t.Parallel()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	art := artwork.NewService(st, nil, dataDir)
	const id = store.MediaID("media-alpha")
	ctx := store.WithArtworkOwner(t.Context(), "library-local")
	if err := art.ImportArtwork(ctx, id, artwork.SlotPoster, []byte("previous")); err != nil {
		t.Fatal(err)
	}
	source := webhookArtwork{store: st, artwork: art}
	if attachment, err := source.Artwork(ctx, id); err != nil || attachment == nil || string(attachment.Data) != "previous" {
		t.Fatalf("attachment = %+v, %v", attachment, err)
	}
	storetest.MoveMediaToLibrary(t, dataDir, id, "library-archive")
	if attachment, err := source.Artwork(ctx, id); !errors.Is(err, store.ValidationError("media not found")) || attachment != nil {
		t.Fatalf("stale attachment = %+v, %v", attachment, err)
	}
}

// A Library restricted between the event and the attachment read is hidden
// from the unrevealed grant, so its artwork never leaves the server.
func TestWebhookArtworkSkipsLibraryRestrictedAfterEvent(t *testing.T) {
	t.Parallel()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	art := artwork.NewService(st, nil, dataDir)
	const id = store.MediaID("media-alpha")
	ctx := store.WithArtworkOwner(t.Context(), "library-local")
	if err := art.ImportArtwork(ctx, id, artwork.SlotPoster, []byte("previous")); err != nil {
		t.Fatal(err)
	}
	source := webhookArtwork{store: st, artwork: art}
	db := storetest.OpenDataDirDB(t, dataDir, "catalog.db")
	if _, err := db.ExecContext(t.Context(), `UPDATE library SET is_restricted = 1 WHERE id = ?`, "library-local"); err != nil {
		t.Fatal(err)
	}
	if attachment, err := source.Artwork(ctx, id); err == nil || attachment != nil {
		t.Fatalf("restricted Library attachment = %+v, %v", attachment, err)
	}
}

// A Library restricted after the visibility read but before the attachment
// opens is refused by the guard that opens the file.
func TestWebhookArtworkRefusesLibraryRestrictedBeforeOpen(t *testing.T) {
	t.Parallel()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	art := artwork.NewService(st, nil, dataDir)
	const id = store.MediaID("media-alpha")
	ctx := store.WithArtworkOwner(t.Context(), "library-local")
	if err := art.ImportArtwork(ctx, id, artwork.SlotPoster, []byte("previous")); err != nil {
		t.Fatal(err)
	}
	db := storetest.OpenDataDirDB(t, dataDir, "catalog.db")
	source := webhookArtwork{store: st, artwork: art, visibleHook: func() {
		if _, err := db.ExecContext(t.Context(), `UPDATE library SET is_restricted = 1 WHERE id = ?`, "library-local"); err != nil {
			t.Fatal(err)
		}
	}}
	if attachment, err := source.Artwork(ctx, id); err == nil || attachment != nil {
		t.Fatalf("restricted Library attachment = %+v, %v", attachment, err)
	}
}
