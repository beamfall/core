package graph

import (
	"context"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// seedLockedCeilingFixture rates trackA "low" and trackB "high" in the Starlog
// plugin library and returns a scope whose locked ceiling allows only "low".
func seedLockedCeilingFixture(t *testing.T) (*Handler, *store.Store, stationRelatedFixture, auth.Scope) {
	t.Helper()
	st := storetest.Open(t)
	h := newStationTestHandler(t, st)
	fx := seedStationRelatedFixture(t, st)
	for id, rating := range map[store.MediaID]string{fx.trackA: "low", fx.trackB: "high"} {
		if err := st.SetMediaFields(context.Background(), id, []store.MediaField{{Name: "certification", Type: store.EntityFieldText, Text: rating}}); err != nil {
			t.Fatal(err)
		}
	}
	locked := defaultScope()
	locked.Certification = []store.CertificationConstraint{{PluginID: stationPluginID, Allowed: []string{"low"}, Locked: true}}
	return h, st, fx, locked
}

// File paths and fingerprints are not handed to a profile for a title its
// locked ceiling refuses to play (CORE-4554).
func TestMediaFilesAndTracksRefuseOverCeilingItemInLockedMode(t *testing.T) {
	t.Parallel()
	h, _, fx, locked := seedLockedCeilingFixture(t)
	ctx := context.Background()
	req := func(id store.MediaID) request { return request{Variables: map[string]any{"mediaID": string(id)}} }

	if files, err := h.mediaFiles(ctx, locked, req(fx.trackA)); err != nil || len(files) == 0 {
		t.Fatalf("in-ceiling mediaFiles = %v, %v", files, err)
	}
	if _, err := h.mediaTracks(ctx, locked, req(fx.trackA)); err != nil {
		t.Fatalf("in-ceiling mediaTracks: %v", err)
	}
	if files, err := h.mediaFiles(ctx, locked, req(fx.trackB)); err == nil {
		t.Fatalf("mediaFiles for an over-ceiling item returned %v in locked mode", files)
	}
	if _, err := h.mediaTracks(ctx, locked, req(fx.trackB)); err == nil {
		t.Fatal("mediaTracks for an over-ceiling item were served in locked mode")
	}
}

// A play-media command is refused for an over-ceiling title in locked mode,
// though browse still lists it (CORE-4554 part 2).
func TestSessionControlPlayMediaRefusesOverCeilingItemInLockedMode(t *testing.T) {
	t.Parallel()
	h, st, fx, locked := seedLockedCeilingFixture(t)
	ctx := context.Background()
	recordActive(t, st, "session-default", "profile-default", "device-tv", "media-direct", fx.trackA, false)
	now := time.Now().UTC()

	if _, _, anchor, _, err := h.authorizeSessionControl(ctx, locked, "session-default", store.SessionCommandPlayMedia, store.SessionControlArgs{MediaID: fx.trackA}, now, false); err != nil || anchor != fx.trackA {
		t.Fatalf("in-ceiling play-media anchor=%q err=%v", anchor, err)
	}
	if _, _, _, _, err := h.authorizeSessionControl(ctx, locked, "session-default", store.SessionCommandPlayMedia, store.SessionControlArgs{MediaID: fx.trackB}, now, false); err == nil {
		t.Fatal("play-media for an over-ceiling item was authorized in locked mode")
	}
}

// A locked ceiling hides over-ceiling podcast episodes from a subscription's
// entry list, which carries no locked flag (CORE-4554).
func TestSubscriptionEntriesHideOverCeilingEpisodeInLockedMode(t *testing.T) {
	t.Parallel()
	fx := newFeedFixture(t)
	fx.handler.feedCatalogue = nil
	ctx := t.Context()
	library, err := fx.st.CreateLibrary(ctx, "Feed Library", false, "example-feeds", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	sub, err := fx.st.AddSubscription(ctx, store.Subscription{LibraryID: library.ID, FeedURL: secretFeedURL, Root: "/media/Feed"}, now)
	if err != nil {
		t.Fatal(err)
	}
	created, err := fx.st.UpsertSubscriptionCatalog(ctx, sub.ID, []store.FeedCatalogEntry{
		{GUID: "ok", Title: "Ok"},
		{GUID: "adult", Title: "Adult", Position: 1},
	}, now)
	if err != nil || len(created) != 2 {
		t.Fatalf("seed feed: %d entries, %v", len(created), err)
	}
	for i, rating := range []string{"allowed", "blocked"} {
		if err := fx.st.SetMediaFields(ctx, created[i].MediaID, []store.MediaField{{Name: "certification", Type: store.EntityFieldText, Text: rating}}); err != nil {
			t.Fatal(err)
		}
	}
	scope := defaultScope()
	scope.AllLibraries = true
	scope.Certification = []store.CertificationConstraint{{PluginID: "example-feeds", Allowed: []string{"allowed"}, Locked: true}}
	items, err := fx.handler.subscriptionEntries(ctx, scope, request{Variables: map[string]any{"subscriptionID": string(sub.ID)}})
	if err != nil || len(items) != 1 || items[0].MediaID != string(created[0].MediaID) {
		t.Fatalf("subscriptionEntries = %+v, %v; want only the allowed episode", items, err)
	}
}

// Entity relations list an over-ceiling Media but must flag it locked, as
// browse cards do (CORE-4554).
func TestEntityRelationsFlagOverCeilingMediaLocked(t *testing.T) {
	t.Parallel()
	h, st, fx, locked := seedLockedCeilingFixture(t)
	if err := st.UpsertEntityRelation(context.Background(), store.EntityRelation{FromEntityID: fx.genreID, Name: "classifies", ToMediaID: fx.trackB}); err != nil {
		t.Fatal(err)
	}
	rows, err := h.entityRelations(context.Background(), locked, request{Variables: map[string]any{"entityID": string(fx.genreID)}})
	if err != nil {
		t.Fatal(err)
	}
	flags := map[string]bool{}
	for _, row := range rows {
		if row.Media != nil {
			flags[row.Media.ID] = row.Media.Locked
		}
	}
	if len(flags) == 0 {
		t.Fatal("no related media listed")
	}
	if lk, ok := flags[string(fx.trackA)]; !ok || lk {
		t.Fatalf("in-ceiling media listed=%v locked=%v, want listed and unlocked", ok, lk)
	}
	if lk, ok := flags[string(fx.trackB)]; !ok || !lk {
		t.Fatalf("over-ceiling media listed=%v locked=%v, want listed and locked", ok, lk)
	}
}
