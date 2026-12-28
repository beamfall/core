package identify_test

import (
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestRefreshRebuildsLegacyCreditsByProviderIdentity(t *testing.T) {
	st := storetest.Open(t)
	ctx := t.Context()
	const media store.MediaID = "media-alpha"
	bundles := twoScraperBundles()
	bundle := bundles["demo"]
	for i := range bundle.Scrapers {
		bundle.Scrapers[i].EntityMaps = []plugin.EntityMap{{Kind: "person", Relation: "cast", Path: "cast"}}
	}
	bundles["demo"] = bundle
	legacy := scrape.EntityResult{Kind: "person", Relation: "cast", Name: "Alex Example"}
	engine := &fakeEngine{lookupResult: scrape.Result{
		Fields:   map[string]any{"title": "Example"},
		Entities: []scrape.EntityResult{legacy},
	}}
	service := identify.NewService(engine, bundles, st)
	service.SetEntities(st)
	if err := service.Apply(ctx, media, "demo", "lookup", "a"); err != nil {
		t.Fatal(err)
	}
	lib, err := st.MediaLibrary(ctx, media)
	if err != nil {
		t.Fatal(err)
	}
	manual := store.Entity{ID: "entity-manual-credit", LibraryID: lib, Kind: "person", Title: "Manual credit"}
	if err := st.UpsertEntity(ctx, manual); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, store.EntityRelation{FromEntityID: manual.ID, Name: "cast", ToMediaID: media}); err != nil {
		t.Fatal(err)
	}

	removed := scrape.EntityResult{Kind: "person", Relation: "cast", Name: "Removed credit"}
	engine.lookupResult.Entities = append(engine.lookupResult.Entities, removed)
	if err := service.Refresh(ctx, media); err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveOperatorMediaRelation(ctx, store.EntityRelation{
		FromEntityID: identify.EntityIDForName(lib, removed.Kind, removed.Name),
		Name:         removed.Relation, ToMediaID: media,
	}, store.LibraryFilter{AllLibraries: true}, store.ActivityEntry{
		OperationID: "legacy-credit-removal", ProfileID: "profile-default", OccurredAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	removed.CreditSourceID = "tmdb:person:13"
	first, second := legacy, legacy
	first.CreditSourceID = "tmdb:person:11"
	second.CreditSourceID = "tmdb:person:12"
	engine.lookupResult.Entities = []scrape.EntityResult{first, second, removed}
	for range 2 {
		if err := service.Refresh(ctx, media); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := st.EntitiesForMedia(ctx, media, "cast", store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d credits after refresh, want two verified and one manual", len(rows))
	}
	var ids []string
	for _, row := range rows {
		if row.Entity.ID == manual.ID {
			continue
		}
		for _, field := range row.Entity.Fields {
			if field.Name == store.CreditIdentityField {
				ids = append(ids, field.Text)
			}
		}
	}
	slices.Sort(ids)
	if want := []string{"tmdb:person:11", "tmdb:person:12"}; !slices.Equal(ids, want) {
		t.Fatalf("stored identity fields are %v, want %v", ids, want)
	}
}
