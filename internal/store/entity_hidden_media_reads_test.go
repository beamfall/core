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

// TestEntityNeighbourReadsHideEntitiesWithOnlyHiddenMedia pins CORE-3832 for
// related groups, shared neighbors and the operator name picker: the hidden
// box "Paris" is never listed, as a match or as the neighbor shared.
func TestEntityNeighbourReadsHideEntitiesWithOnlyHiddenMedia(t *testing.T) {
	st, lib, media := restrictedEntitiesFixture(t)
	ctx := context.Background()
	upsertRelatedEntity(t, st, "entity-lid-4", lib.ID, "lid", "Lid 4")
	upsertRelatedEntity(t, st, "entity-box-q", lib.ID, "box", "Quay")
	upsertRelatedEntity(t, st, "entity-maker-z", lib.ID, "maker", "Zed")
	relateEntities(t, st,
		EntityRelation{FromEntityID: "entity-lid-4", Name: "lid-of", ToEntityID: "entity-box-p"},
		EntityRelation{FromEntityID: "entity-box-p", Name: "made-by", ToEntityID: "entity-maker-z"},
		EntityRelation{FromEntityID: "entity-box-q", Name: "made-by", ToEntityID: "entity-maker-z"},
		// Quay holds a visible Media, so Zed stays visible and only the
		// candidate Paris decides the match.
		EntityRelation{FromEntityID: "entity-box-q", Name: "holds", ToMediaID: media["a"]},
	)
	for _, tc := range []struct {
		name   string
		filter LibraryFilter
		want   bool
	}{{"unrestricted", LibraryFilter{AllLibraries: true}, true}, {"restricted", restrictedEntitiesFilter(), false}} {
		groups, err := st.RelatedEntityGroups(ctx, "entity-lid-3", tc.filter)
		if err != nil {
			t.Fatal(err)
		}
		related := []string{}
		for _, group := range groups {
			related = append(related, itemTitles(group.Items)...)
		}
		if got := slices.Contains(related, "Paris"); got != tc.want {
			t.Fatalf("%s related %v, want Paris %v", tc.name, related, tc.want)
		}
		anchors := []EntityID{"entity-lid-4", "entity-box-q"}
		matches, err := st.EntitiesSharingNeighbors(ctx, lib.ID, anchors, nil, tc.filter, 10)
		if err != nil {
			t.Fatal(err)
		}
		paris := 0
		for _, match := range matches {
			if match.Candidate.Title == "Paris" {
				paris++
			}
			for _, via := range match.Via {
				if via.Title == "Paris" {
					paris++
				}
			}
		}
		if got := paris == 2; got != tc.want || (!tc.want && paris != 0) {
			t.Fatalf("%s shared neighbors %+v list Paris %d times", tc.name, matches, paris)
		}
		named, err := st.SearchEntitiesByName(ctx, tc.filter, "box", "Par", 10)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(named) == 1 && named[0].Title == "Paris"; got != tc.want {
			t.Fatalf("%s name search %+v, want Paris %v", tc.name, named, tc.want)
		}
	}
}
