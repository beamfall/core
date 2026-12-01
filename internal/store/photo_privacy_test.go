package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// photoPrivacyFixture is one photo in the seed's restricted archive Library,
// carrying what the Photos plugin derives: a capture date a year ago today
// (on-this-day), a place field, an Album and a Place Entity, a Collection and
// a Favorite.
type photoPrivacyFixture struct {
	photo      MediaID
	album      EntityID
	place      EntityID
	collection CollectionID
}

func seedPrivatePhoto(t *testing.T, st *Store) photoPrivacyFixture {
	t.Helper()
	ctx := context.Background()
	today := time.Date(2026, time.June, 16, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return today }
	// The Photos plugin opts albums and places into entity search.
	if err := st.RegisterEntityKindPolicies(ctx, []EntityKindPolicy{
		{Kind: "album", FullTextSearchable: true}, {Kind: "location", FullTextSearchable: true},
	}); err != nil {
		t.Fatal(err)
	}

	const path = "/photos/private/secret-cove.jpg"
	photo, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-archive", Path: path, Title: "Secret Cove", Container: "jpg",
		Class: MediaClassImage, ContentFingerprint: HashMediaFilePath(path),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMediaFields(ctx, photo.ID, []MediaField{
		{Name: "capture-date", Type: EntityFieldDate, Date: today.AddDate(-1, 0, 0)},
		{Name: "place", Type: EntityFieldText, Text: "Quietharbour"},
	}); err != nil {
		t.Fatal(err)
	}
	fx := photoPrivacyFixture{photo: photo.ID, album: "entity-private-album", place: "entity-private-place"}
	for _, entity := range []Entity{
		{ID: fx.album, LibraryID: "library-archive", Kind: "album", Title: "Hidden Honeymoon"},
		{ID: fx.place, LibraryID: "library-archive", Kind: "location", Title: "Quietharbour"},
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	for _, relation := range []EntityRelation{
		{FromEntityID: fx.album, Name: "contains", ToMediaID: photo.ID},
		{FromEntityID: fx.place, Name: "located-in", ToMediaID: photo.ID, Cardinality: "one"},
	} {
		if err := st.UpsertEntityRelation(ctx, relation); err != nil {
			t.Fatal(err)
		}
	}
	revealed := LibraryFilter{Revealed: true, AllLibraries: true}
	collection, err := st.CreateCollection(ctx, Collection{LibraryID: "library-archive", Name: "Private picks"}, today)
	if err != nil {
		t.Fatal(err)
	}
	fx.collection = collection.ID
	if _, err := st.AddCollectionMedia(ctx, collection.ID, []MediaID{photo.ID}, revealed, today); err != nil {
		t.Fatal(err)
	}
	if err := st.SetMediaFavorite(ctx, "profile-default", photo.ID, true, revealed); err != nil {
		t.Fatal(err)
	}
	return fx
}

// photoReadPaths runs every read path a Photos client reaches and reports, per
// path, whether the private photo or its Album or Place showed up.
func photoReadPaths(t *testing.T, st *Store, filter LibraryFilter, fx photoPrivacyFixture) map[string]bool {
	t.Helper()
	ctx := context.Background()
	private := func(items []SourceItem) bool {
		return slices.ContainsFunc(items, func(item SourceItem) bool {
			return item.ID == fx.photo || item.ID == MediaID(fx.album) || item.ID == MediaID(fx.place)
		})
	}
	source := func(query SourceQuery) bool {
		items, err := st.SourceItems(ctx, filter, query)
		if errors.Is(err, errVisibleEntityNotFound) {
			// An invisible context Entity reads as missing, not as empty.
			return false
		}
		if err != nil {
			t.Fatalf("SourceItems(%+v): %v", query, err)
		}
		return private(items)
	}
	seen := map[string]bool{
		"all-items":              source(SourceQuery{Kind: "all-items"}),
		"all-items title search": source(SourceQuery{Kind: "all-items", Query: "Secret Cove"}),
		"recently-added":         source(SourceQuery{Kind: "recently-added"}),
		"recently-added scoped":  source(SourceQuery{Kind: "recently-added", LibraryID: "library-archive"}),
		"on-this-day":            source(SourceQuery{Kind: "on-this-day"}),
		"random":                 source(SourceQuery{Kind: "random", Seed: "photos"}),
		"albums":                 source(SourceQuery{Kind: "entity-items", EntityKind: "album"}),
		"places":                 source(SourceQuery{Kind: "entity-items", EntityKind: "location"}),
		"album photos":           source(SourceQuery{Kind: "entity-media", EntityID: fx.album}),
		"place photos":           source(SourceQuery{Kind: "entity-media", EntityID: fx.place}),
		"collection":             source(SourceQuery{Kind: "collection", Value: string(fx.collection)}),
		"favorites":              source(SourceQuery{Kind: "favorites", ProfileID: "profile-default"}),
	}
	for name, text := range map[string]string{"search title": "Secret Cove"} {
		items, err := st.SearchMedia(ctx, filter, text, 50)
		if err != nil {
			t.Fatal(err)
		}
		seen[name] = private(items)
	}
	for name, text := range map[string]string{"entity search album": "Hidden Honeymoon", "entity search place": "Quietharbour"} {
		items, err := st.SearchEntities(ctx, filter, text, 50)
		if err != nil {
			t.Fatal(err)
		}
		seen[name] = private(items)
	}
	browse, err := st.LibraryBrowse(ctx, filter, LibraryBrowseQuery{LibraryID: "library-archive", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	// A count alone reveals that a private Library holds photos.
	seen["library browse"] = browse.Total > 0 || private(browse.Items)
	albums, err := st.LibraryEntities(ctx, filter, LibraryEntitiesQuery{LibraryID: "library-archive", Kind: "album", Kinds: []string{"album"}, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	seen["library albums"] = albums.Total > 0 || len(albums.Items) > 0
	_, err = st.Media(ctx, fx.photo, filter)
	seen["media by id"] = err == nil
	_, err = st.Entity(ctx, fx.album, filter)
	seen["album by id"] = err == nil
	return seen
}

// TestPrivatePhotosNeverLeak pins that a photo in a restricted Library stays
// out of every Photos read path for a session that has not revealed it, a
// Profile not granted the Library and a Sealed Library, while the revealed
// adult sees it on each path, so no leak assertion is vacuous.
func TestPrivatePhotosNeverLeak(t *testing.T) {
	st := openSeeded(t)
	fx := seedPrivatePhoto(t, st)

	for path, seen := range photoReadPaths(t, st, LibraryFilter{Revealed: true, AllLibraries: true}, fx) {
		if !seen {
			t.Errorf("revealed %s did not return the photo, so its leak check is vacuous", path)
		}
	}
	for name, filter := range map[string]LibraryFilter{
		"unrevealed": {AllLibraries: true},
		"ungranted":  {Revealed: true, AllowedIDs: []LibraryID{"library-local"}},
		"sealed":     {Revealed: true, AllLibraries: true, SealedIDs: []LibraryID{"library-archive"}},
	} {
		for path, seen := range photoReadPaths(t, st, filter, fx) {
			if seen {
				t.Errorf("%s session: %s leaked the private photo", name, path)
			}
		}
	}
}
