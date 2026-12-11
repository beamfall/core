package identify_test

import (
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// albumBundles declares a one-cardinality album → Media relation hydrated
// from the lookup document's root, the shape a release-scoped track lookup
// uses (CORE-3814).
func albumBundles() fakeBundles {
	bundles := demoBundles(plugin.ScraperSpec{ID: "lookup", EntityMaps: []plugin.EntityMap{
		{Kind: "album", Relation: "album-track", Path: "$", NamePath: "title"},
	}})
	demo := bundles["demo"]
	demo.EntityKinds = []plugin.EntityKind{{Name: "album", Archetype: "collection",
		Relations: []plugin.RelationSpec{{Name: "album-track", ToKind: plugin.MediaKindName, Cardinality: "one"}}}}
	bundles["demo"] = demo
	return bundles
}

func albumLookup(album string) scrape.Result {
	return scrape.Result{
		Fields:   map[string]any{"title": "Song"},
		Entities: []scrape.EntityResult{{Kind: "album", Relation: "album-track", Name: album}},
	}
}

func albumLinks(t *testing.T, st *store.Store, media store.MediaID) []store.RelatedEntity {
	t.Helper()
	rows, err := st.EntitiesForMedia(t.Context(), media, "album-track", store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func assignRequest(ordinal *store.MediaOrdinal, lock bool) identify.FixMatchRequest {
	req := identify.FixMatchRequest{
		RequestID: "assign-release", MediaID: "media-alpha", PluginID: "demo", ScraperID: "lookup",
		CandidateID: "rec-1", Ordinal: ordinal, Actor: "profile-default",
		Filter: store.LibraryFilter{AllLibraries: true, Revealed: true},
	}
	if lock {
		req.RelationLock = &identify.RelationLock{
			Activity: store.ActivityEntry{OperationID: "mutation-assign", OccurredAt: time.Now(), ProfileID: "profile-default"},
			Filter:   store.LibraryFilter{AllLibraries: true},
		}
	}
	return req
}

func TestFixMatchOnParentRowPersistsParentAndLocksAlbumLink(t *testing.T) {
	st := storetest.Open(t)
	ctx := t.Context()
	engine := &fakeEngine{lookupResult: albumLookup("Album B")}
	service := identify.NewService(engine, albumBundles(), st)
	service.SetEntities(st)

	ordinal := &store.MediaOrdinal{Sequence: "2", Index: 3, Parent: "rel-2"}
	if err := service.ApplyFixMatchRequest(ctx, assignRequest(ordinal, true)); err != nil {
		t.Fatal(err)
	}
	if engine.seenVars.Parent != "rel-2" || engine.seenVars.Sequence != "2" || engine.seenVars.Index != 3 {
		t.Fatalf("lookup vars = %+v, want the chosen parent and ordinal", engine.seenVars)
	}
	stored, err := st.MediaOperatorOrdinal(ctx, "media-alpha")
	if err != nil || stored == nil || stored.Parent != "rel-2" || stored.Index != 3 {
		t.Fatalf("stored ordinal = %+v, %v; want parent rel-2", stored, err)
	}
	if rows := albumLinks(t, st, "media-alpha"); len(rows) != 1 || rows[0].Entity.Title != "Album B" || !rows[0].OperatorLocked {
		t.Fatalf("album links = %+v, want Album B operator-locked", rows)
	}

	// A refresh looks up the stored parent again, and a provider that now
	// names another album cannot move the locked link.
	engine.seenVars = scrape.Variables{}
	engine.lookupResult = albumLookup("Album C")
	if err := service.Apply(ctx, "media-alpha", "demo", "lookup", "rec-1"); err != nil {
		t.Fatal(err)
	}
	if engine.seenVars.Parent != "rel-2" {
		t.Fatalf("refresh lookup vars = %+v, want the stored parent", engine.seenVars)
	}
	if rows := albumLinks(t, st, "media-alpha"); len(rows) != 1 || rows[0].Entity.Title != "Album B" || !rows[0].OperatorLocked {
		t.Fatalf("album links after refresh = %+v, want Album B still locked", rows)
	}
}

// A retried parent-keyed Fix Match arrives with a fresh operation ID, and the
// album link it locked the first time records no second activity (CORE-4141).
func TestRetriedFixMatchOnParentRowLocksAlbumLinkOnce(t *testing.T) {
	st := storetest.Open(t)
	ctx := t.Context()
	service := identify.NewService(&fakeEngine{lookupResult: albumLookup("Album B")}, albumBundles(), st)
	service.SetEntities(st)

	ordinal := &store.MediaOrdinal{Sequence: "2", Index: 3, Parent: "rel-2"}
	for _, operation := range []string{"mutation-assign", "mutation-assign-retry"} {
		req := assignRequest(ordinal, true)
		req.RelationLock.Activity.OperationID = operation
		if err := service.ApplyFixMatchRequest(ctx, req); err != nil {
			t.Fatalf("%s: %v", operation, err)
		}
	}
	if rows := albumLinks(t, st, "media-alpha"); len(rows) != 1 || rows[0].Entity.Title != "Album B" || !rows[0].OperatorLocked {
		t.Fatalf("album links = %+v, want Album B operator-locked", rows)
	}
	entries, err := st.ActivityEntries(ctx, store.ActivityQuery{Filter: store.LibraryFilter{AllLibraries: true}})
	if err != nil {
		t.Fatal(err)
	}
	var locks []string
	for _, entry := range entries {
		if entry.Action == store.ActivitySetMediaRelation {
			locks = append(locks, entry.OperationID)
		}
	}
	if !slices.Equal(locks, []string{"mutation-assign"}) {
		t.Fatalf("relation lock activity = %q, want only the first apply's", locks)
	}
}

func TestFixMatchWithoutParentLeavesAlbumLinkUnlocked(t *testing.T) {
	st := storetest.Open(t)
	engine := &fakeEngine{lookupResult: albumLookup("Album B")}
	service := identify.NewService(engine, albumBundles(), st)
	service.SetEntities(st)

	if err := service.ApplyFixMatchRequest(t.Context(), assignRequest(&store.MediaOrdinal{Sequence: "2", Index: 3}, true)); err != nil {
		t.Fatal(err)
	}
	if rows := albumLinks(t, st, "media-alpha"); len(rows) != 1 || rows[0].OperatorLocked {
		t.Fatalf("album links = %+v, want one hydrated, unlocked link", rows)
	}
}

// An album map's KindRelations link the album it hydrated to the artists a
// sibling map hydrated from the release's credit, and a later lookup with
// another credit replaces those links (CORE-3814).
func TestKindRelationsLinkHydratedEntitiesToSiblings(t *testing.T) {
	st := storetest.Open(t)
	ctx := t.Context()
	bundles := demoBundles(plugin.ScraperSpec{ID: "lookup", EntityMaps: []plugin.EntityMap{
		{Kind: "album", Relation: "album-track", Path: "$", NamePath: "title", KindRelations: map[string]string{"album-artist": "artist-credit"}},
		{Kind: "artist", Relation: "artist-credit", Path: "credits", NamePath: "name"},
	}})
	demo := bundles["demo"]
	demo.EntityKinds = []plugin.EntityKind{
		{Name: "album", Archetype: "collection", Relations: []plugin.RelationSpec{
			{Name: "album-track", ToKind: plugin.MediaKindName, Cardinality: "one"},
			{Name: "album-artist", ToKind: "artist", Cardinality: "many"},
		}},
		{Name: "artist", Archetype: "person", Relations: []plugin.RelationSpec{
			{Name: "artist-credit", ToKind: plugin.MediaKindName, Cardinality: "many"},
		}},
	}
	bundles["demo"] = demo
	lookup := func(artists ...string) scrape.Result {
		result := scrape.Result{Fields: map[string]any{"title": "Song"}}
		album := scrape.EntityResult{Kind: "album", Relation: "album-track", Name: "Album B", LinkRelations: []string{"album-artist"}}
		for i, name := range artists {
			result.Entities = append(result.Entities, scrape.EntityResult{Kind: "artist", Relation: "artist-credit", Name: name})
			album.Links = append(album.Links, scrape.EntityLink{Relation: "album-artist", Kind: "artist", Name: name, SortOrder: new(i)})
		}
		result.Entities = append([]scrape.EntityResult{album}, result.Entities...)
		return result
	}
	engine := &fakeEngine{lookupResult: lookup("Artist One", "Artist Two")}
	service := identify.NewService(engine, bundles, st)
	service.SetEntities(st)
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	artistsOfAlbum := func() []string {
		t.Helper()
		albums := albumLinks(t, st, "media-alpha")
		if len(albums) != 1 {
			t.Fatalf("album links = %+v, want one", albums)
		}
		related, err := st.RelatedEntities(ctx, albums[0].Entity.ID, "album-artist", filter)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, entity := range related {
			names = append(names, entity.Entity.Title)
		}
		return names
	}

	if err := service.Apply(ctx, "media-alpha", "demo", "lookup", "rec-1"); err != nil {
		t.Fatal(err)
	}
	if got := artistsOfAlbum(); !slices.Equal(got, []string{"Artist One", "Artist Two"}) {
		t.Fatalf("album artists = %v", got)
	}
	engine.lookupResult = lookup("Artist Three")
	if err := service.Apply(ctx, "media-alpha", "demo", "lookup", "rec-1"); err != nil {
		t.Fatal(err)
	}
	if got := artistsOfAlbum(); !slices.Equal(got, []string{"Artist Three"}) {
		t.Fatalf("album artists after a new credit = %v, want the new credit only", got)
	}
}
