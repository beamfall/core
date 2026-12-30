package graph

import (
	"context"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	sdk "github.com/beamfall/plugin-sdk"
)

// TestNextItemDescriptionReadsArtistAndArtworkFromTheCatalog pins CORE-3350:
// the Up Next decoration names the artist linked by the plugin's declared
// artist relation and the item's stored artwork serve URL, and an item with
// neither gets the zero value.
func TestNextItemDescriptionReadsArtistAndArtworkFromTheCatalog(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	registry, err := newTestPluginRegistry([]plugin.Bundle{{
		ID:           "tunes",
		Version:      "1.0.0",
		DisplayName:  plugin.L("Tunes"),
		MediaLabel:   plugin.L("Track"),
		MediaClasses: []string{"audio"},
		EntityKinds: []plugin.EntityKind{{
			Name:      "artist",
			Archetype: "person",
			Relations: []plugin.RelationSpec{{Name: "appears-on", ToKind: plugin.MediaKindName}},
		}},
		Layouts:       []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		ScrobbleMatch: &sdk.ScrobbleMatchSpec{ArtistConfirm: []string{"appears-on"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry),
		auth.NewService(st),
		st,
		registry,
	)
	ctx := context.Background()
	library, err := st.CreateLibrary(ctx, "Tunes", false, "tunes", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	importTrack := func(path, title, fp string) store.MediaID {
		m, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: library.ID, Path: path, Title: title, Container: "flac", Codec: "flac",
			Class: store.MediaClassAudio, ContentFingerprint: fp, DurationSecondsHint: 200,
		})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	credited := importTrack("/music/credited.flac", "Credited", "fp-next-credited")
	bare := importTrack("/music/bare.flac", "Bare", "fp-next-bare")
	if err := st.UpsertEntity(ctx, store.Entity{ID: "entity-next-artist", LibraryID: library.ID, Kind: "artist", Title: "Juniper Static"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, store.EntityRelation{FromEntityID: "entity-next-artist", Name: "appears-on", ToMediaID: credited}); err != nil {
		t.Fatal(err)
	}
	handler.SetArtwork(fakeArtworkLocator{media: map[store.MediaID]map[string]bool{
		credited: {artwork.SlotPoster: true},
	}})

	got := handler.NextItemDescription(ctx, defaultScope(), credited)
	if got.Artist != "Juniper Static" {
		t.Fatalf("Artist = %q, want Juniper Static", got.Artist)
	}
	wantArt := "/api/media/artwork/" + string(credited) + "/" + artwork.SlotPoster + "?v=" + fakeArtworkVersion
	if got.ArtworkURL != wantArt {
		t.Fatalf("ArtworkURL = %q, want %q", got.ArtworkURL, wantArt)
	}

	if got := handler.NextItemDescription(ctx, defaultScope(), bare); got.Artist != "" || got.ArtworkURL != "" {
		t.Fatalf("bare item description = %+v, want zero", got)
	}

	// The artist read uses the caller's Library filter: a scope that cannot
	// see the Library gets no artist.
	blind := auth.Scope{ProfileID: "profile-default", LibraryIDs: []store.LibraryID{"library-other"}, Revealed: true}
	if got := handler.NextItemDescription(ctx, blind, credited); got.Artist != "" {
		t.Fatalf("out-of-scope Artist = %q, want empty", got.Artist)
	}
}
