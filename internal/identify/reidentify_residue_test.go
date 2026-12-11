package identify_test

import (
	"slices"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// CORE-0701: re-identifying an item from match A to match B drops what only A
// supplied (summary, plugin field, cast links) and keeps everything the user
// owns: watch state, rating, a hand-edited year and a cast link an operator
// added.
func TestReidentifyDropsEarlierMatchResidueAndKeepsUserState(t *testing.T) {
	st := storetest.Open(t)
	ctx := t.Context()
	all := store.LibraryFilter{AllLibraries: true, Revealed: true}
	const media store.MediaID = "media-alpha"
	bundles := twoScraperBundles()
	demo := bundles["demo"]
	demo.MediaFields = []plugin.FieldSpec{{Name: "code", Type: "text"}}
	for i := range demo.Scrapers {
		demo.Scrapers[i].FieldMap = map[string]string{"title": "name", "summary": "overview", "year": "year", "media.code": "code"}
		demo.Scrapers[i].EntityMaps = []plugin.EntityMap{{Kind: "person", Relation: "cast", Path: "cast"}}
	}
	bundles["demo"] = demo
	engine := &fakeEngine{lookupResult: scrape.Result{
		Fields: map[string]any{"title": "Match A", "summary": "Only A says this.", "year": "1999", "media.code": "AAA"},
		Entities: []scrape.EntityResult{
			{Kind: "person", Relation: "cast", Name: "Ann OnlyA"},
			{Kind: "person", Relation: "cast", Name: "Bob Both"},
		},
	}}
	service := identify.NewService(engine, bundles, st)
	service.SetEntities(st)
	if err := service.Apply(ctx, media, "demo", "lookup", "a"); err != nil {
		t.Fatalf("identify as A: %v", err)
	}

	// The user's state on the item.
	library, err := st.MediaLibrary(ctx, media)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetItemWatched(ctx, "profile-default", store.ItemTarget{MediaID: media}, true, all); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemRating(ctx, "profile-default", store.ItemTarget{MediaID: media}, 4, all); err != nil {
		t.Fatal(err)
	}
	year := 2001
	if err := st.UpdateMediaMetadata(ctx, media, store.MediaMetadata{Year: &year, Source: store.MutationSourceManual}); err != nil {
		t.Fatal(err)
	}
	operatorCast := identify.EntityIDForName(library, "person", "Olive Operator")
	if err := st.UpsertEntity(ctx, store.Entity{ID: operatorCast, LibraryID: library, Kind: "person", Title: "Olive Operator"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, store.EntityRelation{FromEntityID: operatorCast, Name: "cast", ToMediaID: media}); err != nil {
		t.Fatal(err)
	}

	// Match B has a title and cast but no summary, year or code.
	engine.lookupResult = scrape.Result{
		Fields: map[string]any{"title": "Match B"},
		Entities: []scrape.EntityResult{
			{Kind: "person", Relation: "cast", Name: "Bob Both"},
			{Kind: "person", Relation: "cast", Name: "Cat OnlyB"},
		},
	}
	if err := service.Apply(ctx, media, "demo", "second", "b"); err != nil {
		t.Fatalf("re-identify as B: %v", err)
	}

	got, err := st.Media(ctx, media, all)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Match B" {
		t.Fatalf("title = %q, want Match B", got.Title)
	}
	if got.Summary != "" {
		t.Fatalf("summary = %q, want A's summary dropped", got.Summary)
	}
	if got.Year != 2001 {
		t.Fatalf("year = %d, want the hand-edited 2001 kept", got.Year)
	}
	fields, err := st.MediaFields(ctx, media, all)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range fields {
		if field.Name == "code" {
			t.Fatalf("plugin field code = %+v, want A's value dropped", field)
		}
	}
	related, err := st.EntitiesForMedia(ctx, media, "cast", all)
	if err != nil {
		t.Fatal(err)
	}
	var cast []string
	for _, r := range related {
		cast = append(cast, r.Entity.Title)
	}
	slices.Sort(cast)
	if want := []string{"Bob Both", "Cat OnlyB", "Olive Operator"}; !slices.Equal(cast, want) {
		t.Fatalf("cast = %v, want %v", cast, want)
	}
	state, err := st.ItemStateFor(ctx, "profile-default", store.ItemTarget{MediaID: media}, all)
	if err != nil {
		t.Fatal(err)
	}
	if !state.Watched || state.Rating != 4 {
		t.Fatalf("item state = %+v, want watched with rating 4 kept", state)
	}
}
