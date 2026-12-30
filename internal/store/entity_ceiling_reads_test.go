package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// TestEntityReadsHideCeilingHiddenEntities pins CORE-3832 beyond the
// libraryEntities list: under a browse ceiling, the single-Entity lookup,
// entity search and an Entity's related groups do not name an Entity whose
// only Media the ceiling hides (Delta and the maker Que hold only g), and
// still name one with a visible Media (Alpha). Unrestricted, Locked and
// granted reads keep it.
func TestEntityReadsHideCeilingHiddenEntities(t *testing.T) {
	t.Parallel()
	st, _, media := libraryEntitiesCeilingFixture(t)
	ctx := context.Background()
	if err := st.RegisterEntityKindPolicies(ctx, []EntityKindPolicy{
		{Kind: "box", FullTextSearchable: true}, {Kind: "maker", FullTextSearchable: true},
	}); err != nil {
		t.Fatal(err)
	}
	restricted := lowCeiling(false)

	if _, err := st.Entity(ctx, "entity-box-d", restricted); !errors.Is(err, errVisibleEntityNotFound) {
		t.Fatalf("restricted Entity(Delta) err = %v, want entity not found", err)
	}
	if got, err := st.Entity(ctx, "entity-box-a", restricted); err != nil || got.Title != "Alpha" {
		t.Fatalf("restricted Entity(Alpha) = %+v, %v; want Alpha", got, err)
	}
	if _, err := st.MediaForEntity(ctx, "entity-box-d", restricted); !errors.Is(err, errVisibleEntityNotFound) {
		t.Fatalf("restricted MediaForEntity(Delta) err = %v, want entity not found", err)
	}

	searchIDs := func(filter LibraryFilter, query string) []MediaID {
		t.Helper()
		items, err := st.SearchEntities(ctx, filter, query, 10)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]MediaID, len(items))
		for i, item := range items {
			ids[i] = item.ID
		}
		return ids
	}
	if ids := searchIDs(restricted, "Delta"); slices.Contains(ids, "entity-box-d") {
		t.Fatalf("restricted search Delta = %v, want Delta omitted", ids)
	}
	if ids := searchIDs(restricted, "Que"); slices.Contains(ids, "entity-maker-q") {
		t.Fatalf("restricted search Que = %v, want Que omitted", ids)
	}
	if ids := searchIDs(restricted, "Alpha"); !slices.Contains(ids, "entity-box-a") {
		t.Fatalf("restricted search Alpha = %v, want Alpha", ids)
	}

	groups, err := st.RelatedEntityGroups(ctx, "entity-box-a", restricted)
	if err != nil {
		t.Fatal(err)
	}
	if makers := groupIDs(groups)["maker"]; slices.Contains(makers, "entity-maker-q") || !slices.Contains(makers, "entity-maker-z") {
		t.Fatalf("restricted Alpha makers = %v, want Zed without Que", makers)
	}

	for name, filter := range map[string]LibraryFilter{
		"unrestricted": {AllLibraries: true},
		"locked":       lowCeiling(true),
		"granted":      lowCeiling(false, media["g"]),
	} {
		if _, err := st.Entity(ctx, "entity-box-d", filter); err != nil {
			t.Fatalf("%s Entity(Delta) err = %v, want Delta", name, err)
		}
		if ids := searchIDs(filter, "Delta"); !slices.Contains(ids, "entity-box-d") {
			t.Fatalf("%s search Delta = %v, want Delta", name, ids)
		}
		groups, err := st.RelatedEntityGroups(ctx, "entity-box-a", filter)
		if err != nil {
			t.Fatal(err)
		}
		if makers := groupIDs(groups)["maker"]; !slices.Contains(makers, "entity-maker-q") {
			t.Fatalf("%s Alpha makers = %v, want Que", name, makers)
		}
	}
}

// TestEntityLookupMatchesLibraryEntitiesUnderCeiling pins that the
// single-Entity check judges deep reach (CORE-3833) exactly as the
// libraryEntities list does: with the plugin's reach kinds wired, every
// Entity is found by Entity() under the ceiling iff the list names it.
func TestEntityLookupMatchesLibraryEntitiesUnderCeiling(t *testing.T) {
	t.Parallel()
	st, lib, _ := deepCeilingFixture(t)
	ctx := context.Background()
	reach := map[string][]string{"row": {"crate"}, "crate": {"box"}, "box": {"lid"}}
	st.SetEntityReachKinds(map[string]map[string][]string{"shelf": reach})
	restricted := lowCeiling(false)
	hiddenSeen := 0
	for _, kind := range []string{"row", "crate", "box", "lid", "maker"} {
		query := LibraryEntitiesQuery{LibraryID: lib.ID, Kind: kind, ReachKinds: reach}
		all, err := st.LibraryEntities(ctx, LibraryFilter{AllLibraries: true}, query)
		if err != nil {
			t.Fatal(err)
		}
		listed, err := st.LibraryEntities(ctx, restricted, query)
		if err != nil {
			t.Fatal(err)
		}
		visible := libraryEntityIDs(listed.Items)
		for _, id := range libraryEntityIDs(all.Items) {
			_, err := st.Entity(ctx, EntityID(id), restricted)
			found := err == nil
			if err != nil && !errors.Is(err, errVisibleEntityNotFound) {
				t.Fatal(err)
			}
			if listed := slices.Contains(visible, id); found != listed {
				t.Fatalf("%s %s: Entity found = %v, libraryEntities lists = %v", kind, id, found, listed)
			}
			if !found {
				hiddenSeen++
			}
		}
	}
	// Row, Crate, Epsilon, Delta, Lid 2, Lid 4 and Que are hidden.
	if hiddenSeen != 7 {
		t.Fatalf("hidden Entities = %d, want 7", hiddenSeen)
	}
}
