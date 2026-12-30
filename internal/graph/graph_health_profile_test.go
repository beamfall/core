package graph

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/plugin/wasmrt"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestLibraryHealthFollowsPluginScraper covers CORE-2340 and CORE-2383 through
// the graph: a Library whose plugin has a searchable scraper reports the
// identification and artwork dimensions and accepts their remediation, while a
// Library whose plugin has no scraper reports no-scraper instead, omits the
// dimensions that cannot apply and refuses rescans as not applicable.
func TestLibraryHealthFollowsPluginScraper(t *testing.T) {
	// Not parallel: admin password checks share two process-wide slots.
	st := storetest.Open(t)
	ctx := context.Background()
	registry, err := newTestPluginRegistry([]plugin.Bundle{
		{
			ID:          "demo",
			Version:     "0.1.0",
			DisplayName: plugin.L("Demo"),
			MediaLabel:  plugin.L("Item"),
			Layouts:     []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
			MediaFields: []plugin.FieldSpec{{Name: "class", Type: "text", Label: plugin.L("Class")}},
			Scrapers: []plugin.ScraperSpec{{
				ID:                 "lookup",
				DisplayName:        plugin.L("Demo Lookup"),
				Kind:               "http-json",
				Endpoint:           "https://demo.example.test",
				SearchTemplate:     "/search?q={query}",
				CandidatesPath:     "results",
				CandidateIDPath:    "id",
				LookupTemplate:     "/title/{id}",
				FieldMap:           map[string]string{"title": "name", "summary": "overview", "year": "year"},
				ArtworkMap:         map[string]string{"poster": "poster_path"},
				ImpliedMediaFields: map[string]string{"media.class": "video"},
			}},
		},
		{
			ID:          "plain",
			Version:     "0.1.0",
			DisplayName: plugin.L("Plain"),
			MediaLabel:  plugin.L("Item"),
			Layouts:     []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry),
		auth.NewService(st),
		st,
		registry,
	)
	service := identify.NewService(identifyTestEngine{}, registry, st)
	service.RegisterScorer("demo", fixedScorer{}, 0.75)
	handler.SetIdentify(service)
	st.SetLibraryHealthProfiler(service.HealthProfile)
	if err := st.SetAdminPassword(ctx, "correct horse battery", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	scraped, err := st.CreateLibraryWithRoots(ctx, "Scraped", false, "demo", "profile-default", []string{"/media/scraped"}, "")
	if err != nil {
		t.Fatalf("CreateLibraryWithRoots(scraped): %v", err)
	}
	plain, err := st.CreateLibraryWithRoots(ctx, "Plain", false, "plain", "profile-default", []string{"/media/plain"}, "")
	if err != nil {
		t.Fatalf("CreateLibraryWithRoots(plain): %v", err)
	}
	bulkOpsImport(t, st, string(scraped.ID), "scraped one", "/media/scraped/one.mp4", "sha256:scraped-one", "aaaa0000000000c1")
	bulkOpsImport(t, st, string(plain.ID), "plain one", "/media/plain/one.mp4", "sha256:plain-one", "aaaa0000000000c2")
	openAdmin(t, handler)

	data, errs := post(t, handler, `{"query":"query { libraryHealth { libraryID counts } }"}`, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("libraryHealth errors = %#v", errs)
	}
	var rows []LibraryHealthInfo
	mustUnmarshal(t, data["libraryHealth"], &rows)
	counts := map[string]map[string]int{}
	for _, row := range rows {
		counts[row.LibraryID] = row.Counts
	}

	withScraper := counts[string(scraped.ID)]
	if withScraper == nil {
		t.Fatalf("scraped library missing from %#v", rows)
	}
	for dim, want := range map[string]int{"unmatched": 1, "missing-artwork": 1, "broken": 0, "duplicate": 0} {
		if got, ok := withScraper[dim]; !ok || got != want {
			t.Errorf("scraped %s = %d (present %v), want %d", dim, got, ok, want)
		}
	}
	if _, ok := withScraper["scrape-failure"]; !ok {
		t.Error("scraped library omits scrape-failure, want it reported")
	}
	if _, ok := withScraper["no-scraper"]; ok {
		t.Error("scraped library reports no-scraper")
	}

	withoutScraper := counts[string(plain.ID)]
	if withoutScraper == nil {
		t.Fatalf("plain library missing from %#v", rows)
	}
	if got := withoutScraper["no-scraper"]; got != 1 {
		t.Errorf("plain no-scraper = %d, want 1", got)
	}
	for _, dim := range []string{"unmatched", "scrape-failure", "missing-artwork"} {
		if _, ok := withoutScraper[dim]; ok {
			t.Errorf("plain library reports %s, want it absent as not applicable", dim)
		}
	}

	items := `{"query":"query Q($libraryID:String!,$dimension:String!){ libraryHealthItems(libraryID:$libraryID,dimension:$dimension){ mediaID } }","variables":{"libraryID":"` + string(plain.ID) + `","dimension":"unmatched"}}`
	data, errs = post(t, handler, items, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("libraryHealthItems errors = %#v", errs)
	}
	var drill []HealthItemInfo
	mustUnmarshal(t, data["libraryHealthItems"], &drill)
	if len(drill) != 0 {
		t.Errorf("plain unmatched drill-down = %#v, want empty", drill)
	}

	rescan := func(libraryID store.LibraryID, field string) []graphError {
		_, errs := post(t, handler, `{"query":"mutation M($libraryID:String!){ `+field+`(libraryID:$libraryID){ affected } }","variables":{"libraryID":"`+string(libraryID)+`"}}`, authorizeManager)
		return errs
	}
	for _, field := range []string{"bulkRescanUnmatched", "bulkRescrapeScrapeFailures", "bulkFetchMissingArtwork"} {
		errs := rescan(plain.ID, field)
		if len(errs) != 1 || !strings.Contains(errs[0].Message, "not applicable") {
			t.Errorf("%s on plain library errors = %#v, want not applicable", field, errs)
		}
		if errs := rescan(scraped.ID, field); len(errs) != 0 {
			t.Errorf("%s on scraped library errors = %#v", field, errs)
		}
	}
}

type stubGraphCustomMetadata struct {
	providers map[string]bool
}

func (s stubGraphCustomMetadata) HasMetadataProvider(pluginID string) bool {
	return s.providers[pluginID]
}
func (s stubGraphCustomMetadata) SearchMetadata(context.Context, store.LibraryID, string, string, int, string, map[string]string) ([]identify.ExternalMetadataCandidate, error) {
	return nil, nil
}
func (s stubGraphCustomMetadata) FetchMetadata(context.Context, store.LibraryID, string, string, string, store.MediaID, string) (identify.ExternalMetadataDocument, error) {
	return identify.ExternalMetadataDocument{}, nil
}

func TestFixMatchSourcesIncludesWASMCustomMetadataProvider(t *testing.T) {
	// Not parallel: admin password checks share two process-wide slots.
	st := storetest.Open(t)
	ctx := context.Background()
	registry, err := newTestPluginRegistry([]plugin.Bundle{{
		ID:          "wasm-only",
		Version:     "1.0.0",
		DisplayName: plugin.L("WASM Meta"),
		MediaLabel:  plugin.L("Item"),
		Layouts:     []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry),
		auth.NewService(st),
		st,
		registry,
	)
	service := identify.NewService(identifyTestEngine{}, registry, st)
	service.SetCustomMetadataSource(stubGraphCustomMetadata{providers: map[string]bool{"wasm-only": true}})
	handler.SetIdentify(service)
	if err := st.SetAdminPassword(ctx, "correct horse battery", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	lib, err := st.CreateLibraryWithRoots(ctx, "WASM Lib", false, "wasm-only", "profile-default", []string{"/media/wasm"}, "")
	if err != nil {
		t.Fatal(err)
	}
	mediaID := bulkOpsImport(t, st, string(lib.ID), "item one", "/media/wasm/one.mp4", "sha256:wasm-one", "aaaa0000000000w1")
	openAdmin(t, handler)

	data, errs := post(t, handler, `{"query":"query Q($mediaID:ID!){ fixMatchSources(mediaID:$mediaID){ pluginID scraperID label acceptsPastedID isDefault } }","variables":{"mediaID":"`+string(mediaID)+`"}}`, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("fixMatchSources errors = %#v", errs)
	}
	var got []FixMatchSourceInfo
	mustUnmarshal(t, data["fixMatchSources"], &got)
	if len(got) != 1 || got[0].PluginID != "wasm-only" || got[0].ScraperID != identify.DefaultCustomMetadataScraperID || !got[0].AcceptsPastedID || !got[0].IsDefault {
		t.Fatalf("fixMatchSources = %+v, want single default WASM custom metadata source", got)
	}
}

type recordingContextualScorer struct {
	gotLibraryID store.LibraryID
	gotProfileID string
	calls        int
}

func (s *recordingContextualScorer) Score(identify.Candidate, identify.ParsedMedia) float64 {
	return 0.1
}

func (s *recordingContextualScorer) ScoreWithLibrary(ctx context.Context, libraryID store.LibraryID, _ identify.Candidate, _ identify.ParsedMedia) float64 {
	s.calls++
	s.gotLibraryID = libraryID
	s.gotProfileID = wasmrt.ProfileIDFromContext(ctx)
	return 0.88
}

type stubSearchCustomMetadata struct {
	stubGraphCustomMetadata
}

func (s stubSearchCustomMetadata) SearchMetadata(context.Context, store.LibraryID, string, string, int, string, map[string]string) ([]identify.ExternalMetadataCandidate, error) {
	return []identify.ExternalMetadataCandidate{{ExternalID: "c1", Scheme: "demo", Title: "Item One", Year: 2024}}, nil
}

func TestFixMatchCandidatesPassesLibraryAndProfileToScorer(t *testing.T) {
	// Not parallel: admin password checks share two process-wide slots.
	st := storetest.Open(t)
	ctx := context.Background()
	registry, err := newTestPluginRegistry([]plugin.Bundle{{
		ID:          "wasm-score",
		Version:     "1.0.0",
		DisplayName: plugin.L("WASM Score"),
		MediaLabel:  plugin.L("Item"),
		Layouts:     []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry),
		auth.NewService(st),
		st,
		registry,
	)
	service := identify.NewService(identifyTestEngine{}, registry, st)
	service.SetCustomMetadataSource(stubSearchCustomMetadata{stubGraphCustomMetadata{providers: map[string]bool{"wasm-score": true}}})
	scorer := &recordingContextualScorer{}
	service.RegisterScorer("wasm-score", scorer, 0.75)
	handler.SetIdentify(service)
	if err := st.SetAdminPassword(ctx, "correct horse battery", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	lib, err := st.CreateLibraryWithRoots(ctx, "Score Lib", false, "wasm-score", "profile-default", []string{"/media/score"}, "")
	if err != nil {
		t.Fatal(err)
	}
	mediaID := bulkOpsImport(t, st, string(lib.ID), "item one", "/media/score/one.mp4", "sha256:score-one", "aaaa0000000000s1")
	openAdmin(t, handler)

	query := `{"query":"query Q($mediaID:ID!,$pluginID:String!,$scraperID:String!,$query:String!){ fixMatchCandidates(mediaID:$mediaID,pluginID:$pluginID,scraperID:$scraperID,query:$query){ id confidence scored } }","variables":{"mediaID":"` + string(mediaID) + `","pluginID":"wasm-score","scraperID":"` + identify.DefaultCustomMetadataScraperID + `","query":"Item One"}}`
	data, errs := post(t, handler, query, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("fixMatchCandidates errors = %#v", errs)
	}
	var got []FixMatchCandidateInfo
	mustUnmarshal(t, data["fixMatchCandidates"], &got)
	if len(got) != 1 || !got[0].Scored || got[0].Confidence != 0.88 {
		t.Fatalf("fixMatchCandidates = %+v, want scored 0.88", got)
	}
	if scorer.calls != 1 || scorer.gotLibraryID != lib.ID || scorer.gotProfileID == "" {
		t.Fatalf("scorer got calls=%d library=%q profile=%q, want calls=1 library=%q non-empty profile", scorer.calls, scorer.gotLibraryID, scorer.gotProfileID, lib.ID)
	}
}
