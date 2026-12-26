package identify_test

import (
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// The identify job drops a request that fails, so the review row is all that
// is left of an item whose Entity writes fail after its metadata committed.
func TestAutoIdentifyKeepsUnmatchedRowUntilEntitiesAreWritten(t *testing.T) {
	entityMap := plugin.EntityMap{Kind: "maker", Relation: "made", Path: "$", NamePath: "maker"}
	result := scrape.Result{
		ID:       "603",
		Fields:   map[string]any{"title": "The Matrix"},
		Entities: []scrape.EntityResult{{Kind: "maker", Relation: "made", Name: "Maker"}},
	}
	searched, hinted := autoScraper(), hintScraper()
	searched.EntityMaps = []plugin.EntityMap{entityMap}
	hinted.EntityMaps = []plugin.EntityMap{entityMap}

	for _, tc := range []struct {
		name    string
		scraper plugin.ScraperSpec
		engine  identify.Engine
		parsed  identify.ParsedMedia
	}{
		{"search", searched, &fakeEngine{searchResults: []scrape.Result{result}, lookupResult: result}, identify.ParsedMedia{Title: "The Matrix", Class: "movie"}},
		{"provider hint", hinted, &errHintEngine{records: map[string]scrape.Result{"603": result}}, hintedParse("603")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			st := storetest.Open(t)
			if err := st.QueueUnmatched(ctx, store.UnmatchedItem{MediaID: "media-alpha", PluginID: "demo", ScraperID: tc.scraper.ID}); err != nil {
				t.Fatal(err)
			}
			entities := &failingEntityStore{Store: st, failNext: true}
			service := identify.NewService(tc.engine, demoBundles(tc.scraper), st)
			service.RegisterScorer("demo", titleScorer{}, 0.75)
			service.SetAutoStores(st, fakePins{})
			service.SetEntities(entities)
			rows := func() int {
				t.Helper()
				items, err := st.UnmatchedItems(ctx, store.LibraryFilter{AllLibraries: true, Revealed: true})
				if err != nil {
					t.Fatal(err)
				}
				return len(items)
			}

			if _, err := service.AutoIdentify(ctx, "media-alpha", "demo", "sha256:alpha", tc.parsed); err == nil || entities.failNext {
				t.Fatalf("AutoIdentify = %v, want the entity write to fail", err)
			}
			if got := rows(); got != 1 {
				t.Fatalf("unmatched rows after a failed entity write = %d, want 1", got)
			}

			outcome, err := service.AutoIdentify(ctx, "media-alpha", "demo", "sha256:alpha", tc.parsed)
			if err != nil || !outcome.Applied {
				t.Fatalf("retry = %+v, %v; want applied", outcome, err)
			}
			if got := rows(); got != 0 {
				t.Fatalf("unmatched rows after success = %d, want 0", got)
			}
		})
	}
}
