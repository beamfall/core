package store

import (
	"context"
	"reflect"
	"testing"
)

// restrictedEntitiesFixture extends libraryEntitiesFixture for CORE-3832:
// lid 2's three Media rise above a "low" ceiling, and a new box "Paris" holds
// only one such Media plus an empty "Lid 3", so a managed Profile may see
// neither lid 2 nor Paris. Lid 3 reaches no Media and stays visible.
func restrictedEntitiesFixture(t *testing.T) (*Store, Library, map[string]MediaID) {
	t.Helper()
	st, lib, _, media := libraryEntitiesFixture(t)
	ctx := context.Background()
	upsertRelatedEntity(t, st, "entity-box-p", lib.ID, "box", "Paris")
	upsertRelatedEntity(t, st, "entity-lid-3", lib.ID, "lid", "Lid 3")
	item, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: lib.ID, Path: "/shelf/p.flac", Title: "p", Container: "flac", Codec: "flac",
		Class: MediaClassAudio, ContentFingerprint: "fp-p",
	})
	if err != nil {
		t.Fatal(err)
	}
	media["p"] = item.ID
	relateEntities(t, st,
		EntityRelation{FromEntityID: "entity-box-p", Name: "holds", ToMediaID: media["p"]},
		EntityRelation{FromEntityID: "entity-lid-3", Name: "lid-of", ToEntityID: "entity-box-p"},
	)
	for _, name := range []string{"d", "e", "f", "p"} {
		if err := st.SetMediaFields(ctx, media[name], []MediaField{{Name: "certification", Type: EntityFieldText, Text: "high"}}); err != nil {
			t.Fatal(err)
		}
	}
	return st, lib, media
}

// restrictedEntitiesFilter is a managed Profile's filter: unrated and "low"
// Media of the shelf plugin are visible, "high" Media are not.
func restrictedEntitiesFilter() LibraryFilter {
	return LibraryFilter{
		AllLibraries:  true,
		Certification: []CertificationConstraint{{PluginID: "shelf", Allowed: []string{"low"}, AllowUnrated: true}},
	}
}

// restrictedEntitiesReach is the reach the graph derives for the fixture:
// a box reaches its lids' Media, a lid only its own.
var restrictedEntitiesReach = map[string][]string{"box": {"lid"}, "lid": nil, "maker": nil}

// TestLibraryEntitiesOmitsEntitiesWithOnlyHiddenMedia pins CORE-3832: a
// restricted Profile is never sent an Entity whose reached Media the ceiling
// hides entirely, in the kind totals, the page, its letters or its total, and
// the counts it does see are the visible ones.
func TestLibraryEntitiesOmitsEntitiesWithOnlyHiddenMedia(t *testing.T) {
	st, lib, _ := restrictedEntitiesFixture(t)
	ctx := context.Background()
	query := LibraryEntitiesQuery{
		LibraryID: lib.ID, Kinds: []string{"box", "lid"}, Kind: "box",
		ChildKinds: []string{"lid"}, ParentKinds: []string{"maker"}, ReachKinds: restrictedEntitiesReach,
	}
	got, err := st.LibraryEntities(ctx, restrictedEntitiesFilter(), query)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"box": 3, "lid": 2}; !reflect.DeepEqual(got.Totals, want) {
		t.Fatalf("restricted totals = %v, want %v (no Paris, no lid 2)", got.Totals, want)
	}
	if ids := libraryEntityIDs(got.Items); got.Total != 3 || !reflect.DeepEqual(ids, []MediaID{"entity-box-a", "entity-box-b", "entity-box-c"}) {
		t.Fatalf("restricted page = %v (total %d), want Alpha, beta, Gamma", ids, got.Total)
	}
	for _, letter := range got.Letters {
		if letter.Letter == "P" {
			t.Fatalf("restricted letters = %+v, want no P", got.Letters)
		}
	}
	// Alpha reaches a, b, c (lid 1) and own; lid 2 and its d, e, f are hidden.
	alpha := got.Items[0]
	if alpha.MediaCount != 4 || alpha.ChildCount != 1 || !reflect.DeepEqual(alpha.ChildCounts, map[string]int{"lid": 1}) {
		t.Fatalf("restricted Alpha = %d Media, %d children %v, want 4 Media and 1 lid", alpha.MediaCount, alpha.ChildCount, alpha.ChildCounts)
	}
	// Paging the filtered set keeps the filtered total.
	query.Limit, query.Offset = 1, 2
	page, err := st.LibraryEntities(ctx, restrictedEntitiesFilter(), query)
	if err != nil {
		t.Fatal(err)
	}
	if ids := libraryEntityIDs(page.Items); page.Total != 3 || !reflect.DeepEqual(ids, []MediaID{"entity-box-c"}) {
		t.Fatalf("restricted last page = %v (total %d), want Gamma of 3", ids, page.Total)
	}
	query.Limit, query.Offset = 0, 3
	past, err := st.LibraryEntities(ctx, restrictedEntitiesFilter(), query)
	if err != nil {
		t.Fatal(err)
	}
	if past.Total != 3 || len(past.Items) != 0 {
		t.Fatalf("restricted page past the end = %+v, want no items of 3", past)
	}
}

// TestLibraryEntitiesHiddenMediaRulesMatchBrowse pins that the CORE-3832 rule
// follows Media browse: an unrestricted read, an AccessGrant on the hidden
// Media and a Locked ceiling all keep Paris, counting what browse shows.
func TestLibraryEntitiesHiddenMediaRulesMatchBrowse(t *testing.T) {
	st, lib, media := restrictedEntitiesFixture(t)
	ctx := context.Background()
	query := LibraryEntitiesQuery{
		LibraryID: lib.ID, Kinds: []string{"box", "lid"}, Kind: "box",
		ChildKinds: []string{"lid"}, ParentKinds: []string{"maker"}, ReachKinds: restrictedEntitiesReach,
	}
	open, err := st.LibraryEntities(ctx, LibraryFilter{AllLibraries: true}, query)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"box": 4, "lid": 3}; !reflect.DeepEqual(open.Totals, want) || open.Total != 4 {
		t.Fatalf("unrestricted totals = %v (total %d), want %v", open.Totals, open.Total, want)
	}
	if alpha := open.Items[0]; alpha.MediaCount != 7 || alpha.ChildCount != 2 {
		t.Fatalf("unrestricted Alpha = %d Media, %d children, want 7 and 2", alpha.MediaCount, alpha.ChildCount)
	}

	granted := restrictedEntitiesFilter()
	granted.GrantedMediaIDs = []MediaID{media["p"]}
	got, err := st.LibraryEntities(ctx, granted, query)
	if err != nil {
		t.Fatal(err)
	}
	if ids := libraryEntityIDs(got.Items); got.Totals["box"] != 4 || !reflect.DeepEqual(ids, []MediaID{"entity-box-a", "entity-box-b", "entity-box-c", "entity-box-p"}) {
		t.Fatalf("granted page = %v (totals %v), want Paris back", ids, got.Totals)
	}
	if paris := got.Items[3]; paris.MediaCount != 1 {
		t.Fatalf("granted Paris = %d Media, want 1", paris.MediaCount)
	}

	locked := restrictedEntitiesFilter()
	locked.Certification[0].Locked = true
	got, err = st.LibraryEntities(ctx, locked, query)
	if err != nil {
		t.Fatal(err)
	}
	if got.Totals["box"] != 4 || got.Total != 4 {
		t.Fatalf("Locked ceiling = totals %v (total %d), want Paris listed as browse lists locked Media", got.Totals, got.Total)
	}
}

// TestLibraryEntitiesHiddenParentNamesNoByline pins that a linked Entity the
// rule hides is not named as a parent: Lid 3 is listed (it reaches no Media)
// but its box Paris is not on its card.
func TestLibraryEntitiesHiddenParentNamesNoByline(t *testing.T) {
	st, lib, _ := restrictedEntitiesFixture(t)
	query := LibraryEntitiesQuery{
		LibraryID: lib.ID, Kinds: []string{"lid"}, Kind: "lid",
		ParentKinds: []string{"box"}, ReachKinds: restrictedEntitiesReach,
	}
	got, err := st.LibraryEntities(context.Background(), restrictedEntitiesFilter(), query)
	if err != nil {
		t.Fatal(err)
	}
	if ids := libraryEntityIDs(got.Items); got.Total != 2 || !reflect.DeepEqual(ids, []MediaID{"entity-lid-1", "entity-lid-3"}) {
		t.Fatalf("restricted lids = %v (total %d), want Lid 1 and Lid 3", ids, got.Total)
	}
	if parents := got.Items[0].Parents; len(parents) != 1 || parents[0].ID != "entity-box-a" {
		t.Fatalf("Lid 1 parents = %+v, want Alpha", parents)
	}
	if parents := got.Items[1].Parents; len(parents) != 0 {
		t.Fatalf("Lid 3 parents = %+v, want none (Paris is hidden)", parents)
	}
}

// TestLibraryEntitiesMediaCountReachesDescendantsAtDepth pins that a card's
// Media count follows the reach that decides its visibility: a maker whose
// only visible Media sit two levels down (maker, box, lid) counts them, and
// the Media the ceiling hides stay out of the count.
func TestLibraryEntitiesMediaCountReachesDescendantsAtDepth(t *testing.T) {
	st, lib, _ := restrictedEntitiesFixture(t)
	ctx := context.Background()
	upsertRelatedEntity(t, st, "entity-maker-deep", lib.ID, "maker", "Deep Maker")
	upsertRelatedEntity(t, st, "entity-box-deep", lib.ID, "box", "Deep Box")
	upsertRelatedEntity(t, st, "entity-lid-deep", lib.ID, "lid", "Deep Lid")
	relateEntities(t, st,
		EntityRelation{FromEntityID: "entity-box-deep", Name: "made-by", ToEntityID: "entity-maker-deep"},
		EntityRelation{FromEntityID: "entity-lid-deep", Name: "lid-of", ToEntityID: "entity-box-deep"},
	)
	for name, certification := range map[string]string{"zlow": "low", "zhigh": "high"} {
		item, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID: lib.ID, Path: "/shelf/" + name + ".flac", Title: name, Container: "flac", Codec: "flac",
			Class: MediaClassAudio, ContentFingerprint: "fp-" + name,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetMediaFields(ctx, item.ID, []MediaField{{Name: "certification", Type: EntityFieldText, Text: certification}}); err != nil {
			t.Fatal(err)
		}
		relateEntities(t, st, EntityRelation{FromEntityID: "entity-lid-deep", Name: "holds", ToMediaID: item.ID})
	}
	query := LibraryEntitiesQuery{
		LibraryID: lib.ID, Kinds: []string{"maker"}, Kind: "maker", ChildKinds: []string{"box"},
		ReachKinds: map[string][]string{"maker": {"box"}, "box": {"lid"}, "lid": nil},
	}
	got, err := st.LibraryEntities(ctx, restrictedEntitiesFilter(), query)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range got.Items {
		if item.Item.ID == "entity-maker-deep" {
			if item.MediaCount != 1 {
				t.Fatalf("restricted deep maker counts %d Media, want the 1 visible Media two levels down", item.MediaCount)
			}
			return
		}
	}
	t.Fatalf("restricted makers = %+v, want the deep maker listed", got.Items)
}
