package store

import (
	"context"
	"reflect"
	"testing"
)

// libraryEntitiesCeilingFixture extends libraryEntitiesFixture with Media
// above a "low" ceiling (CORE-3832): Lid 2's d, e and f; Delta's own g, also
// held by the maker Que that Alpha names; and Epsilon's only lid, Lid 4,
// holding h.
func libraryEntitiesCeilingFixture(t *testing.T) (*Store, Library, map[string]MediaID) {
	t.Helper()
	st, lib, _, media := libraryEntitiesFixture(t)
	ctx := context.Background()
	upsertRelatedEntity(t, st, "entity-box-d", lib.ID, "box", "Delta")
	upsertRelatedEntity(t, st, "entity-box-e", lib.ID, "box", "Epsilon")
	upsertRelatedEntity(t, st, "entity-lid-4", lib.ID, "lid", "Lid 4")
	upsertRelatedEntity(t, st, "entity-maker-q", lib.ID, "maker", "Que")
	for _, name := range []string{"g", "h"} {
		item, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID: lib.ID, Path: "/shelf/" + name + ".flac", Title: name, Container: "flac", Codec: "flac",
			Class: MediaClassAudio, ContentFingerprint: "fp-" + name,
		})
		if err != nil {
			t.Fatal(err)
		}
		media[name] = item.ID
	}
	zero := 0
	relateEntities(t, st,
		EntityRelation{FromEntityID: "entity-box-d", Name: "holds", ToMediaID: media["g"]},
		EntityRelation{FromEntityID: "entity-maker-q", Name: "holds", ToMediaID: media["g"]},
		EntityRelation{FromEntityID: "entity-box-a", Name: "made-by", ToEntityID: "entity-maker-q", SortOrder: &zero},
		EntityRelation{FromEntityID: "entity-lid-4", Name: "lid-of", ToEntityID: "entity-box-e"},
		EntityRelation{FromEntityID: "entity-lid-4", Name: "holds", ToMediaID: media["h"]},
	)
	for _, name := range []string{"d", "e", "f", "g", "h"} {
		if err := st.SetMediaFields(ctx, media[name], []MediaField{{Name: "certification", Type: EntityFieldText, Text: "high"}}); err != nil {
			t.Fatal(err)
		}
	}
	return st, lib, media
}

func lowCeiling(locked bool, granted ...MediaID) LibraryFilter {
	return LibraryFilter{
		AllLibraries:    true,
		Certification:   []CertificationConstraint{{PluginID: "shelf", Allowed: []string{"low"}, AllowUnrated: true, Locked: locked}},
		GrantedMediaIDs: granted,
	}
}

// TestLibraryEntitiesCeilingHidesUnreachableEntities pins CORE-3832: under a
// browse ceiling an Entity that reaches Media, its own or a child's, but none
// the ceiling admits is left out of Totals, Total, the page, Letters, parent
// bylines and child counts. An Entity that reaches no Media stays.
func TestLibraryEntitiesCeilingHidesUnreachableEntities(t *testing.T) {
	st, lib, _ := libraryEntitiesCeilingFixture(t)
	ctx := context.Background()
	totals := LibraryEntitiesQuery{
		LibraryID: lib.ID, Kinds: []string{"box", "lid", "maker"},
		ReachKinds: map[string][]string{"box": {"lid"}},
	}
	got, err := st.LibraryEntities(ctx, lowCeiling(false), totals)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"box": 3, "lid": 1, "maker": 2}; !reflect.DeepEqual(got.Totals, want) {
		t.Fatalf("restricted Totals = %v, want %v", got.Totals, want)
	}

	page := LibraryEntitiesQuery{LibraryID: lib.ID, Kind: "box", ChildKinds: []string{"lid"}, ParentKinds: []string{"maker"}}
	got, err = st.LibraryEntities(ctx, lowCeiling(false), page)
	if err != nil {
		t.Fatal(err)
	}
	if ids := libraryEntityIDs(got.Items); got.Total != 3 || !reflect.DeepEqual(ids, []MediaID{"entity-box-a", "entity-box-b", "entity-box-c"}) {
		t.Fatalf("restricted page = %v (total %d), want Alpha, beta and Gamma", ids, got.Total)
	}
	var letters []string
	for _, letter := range got.Letters {
		letters = append(letters, letter.Letter)
	}
	if want := []string{"A", "B", "G"}; !reflect.DeepEqual(letters, want) {
		t.Fatalf("restricted Letters = %v, want %v", letters, want)
	}
	alpha := got.Items[0]
	// Lid 2's Media are all above the ceiling; Alpha keeps Lid 1 (a, b, c) and its own.
	if alpha.ChildCount != 1 || alpha.ChildCounts["lid"] != 1 || alpha.MediaCount != 4 {
		t.Fatalf("Alpha counts = %d %v / %d, want 1 lid and 4 visible Media", alpha.ChildCount, alpha.ChildCounts, alpha.MediaCount)
	}
	want := []LibraryEntityRef{{ID: "entity-maker-m", Title: "Em"}, {ID: "entity-maker-z", Title: "Zed"}}
	if !reflect.DeepEqual(alpha.Parents, want) {
		t.Fatalf("Alpha parents = %+v, want %+v (Que hidden)", alpha.Parents, want)
	}
}

// TestLibraryEntitiesCeilingKeepsAdmittedEntities pins that an unrestricted
// read, a Locked ceiling and AccessGrants on the hidden Media keep every
// Entity, as they keep the Media in a Media browse.
func TestLibraryEntitiesCeilingKeepsAdmittedEntities(t *testing.T) {
	st, lib, media := libraryEntitiesCeilingFixture(t)
	ctx := context.Background()
	query := LibraryEntitiesQuery{
		LibraryID: lib.ID, Kinds: []string{"box", "lid", "maker"}, Kind: "box",
		ChildKinds: []string{"lid"}, ParentKinds: []string{"maker"},
		ReachKinds: map[string][]string{"box": {"lid"}},
	}
	for name, filter := range map[string]LibraryFilter{
		"unrestricted": {AllLibraries: true},
		"locked":       lowCeiling(true),
		"granted":      lowCeiling(false, media["d"], media["e"], media["f"], media["g"], media["h"]),
	} {
		got, err := st.LibraryEntities(ctx, filter, query)
		if err != nil {
			t.Fatal(err)
		}
		if want := map[string]int{"box": 5, "lid": 3, "maker": 3}; !reflect.DeepEqual(got.Totals, want) {
			t.Fatalf("%s Totals = %v, want %v", name, got.Totals, want)
		}
		if got.Total != 5 || len(got.Items) != 5 {
			t.Fatalf("%s page = %d items (total %d), want all five boxes", name, len(got.Items), got.Total)
		}
		if alpha := got.Items[0]; alpha.ChildCount != 2 || len(alpha.Parents) != 3 || alpha.MediaCount != 7 {
			t.Fatalf("%s Alpha = %d children, %d parents, %d Media; want 2, 3, 7", name, alpha.ChildCount, len(alpha.Parents), alpha.MediaCount)
		}
	}
}
