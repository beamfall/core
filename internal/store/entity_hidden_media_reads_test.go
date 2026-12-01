package store

import (
	"context"
	"slices"
	"testing"
)

// itemTitles lists the titles of source items.
func itemTitles(items []SourceItem) []string {
	titles := make([]string, 0, len(items))
	for _, item := range items {
		titles = append(titles, item.Title)
	}
	return titles
}

// TestEntityReadsHideEntitiesWithOnlyHiddenMedia pins CORE-3832 beyond the
// Library browse: search, the detail read and the entity-items layout source
// never send a restricted Profile an Entity whose Media the ceiling hides.
func TestEntityReadsHideEntitiesWithOnlyHiddenMedia(t *testing.T) {
	st, lib, _ := restrictedEntitiesFixture(t)
	ctx := context.Background()
	open := LibraryFilter{AllLibraries: true}
	restricted := restrictedEntitiesFilter()
	if err := st.RegisterEntityKindPolicies(ctx, []EntityKindPolicy{{Kind: "box", FullTextSearchable: true}}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(ctx, Entity{ID: "entity-box-p", LibraryID: lib.ID, Kind: "box", Title: "Paris"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		filter LibraryFilter
		want   bool
	}{{"unrestricted", open, true}, {"restricted", restricted, false}} {
		found, err := st.SearchEntities(ctx, tc.filter, "Paris", 10)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(itemTitles(found), "Paris"); got != tc.want {
			t.Fatalf("%s search Paris = %v, want %v", tc.name, got, tc.want)
		}
		_, err = st.Entity(ctx, "entity-box-p", tc.filter)
		if got := err == nil; got != tc.want {
			t.Fatalf("%s Entity(entity-box-p) err = %v, want found %v", tc.name, err, tc.want)
		}
		if err != nil && !IsEntityNotFound(err) {
			t.Fatalf("%s Entity err = %v, want not found", tc.name, err)
		}
		st.mu.RLock()
		items, err := st.entityItemsSQL(ctx, tc.filter, SourceQuery{EntityKind: "box"}, 50, 0)
		st.mu.RUnlock()
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(itemTitles(items), "Paris"); got != tc.want {
			t.Fatalf("%s entity-items %v, want Paris %v", tc.name, itemTitles(items), tc.want)
		}
		if lib.ID == "" || len(items) == 0 {
			t.Fatalf("%s entity-items lists no boxes", tc.name)
		}
	}
}
