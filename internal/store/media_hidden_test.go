package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// hiddenPhotoFixture is one photo in the shared, unrestricted local Library
// that profile-owner has Hidden, an Album and a Place that hold it, a
// household Collection that holds it with it as cover, and a private
// Collection of the owner's.
type hiddenPhotoFixture struct {
	photo     MediaID
	album     EntityID
	place     EntityID
	household CollectionID
	private   CollectionID
}

const (
	hiddenOwner ProfileID = "profile-owner"
	hiddenOther ProfileID = "profile-other"
)

func hiddenViewer(profile ProfileID, revealed bool) LibraryFilter {
	return LibraryFilter{AllLibraries: true, Revealed: revealed, ViewerProfileID: profile}
}

func seedHiddenPhoto(t *testing.T, st *Store) hiddenPhotoFixture {
	t.Helper()
	ctx := context.Background()
	today := time.Date(2026, time.June, 16, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return today }
	if err := st.RegisterEntityKindPolicies(ctx, []EntityKindPolicy{
		{Kind: "album", FullTextSearchable: true}, {Kind: "location", FullTextSearchable: true},
	}); err != nil {
		t.Fatal(err)
	}
	const path = "/photos/shared/secret-cove.jpg"
	photo, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: "Secret Cove", Container: "jpg",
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
	fx := hiddenPhotoFixture{photo: photo.ID, album: "entity-hidden-album", place: "entity-hidden-place"}
	for _, entity := range []Entity{
		{ID: fx.album, LibraryID: "library-local", Kind: "album", Title: "Honeymoon"},
		{ID: fx.place, LibraryID: "library-local", Kind: "location", Title: "Quietharbour"},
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
	owner := hiddenViewer(hiddenOwner, false)
	household, err := st.CreateCollection(ctx, Collection{LibraryID: "library-local", Name: "Summer"}, today)
	if err != nil {
		t.Fatal(err)
	}
	private, err := st.CreateCollection(ctx, Collection{LibraryID: "library-local", Name: "Just mine", OwnerProfileID: hiddenOwner}, today)
	if err != nil {
		t.Fatal(err)
	}
	fx.household, fx.private = household.ID, private.ID
	for _, collection := range []CollectionID{household.ID, private.ID} {
		if _, err := st.AddCollectionMedia(ctx, collection, []MediaID{photo.ID}, owner, today); err != nil {
			t.Fatal(err)
		}
	}
	cover := photo.ID
	if _, err := st.UpdateCollection(ctx, household.ID, CollectionPatch{CoverMediaID: &cover}, today); err != nil {
		t.Fatal(err)
	}
	for _, profile := range []ProfileID{hiddenOwner, hiddenOther} {
		if err := st.SetMediaFavorite(ctx, profile, photo.ID, true, hiddenViewer(profile, false)); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetMediaHidden(ctx, hiddenOwner, photo.ID, true, owner); err != nil {
		t.Fatal(err)
	}
	return fx
}

// hiddenReadPaths runs every read path a Photos client reaches and reports,
// per path, whether the Hidden photo, a count that includes it, or the
// owner's private Collection showed up.
func hiddenReadPaths(t *testing.T, st *Store, filter LibraryFilter, fx hiddenPhotoFixture) map[string]bool {
	t.Helper()
	ctx := context.Background()
	has := func(items []SourceItem) bool {
		return slices.ContainsFunc(items, func(item SourceItem) bool { return item.ID == fx.photo })
	}
	source := func(query SourceQuery) bool {
		query.ProfileID = filter.ViewerProfileID
		items, err := st.SourceItems(ctx, filter, query)
		if err != nil {
			t.Fatalf("SourceItems(%+v): %v", query, err)
		}
		return has(items)
	}
	seen := map[string]bool{
		"all-items":              source(SourceQuery{Kind: "all-items"}),
		"all-items title search": source(SourceQuery{Kind: "all-items", Query: "Secret Cove"}),
		"recently-added":         source(SourceQuery{Kind: "recently-added"}),
		"recently-added scoped":  source(SourceQuery{Kind: "recently-added", LibraryID: "library-local"}),
		"on-this-day":            source(SourceQuery{Kind: "on-this-day"}),
		"random":                 source(SourceQuery{Kind: "random", Seed: "photos"}),
		"album photos":           source(SourceQuery{Kind: "entity-media", EntityID: fx.album}),
		"place photos":           source(SourceQuery{Kind: "entity-media", EntityID: fx.place}),
		"household collection":   source(SourceQuery{Kind: "collection", Value: string(fx.household)}),
		"favorites":              source(SourceQuery{Kind: "favorites"}),
	}
	items, err := st.SourceItems(ctx, filter, SourceQuery{Kind: "collection", Value: string(fx.private), ProfileID: filter.ViewerProfileID})
	seen["private collection"] = err == nil && has(items)
	_, err = st.VisibleCollection(ctx, fx.private, false, filter)
	seen["private collection by id"] = err == nil
	mine, err := st.CollectionsForProfile(ctx, "library-local", filter.ViewerProfileID, false)
	if err != nil {
		t.Fatal(err)
	}
	seen["private collection listed"] = slices.ContainsFunc(mine, func(c Collection) bool { return c.ID == fx.private })
	household, err := st.VisibleCollection(ctx, fx.household, false, filter)
	if err != nil {
		t.Fatal(err)
	}
	cover, err := st.VisibleCollectionCover(ctx, household, filter)
	seen["household collection cover"] = err == nil && cover == fx.photo
	searched, err := st.SearchMedia(ctx, filter, "Secret Cove", 50)
	if err != nil {
		t.Fatal(err)
	}
	seen["search title"] = has(searched)
	browse, err := st.LibraryBrowse(ctx, filter, LibraryBrowseQuery{
		LibraryID: "library-local", Text: "Secret Cove", FacetFields: []string{"place"}, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	seen["library browse"] = browse.Total > 0 || has(browse.Items)
	seen["library browse facet"] = slices.ContainsFunc(browse.Facets.Fields, func(f LibraryBrowseFieldFacet) bool {
		return slices.Contains(f.Values, "Quietharbour")
	})
	albums, err := st.LibraryEntities(ctx, filter, LibraryEntitiesQuery{LibraryID: "library-local", Kind: "album", Kinds: []string{"album"}, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	seen["album media count"] = slices.ContainsFunc(albums.Items, func(e LibraryEntity) bool {
		return e.Item.ID == MediaID(fx.album) && e.MediaCount > 0
	})
	_, err = st.Media(ctx, fx.photo, filter)
	seen["media by id"] = err == nil
	playback := filter
	playback.PlaybackGate = true
	_, err = st.Media(ctx, fx.photo, playback)
	seen["media bytes"] = err == nil
	batch, err := st.VisibleMediaBatch(ctx, []MediaID{fx.photo}, filter)
	if err != nil {
		t.Fatal(err)
	}
	_, seen["media batch"] = batch[fx.photo]
	return seen
}

// TestHiddenPhotosNeverLeakToOtherProfiles pins CORE-3804 over the CORE-3802
// read-path contract: a photo one Profile Hides inside a shared Library, and
// that Profile's private Collection, never reach another Profile on any read
// path, revealed or not, nor the ops-class token or a plugin grant. The
// owner's revealed session sees each, so no leak assertion is vacuous.
func TestHiddenPhotosNeverLeakToOtherProfiles(t *testing.T) {
	st := openSeeded(t)
	fx := seedHiddenPhoto(t, st)

	for path, seen := range hiddenReadPaths(t, st, hiddenViewer(hiddenOwner, true), fx) {
		if !seen {
			t.Errorf("revealed owner: %s did not return the photo, so its leak check is vacuous", path)
		}
	}
	for name, filter := range map[string]LibraryFilter{
		"other profile":            hiddenViewer(hiddenOther, false),
		"other profile revealed":   hiddenViewer(hiddenOther, true),
		"owner unrevealed":         hiddenViewer(hiddenOwner, false),
		"ops token":                {AllLibraries: true},
		"plugin grant":             {Revealed: true, AllowedIDs: []LibraryID{"library-local"}},
		"other profile restricted": {Revealed: true, AllowedIDs: []LibraryID{"library-local"}, ViewerProfileID: hiddenOther},
	} {
		for path, seen := range hiddenReadPaths(t, st, filter, fx) {
			if !seen {
				continue
			}
			// The owner keeps their own private Collection while unrevealed;
			// only the Hidden photo inside it waits for Reveal.
			if name == "owner unrevealed" && (path == "private collection by id" || path == "private collection listed") {
				continue
			}
			t.Errorf("%s: %s leaked the Hidden photo", name, path)
		}
	}
}

// TestSetMediaHiddenOwnership pins who may Hide and unhide: only a viewer
// acting as itself hides; another Profile can neither re-hide nor unhide the
// owner's Hidden photo; unhiding needs the owner's Revealed session; and the
// hidden Source lists the photo only for that session.
func TestSetMediaHiddenOwnership(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	fx := seedHiddenPhoto(t, st)
	notFound := func(err error) bool {
		var validation ValidationError
		return errors.As(err, &validation) && validation == "media not found"
	}
	if err := st.SetMediaHidden(ctx, hiddenOther, fx.photo, true, hiddenViewer(hiddenOwner, true)); !notFound(err) {
		t.Fatalf("hide as another viewer = %v, want media not found", err)
	}
	for _, revealed := range []bool{false, true} {
		other := hiddenViewer(hiddenOther, revealed)
		if err := st.SetMediaHidden(ctx, hiddenOther, fx.photo, true, other); !notFound(err) {
			t.Fatalf("other re-hide (revealed=%v) = %v, want media not found", revealed, err)
		}
		if err := st.SetMediaHidden(ctx, hiddenOther, fx.photo, false, other); !notFound(err) {
			t.Fatalf("other unhide (revealed=%v) = %v, want media not found", revealed, err)
		}
		if items := mustSourceItems(t, st, other, SourceQuery{Kind: "hidden", ProfileID: hiddenOther}); len(items) != 0 {
			t.Fatalf("other hidden Source = %v, want empty", items)
		}
	}
	if err := st.SetMediaHidden(ctx, hiddenOwner, fx.photo, false, hiddenViewer(hiddenOwner, false)); !notFound(err) {
		t.Fatalf("unrevealed owner unhide = %v, want media not found", err)
	}
	if items := mustSourceItems(t, st, hiddenViewer(hiddenOwner, false), SourceQuery{Kind: "hidden"}); len(items) != 0 {
		t.Fatalf("unrevealed owner hidden Source = %v, want empty", items)
	}
	revealed := hiddenViewer(hiddenOwner, true)
	items := mustSourceItems(t, st, revealed, SourceQuery{Kind: "hidden"})
	if len(items) != 1 || items[0].ID != fx.photo {
		t.Fatalf("revealed owner hidden Source = %v, want the photo", items)
	}
	if hidden, err := st.MediaHidden(ctx, fx.photo, revealed); err != nil || !hidden {
		t.Fatalf("MediaHidden owner = %v, %v", hidden, err)
	}
	if hidden, err := st.MediaHidden(ctx, fx.photo, hiddenViewer(hiddenOther, true)); err != nil || hidden {
		t.Fatalf("MediaHidden other = %v, %v", hidden, err)
	}
	if err := st.SetMediaHidden(ctx, hiddenOwner, fx.photo, false, revealed); err != nil {
		t.Fatalf("revealed owner unhide: %v", err)
	}
	if _, err := st.Media(ctx, fx.photo, hiddenViewer(hiddenOther, false)); err != nil {
		t.Fatalf("other after unhide: %v", err)
	}
	if items := mustSourceItems(t, st, revealed, SourceQuery{Kind: "hidden"}); len(items) != 0 {
		t.Fatalf("hidden Source after unhide = %v, want empty", items)
	}
}
