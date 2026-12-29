package store

import (
	"context"
	"testing"
)

// entityFavoriteRows counts entity_favorite rows for one Entity across Profiles.
func entityFavoriteRows(t *testing.T, st *Store, id EntityID) int {
	t.Helper()
	var n int
	if err := st.eventsR.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM entity_favorite WHERE entity_id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// seedHiddenEntity adds an Entity in the restricted archive Library.
func seedHiddenEntity(t *testing.T, st *Store) EntityID {
	t.Helper()
	id := EntityID("entity-favorite-hidden")
	if err := st.UpsertEntity(context.Background(), Entity{ID: id, LibraryID: "library-archive", Kind: "container", Title: "Hidden Album"}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSetItemFavoriteEntityAndMedia(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	parent, _, _ := seedItemTree(t, st)
	entity := ItemTarget{EntityID: parent, ParentRelations: itemParentRelations}
	media := ItemTarget{MediaID: "media-alpha"}
	query := SourceQuery{Kind: "favorites", ProfileID: "profile-default"}

	for _, target := range []ItemTarget{media, entity, entity} {
		if err := st.SetItemFavorite(ctx, "profile-default", target, true, itemOpenFilter); err != nil {
			t.Fatal(err)
		}
	}
	if !itemState(t, st, "profile-default", entity).Favorite || !itemState(t, st, "profile-default", media).Favorite {
		t.Fatal("favourited Entity or Media does not read as favourite")
	}
	if itemState(t, st, "profile-managed", entity).Favorite {
		t.Fatal("another Profile reads the Entity favourite")
	}
	// A Media favourite is the same bit setFavorite writes.
	if got := countEventRows(t, st, "media_favorite", "media-alpha"); got != 1 {
		t.Fatalf("media_favorite rows = %d, want 1", got)
	}
	if got := entityFavoriteRows(t, st, parent); got != 1 {
		t.Fatalf("entity_favorite rows = %d, want 1 after a repeat favourite", got)
	}
	items := mustSourceItems(t, st, itemOpenFilter, query)
	if len(items) != 2 {
		t.Fatalf("favorites = %+v, want the Entity and the Media", items)
	}
	// The repeat favourite bumped the Entity to the front.
	if items[0].Kind != ItemTargetEntity || string(items[0].ID) != string(parent) || items[0].Title != "Parent" || items[1].ID != "media-alpha" {
		t.Fatalf("favorites = %+v, want the Entity then the Media", items)
	}

	if err := st.SetItemFavorite(ctx, "profile-default", entity, false, itemOpenFilter); err != nil {
		t.Fatal(err)
	}
	if itemState(t, st, "profile-default", entity).Favorite {
		t.Fatal("cleared Entity favourite still reads as favourite")
	}
	if items := mustSourceItems(t, st, itemOpenFilter, query); len(items) != 1 || items[0].ID != "media-alpha" {
		t.Fatalf("favorites after clear = %+v", items)
	}
	if err := st.SetItemFavorite(ctx, "profile-default", ItemTarget{}, true, itemOpenFilter); err == nil {
		t.Fatal("empty target accepted")
	}
	if err := st.SetItemFavorite(ctx, "profile-default", ItemTarget{MediaID: "media-alpha", EntityID: parent}, true, itemOpenFilter); err == nil {
		t.Fatal("double target accepted")
	}
}

// A hidden Entity is refused on set and clear and dropped from the favorites
// Source, so a restricted caller can neither see nor probe it.
func TestEntityFavoriteHiddenEntity(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	hidden := seedHiddenEntity(t, st)
	target := ItemTarget{EntityID: hidden}
	revealed := LibraryFilter{AllowedIDs: []LibraryID{"library-local", "library-archive"}, Revealed: true}
	query := SourceQuery{Kind: "favorites", ProfileID: "profile-default"}

	if err := st.SetItemFavorite(ctx, "profile-default", target, true, itemOpenFilter); err == nil {
		t.Fatal("SetItemFavorite accepted a hidden Entity")
	}
	if got := entityFavoriteRows(t, st, hidden); got != 0 {
		t.Fatalf("refused favourite wrote %d rows", got)
	}
	// Favourited while visible, then the Library is hidden from the caller.
	if err := st.SetItemFavorite(ctx, "profile-default", target, true, revealed); err != nil {
		t.Fatal(err)
	}
	if got := mustSourceItems(t, st, revealed, query); len(got) != 1 {
		t.Fatalf("revealed favorites = %+v, want the Entity", got)
	}
	if got := mustSourceItems(t, st, itemOpenFilter, query); len(got) != 0 {
		t.Fatalf("restricted favorites = %+v, want the hidden Entity dropped", got)
	}
	if err := st.SetItemFavorite(ctx, "profile-default", target, false, itemOpenFilter); err == nil {
		t.Fatal("SetItemFavorite cleared a hidden Entity")
	}
	if _, err := st.ItemStateFor(ctx, "profile-default", target, itemOpenFilter); err == nil {
		t.Fatal("ItemStateFor read a hidden Entity")
	}
	if got := entityFavoriteRows(t, st, hidden); got != 1 {
		t.Fatalf("refused clear left %d rows, want 1", got)
	}
	export, err := st.ExportMyEngagement(ctx, "profile-default", itemOpenFilter)
	if err != nil {
		t.Fatal(err)
	}
	if len(export.EntityFavorites) != 0 {
		t.Fatalf("restricted export = %+v, want the hidden Entity dropped", export.EntityFavorites)
	}
	export, err = st.ExportMyEngagement(ctx, "profile-default", revealed)
	if err != nil {
		t.Fatal(err)
	}
	if len(export.EntityFavorites) != 1 || export.EntityFavorites[0].EntityID != hidden {
		t.Fatalf("revealed export = %+v, want the Entity", export.EntityFavorites)
	}
}

func TestEntityFavoriteRefusesPlayerProfile(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	parent, _, _ := seedItemTree(t, st)
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	player, err := st.CreateProfile(ctx, "Lounge TV", ProfilePlayer, all)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemFavorite(ctx, player.ID, ItemTarget{EntityID: parent}, true, all); err == nil {
		t.Fatal("SetItemFavorite under a player Profile succeeded, want refusal")
	}
}

// Footprint delete, prune and an Entity merge each carry entity_favorite.
func TestEntityFavoriteLifecycle(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	parent, child, _ := seedItemTree(t, st)
	all := LibraryFilter{Revealed: true, AllLibraries: true}

	gone, err := st.CreateProfile(ctx, "Gone", ProfileAdult, all)
	if err != nil {
		t.Fatal(err)
	}
	for _, profile := range []ProfileID{"profile-default", gone.ID} {
		if err := st.SetItemFavorite(ctx, profile, ItemTarget{EntityID: parent}, true, all); err != nil {
			t.Fatal(err)
		}
	}
	// The full-footprint erase (Profile delete, My Data delete-all) takes it.
	if err := st.DeleteProfileFootprint(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	if got := entityFavoriteRows(t, st, parent); got != 1 {
		t.Fatalf("entity_favorite rows after footprint delete = %d, want 1", got)
	}

	// Merging parent into child copies the favourite and keeps the source row.
	if err := st.CopyEntityItemState(ctx, parent, child); err != nil {
		t.Fatal(err)
	}
	if !itemState(t, st, "profile-default", ItemTarget{EntityID: child, ParentRelations: itemParentRelations}).Favorite {
		t.Fatal("merge did not carry the favourite to the surviving Entity")
	}
	if got := entityFavoriteRows(t, st, parent); got != 1 {
		t.Fatalf("merge removed the source favourite (%d rows)", got)
	}

	if _, err := st.eventsW.ExecContext(ctx, `INSERT INTO entity_favorite(profile_id, entity_id, favorited_at_ms) VALUES ('profile-default', 'entity-gone', 1)`); err != nil {
		t.Fatal(err)
	}
	counts, err := st.PruneOrphanedEngagementRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.FavoriteRows != 1 {
		t.Fatalf("pruned %d favourite rows, want 1", counts.FavoriteRows)
	}
	if entityFavoriteRows(t, st, "entity-gone") != 0 || entityFavoriteRows(t, st, parent) != 1 || entityFavoriteRows(t, st, child) != 1 {
		t.Fatal("prune removed the wrong entity_favorite rows")
	}
}
