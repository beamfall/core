package store

import (
	"context"
	"reflect"
	"testing"
)

// libraryEntitiesCeilingFixture extends libraryEntitiesFixture with Entities
// whose reached Media sit above a ceiling (CORE-3832): box Delta reaches only
// "g" through lid 3, Alpha gains lid 4 holding only "g2", and maker Hush,
// named by beta and Delta, holds only "h". All three Media are rated "high".
func libraryEntitiesCeilingFixture(t *testing.T) (*Store, Library, map[string]MediaID) {
	t.Helper()
	st, lib, _, media := libraryEntitiesFixture(t)
	ctx := context.Background()
	upsertRelatedEntity(t, st, "entity-box-d", lib.ID, "box", "Delta")
	upsertRelatedEntity(t, st, "entity-lid-3", lib.ID, "lid", "Lid 3")
	upsertRelatedEntity(t, st, "entity-lid-4", lib.ID, "lid", "Lid 4")
	upsertRelatedEntity(t, st, "entity-maker-h", lib.ID, "maker", "Hush")
	for _, name := range []string{"g", "g2", "h"} {
		item, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID: lib.ID, Path: "/shelf/" + name + ".flac", Title: name, Container: "flac", Codec: "flac",
			Class: MediaClassAudio, ContentFingerprint: "fp-" + name,
		})
		if err != nil {
			t.Fatal(err)
		}
		media[name] = item.ID
		if err := st.SetMediaFields(ctx, item.ID, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: "high"}}); err != nil {
			t.Fatal(err)
		}
	}
	relateEntities(t, st,
		EntityRelation{FromEntityID: "entity-lid-3", Name: "lid-of", ToEntityID: "entity-box-d"},
		EntityRelation{FromEntityID: "entity-lid-3", Name: "holds", ToMediaID: media["g"]},
		EntityRelation{FromEntityID: "entity-lid-4", Name: "lid-of", ToEntityID: "entity-box-a"},
		EntityRelation{FromEntityID: "entity-lid-4", Name: "holds", ToMediaID: media["g2"]},
		EntityRelation{FromEntityID: "entity-maker-h", Name: "holds", ToMediaID: media["h"]},
		EntityRelation{FromEntityID: "entity-box-b", Name: "made-by", ToEntityID: "entity-maker-h"},
		EntityRelation{FromEntityID: "entity-box-d", Name: "made-by", ToEntityID: "entity-maker-h"},
	)
	return st, lib, media
}

func ceilingQuery(lib LibraryID) LibraryEntitiesQuery {
	return LibraryEntitiesQuery{
		LibraryID:   lib,
		Kinds:       []string{"maker", "box", "lid"},
		Kind:        "box",
		ChildKinds:  []string{"lid"},
		ParentKinds: []string{"maker"},
		ReachKinds:  map[string][]string{"maker": {"box"}, "box": {"lid"}},
	}
}

func ceilingFilter(locked bool, granted ...MediaID) LibraryFilter {
	return LibraryFilter{
		AllLibraries:    true,
		Certification:   []CertificationConstraint{{PluginID: "shelf", Allowed: []string{"low"}, AllowUnrated: true, Locked: locked}},
		GrantedMediaIDs: granted,
	}
}

func letterNames(letters []LibraryBrowseLetter) []string {
	out := []string{}
	for _, letter := range letters {
		out = append(out, letter.Letter)
	}
	return out
}

func mustLibraryEntities(t *testing.T, st *Store, filter LibraryFilter, query LibraryEntitiesQuery) LibraryEntitiesResult {
	t.Helper()
	got, err := st.LibraryEntities(context.Background(), filter, query)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestLibraryEntitiesCeilingHidesEntitiesWithNoVisibleMedia pins CORE-3832: a
// restricted Profile is not sent an Entity whose reached Media are all above
// its ceiling, in Totals, Total, Items or Letters, and paging stays consistent
// with the visible set.
func TestLibraryEntitiesCeilingHidesEntitiesWithNoVisibleMedia(t *testing.T) {
	st, lib, _ := libraryEntitiesCeilingFixture(t)
	query := ceilingQuery(lib.ID)

	got := mustLibraryEntities(t, st, ceilingFilter(false), query)
	// Delta, lids 3 and 4 and Hush reach only rated-high Media; beta and Gamma
	// reach none and stay.
	if want := map[string]int{"maker": 2, "box": 3, "lid": 2}; !reflect.DeepEqual(got.Totals, want) {
		t.Fatalf("Totals = %v, want %v", got.Totals, want)
	}
	if ids, want := libraryEntityIDs(got.Items), []MediaID{"entity-box-a", "entity-box-b", "entity-box-c"}; got.Total != 3 || !reflect.DeepEqual(ids, want) {
		t.Fatalf("items = %v (total %d), want %v of 3", ids, got.Total, want)
	}
	if letters, want := letterNames(got.Letters), []string{"A", "B", "G"}; !reflect.DeepEqual(letters, want) {
		t.Fatalf("Letters = %v, want %v", letters, want)
	}
	if alpha := got.Items[0]; alpha.MediaCount != 7 {
		t.Fatalf("Alpha MediaCount = %d, want the 7 visible Media", alpha.MediaCount)
	}

	query.Limit, query.Offset = 1, 2
	page := mustLibraryEntities(t, st, ceilingFilter(false), query)
	if ids := libraryEntityIDs(page.Items); page.Total != 3 || page.Totals["box"] != 3 || !reflect.DeepEqual(ids, []MediaID{"entity-box-c"}) {
		t.Fatalf("page = %v (total %d, totals %v), want [entity-box-c] of 3", ids, page.Total, page.Totals)
	}

	// The listed kind's own reach applies without ReachKinds.
	lids := mustLibraryEntities(t, st, ceilingFilter(false), LibraryEntitiesQuery{
		LibraryID: lib.ID, Kinds: []string{"lid"}, Kind: "lid", ParentKinds: []string{"box"},
	})
	if ids, want := libraryEntityIDs(lids.Items), []MediaID{"entity-lid-1", "entity-lid-2"}; lids.Total != 2 || !reflect.DeepEqual(ids, want) {
		t.Fatalf("lids = %v (total %d), want %v", ids, lids.Total, want)
	}
}

// TestLibraryEntitiesCeilingLinkedEntities pins that bylines and child counts
// leave out linked Entities the same rule hides, while MediaCount is unchanged.
func TestLibraryEntitiesCeilingLinkedEntities(t *testing.T) {
	st, lib, _ := libraryEntitiesCeilingFixture(t)
	query := ceilingQuery(lib.ID)

	open := mustLibraryEntities(t, st, LibraryFilter{AllLibraries: true}, query)
	if alpha := open.Items[0]; alpha.ChildCount != 3 || alpha.ChildCounts["lid"] != 3 || alpha.MediaCount != 8 {
		t.Fatalf("unrestricted Alpha = %+v, want 3 lids and 8 Media", alpha)
	}
	if beta := open.Items[1]; len(beta.Parents) != 2 {
		t.Fatalf("unrestricted beta parents = %+v, want Hush and Zed", beta.Parents)
	}

	got := mustLibraryEntities(t, st, ceilingFilter(false), query)
	alpha := got.Items[0]
	if alpha.ChildCount != 2 || !reflect.DeepEqual(alpha.ChildCounts, map[string]int{"lid": 2}) || alpha.MediaCount != 7 {
		t.Fatalf("restricted Alpha = %+v, want 2 visible lids and 7 Media", alpha)
	}
	if beta := got.Items[1]; !reflect.DeepEqual(beta.Parents, []LibraryEntityRef{{ID: "entity-maker-z", Title: "Zed"}}) {
		t.Fatalf("restricted beta parents = %+v, want only Zed", beta.Parents)
	}
}

// TestLibraryEntitiesCeilingGrantAndLocked pins that an AccessGrant on a
// reached Media or a Locked ceiling keeps the Entity, as Media browse does.
func TestLibraryEntitiesCeilingGrantAndLocked(t *testing.T) {
	st, lib, media := libraryEntitiesCeilingFixture(t)
	query := ceilingQuery(lib.ID)

	granted := mustLibraryEntities(t, st, ceilingFilter(false, media["g"]), query)
	if want := map[string]int{"maker": 2, "box": 4, "lid": 3}; !reflect.DeepEqual(granted.Totals, want) {
		t.Fatalf("granted Totals = %v, want %v", granted.Totals, want)
	}
	if ids := libraryEntityIDs(granted.Items); granted.Total != 4 || len(ids) != 4 || ids[2] != "entity-box-d" {
		t.Fatalf("granted items = %v (total %d), want Delta listed", ids, granted.Total)
	}
	if delta := granted.Items[2]; delta.MediaCount != 1 || delta.ChildCount != 1 {
		t.Fatalf("granted Delta = %+v, want 1 lid and 1 Media", delta)
	}

	locked := mustLibraryEntities(t, st, ceilingFilter(true), query)
	if want := map[string]int{"maker": 3, "box": 4, "lid": 4}; !reflect.DeepEqual(locked.Totals, want) || locked.Total != 4 {
		t.Fatalf("locked Totals = %v (total %d), want %v of 4", locked.Totals, locked.Total, want)
	}
}

// TestLibraryEntitiesCeilingLeavesUnrestrictedReads pins that an unrestricted
// read, and a ceiling on another plugin, list every Entity as before, and that
// an Entity reaching only trashed or no Media stays listed under a ceiling.
func TestLibraryEntitiesCeilingLeavesUnrestrictedReads(t *testing.T) {
	st, lib, _ := libraryEntitiesCeilingFixture(t)
	query := ceilingQuery(lib.ID)
	want := map[string]int{"maker": 3, "box": 4, "lid": 4}
	for name, filter := range map[string]LibraryFilter{
		"unrestricted": {AllLibraries: true},
		"other plugin": {AllLibraries: true, Certification: []CertificationConstraint{{PluginID: "elsewhere", Allowed: []string{"low"}}}},
	} {
		got := mustLibraryEntities(t, st, filter, query)
		if !reflect.DeepEqual(got.Totals, want) || got.Total != 4 || len(got.Items) != 4 {
			t.Fatalf("%s = totals %v, total %d, %d items; want %v and 4 boxes", name, got.Totals, got.Total, len(got.Items), want)
		}
		if letters := letterNames(got.Letters); !reflect.DeepEqual(letters, []string{"A", "B", "D", "G"}) {
			t.Fatalf("%s Letters = %v, want A B D G", name, letters)
		}
	}

	restricted := mustLibraryEntities(t, st, ceilingFilter(false), query)
	if ids := libraryEntityIDs(restricted.Items); len(ids) < 3 || ids[1] != "entity-box-b" || ids[2] != "entity-box-c" {
		t.Fatalf("restricted items = %v, want beta and Gamma (no Media) kept", ids)
	}
}
