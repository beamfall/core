package app

import (
	"errors"
	"testing"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestWebhookArtworkUsesTheNotificationLibrary(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	art := artwork.NewService(st, nil, dataDir)
	const id = store.MediaID("media-alpha")
	ctx := store.WithArtworkOwner(t.Context(), "library-local")
	if err := art.ImportArtwork(ctx, id, artwork.SlotPoster, []byte("previous")); err != nil {
		t.Fatal(err)
	}
	source := webhookArtwork{artwork: art}
	if attachment, err := source.Artwork(ctx, id); err != nil || attachment == nil || string(attachment.Data) != "previous" {
		t.Fatalf("attachment = %+v, %v", attachment, err)
	}
	storetest.MoveMediaToLibrary(t, dataDir, id, "library-archive")
	if attachment, err := source.Artwork(ctx, id); !errors.Is(err, store.ValidationError("media not found")) || attachment != nil {
		t.Fatalf("stale attachment = %+v, %v", attachment, err)
	}
}
