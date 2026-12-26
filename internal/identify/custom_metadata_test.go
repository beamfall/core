package identify_test

import (
	"context"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	sdk "github.com/beamfall/plugin-sdk"
)

type fakeCustomMetadataSource struct {
	providers   map[string]bool
	searchCalls []customSearchCall
	fetchCalls  []customFetchCall
	searchFn    func(year int) ([]identify.ExternalMetadataCandidate, error)
	fetchDoc    identify.ExternalMetadataDocument
	fetchErr    error
}

type customSearchCall struct {
	libraryID   store.LibraryID
	pluginID    string
	query       string
	year        int
	mediaClass  string
	externalIDs map[string]string
}

type customFetchCall struct {
	libraryID  store.LibraryID
	pluginID   string
	externalID string
	scheme     string
	mediaID    store.MediaID
	locale     string
}

func (f *fakeCustomMetadataSource) HasMetadataProvider(pluginID string) bool {
	return f.providers[pluginID]
}

func (f *fakeCustomMetadataSource) SearchMetadata(_ context.Context, libraryID store.LibraryID, pluginID, query string, year int, mediaClass string, externalIDs map[string]string) ([]identify.ExternalMetadataCandidate, error) {
	copied := make(map[string]string, len(externalIDs))
	for k, v := range externalIDs {
		copied[k] = v
	}
	f.searchCalls = append(f.searchCalls, customSearchCall{
		libraryID: libraryID, pluginID: pluginID, query: query, year: year, mediaClass: mediaClass, externalIDs: copied,
	})
	if f.searchFn != nil {
		return f.searchFn(year)
	}
	return nil, nil
}

func (f *fakeCustomMetadataSource) FetchMetadata(_ context.Context, libraryID store.LibraryID, pluginID, externalID, scheme string, mediaID store.MediaID, locale string) (identify.ExternalMetadataDocument, error) {
	f.fetchCalls = append(f.fetchCalls, customFetchCall{
		libraryID: libraryID, pluginID: pluginID, externalID: externalID, scheme: scheme, mediaID: mediaID, locale: locale,
	})
	if f.fetchErr != nil {
		return identify.ExternalMetadataDocument{}, f.fetchErr
	}
	return f.fetchDoc, nil
}

type customMetaFetcher struct {
	urls []string
	data []byte
	err  error
}

func (f *customMetaFetcher) FetchResource(_ context.Context, rawURL string) ([]byte, error) {
	f.urls = append(f.urls, rawURL)
	if f.err != nil {
		return nil, f.err
	}
	return f.data, nil
}

type fakeArtworkStore struct {
	sidecarLocked map[string]bool
	imported      map[string][]byte
	has           map[string]bool
}

func newFakeArtworkStore() *fakeArtworkStore {
	return &fakeArtworkStore{
		sidecarLocked: map[string]bool{},
		imported:      map[string][]byte{},
		has:           map[string]bool{},
	}
}

func (a *fakeArtworkStore) ImportArtwork(_ context.Context, id store.MediaID, slot string, data []byte) error {
	key := string(id) + "\x00" + slot
	a.imported[key] = append([]byte(nil), data...)
	a.has[key] = true
	return nil
}

func (a *fakeArtworkStore) HasArtwork(id store.MediaID, slot string) bool {
	return a.has[string(id)+"\x00"+slot]
}

func (a *fakeArtworkStore) IsGeneratedArtwork(store.MediaID, string) bool { return false }
func (a *fakeArtworkStore) HasEntityPoster(store.EntityID) bool           { return false }
func (a *fakeArtworkStore) EntityPosterInherited(store.EntityID) bool     { return false }
func (a *fakeArtworkStore) ImportEntityPoster(context.Context, store.EntityID, []byte) error {
	return nil
}
func (a *fakeArtworkStore) IsArtworkLocked(id store.MediaID, slot string) bool {
	return a.sidecarLocked[string(id)+"\x00"+slot]
}

type recordingEngine struct {
	searchCalls int
	lookupCalls int
}

func (e *recordingEngine) Search(context.Context, plugin.ScraperSpec, string, ...scrape.Variables) ([]scrape.Result, error) {
	e.searchCalls++
	return []scrape.Result{{ID: "decl-1", Fields: map[string]any{"title": "Declarative Match"}}}, nil
}

func (e *recordingEngine) Lookup(context.Context, plugin.ScraperSpec, string, ...scrape.Variables) (scrape.Result, error) {
	e.lookupCalls++
	return scrape.Result{ID: "decl-1", Fields: map[string]any{"title": "Declarative Match"}}, nil
}

type staticBundles map[plugin.ID]plugin.Bundle

func (b staticBundles) Bundle(id plugin.ID) (plugin.Bundle, bool) {
	bundle, ok := b[id]
	return bundle, ok
}

func TestCustomMetadataSearchRoutingAndYearFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Custom Lib", false, "wasm-meta", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Class: store.MediaClassVideo, Path: "/lib/harbor.mkv", Title: "Harbor Signal",
		ContentFingerprint: "fp-custom-search", SizeBytes: 1024, Container: "mkv", Codec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddMediaExternalID(ctx, media.ID, "imdb", "tt1234567"); err != nil {
		t.Fatal(err)
	}

	custom := &fakeCustomMetadataSource{
		providers: map[string]bool{"wasm-meta": true},
		searchFn: func(year int) ([]identify.ExternalMetadataCandidate, error) {
			if year > 0 {
				return nil, nil // force year-fallback retry
			}
			return []identify.ExternalMetadataCandidate{
				{
					ExternalID: "ext-42",
					Scheme:     "customid",
					Title:      "Harbor Signal",
					Summary:    "A foggy coast story.",
					Year:       2021,
					ImageURL:   "https://img.example/poster.jpg",
					Fields:     map[string]any{"sequence": 2, "index": 5, "popularity": 9.5},
				},
			}, nil
		},
	}
	engine := &recordingEngine{}
	bundles := staticBundles{
		"wasm-meta": {
			ID: "wasm-meta",
			Scrapers: []plugin.ScraperSpec{
				{ID: "legacy-decl", SearchTemplate: "https://decl.example?q={query}", CandidateIDPath: "id"},
			},
		},
	}
	svc := identify.NewService(engine, bundles, st)
	svc.SetCustomMetadataSource(custom)
	svc.SetExternalIDStore(st)

	for _, scraperID := range []string{"", "wasm-meta", "wasm"} {
		custom.searchCalls = nil
		got, err := svc.SearchYear(ctx, "wasm-meta", scraperID, "Harbor Signal", media.ID, 2024)
		if err != nil {
			t.Fatalf("SearchYear(%q): %v", scraperID, err)
		}
		if len(got) != 1 || got[0].ID != "ext-42" || got[0].Year != 2021 || got[0].Sequence != 2 || got[0].Index != 5 || got[0].Popularity != 9.5 {
			t.Fatalf("SearchYear(%q) got = %+v", scraperID, got)
		}
		if got[0].Artwork[artwork.SlotPoster] != "https://img.example/poster.jpg" {
			t.Fatalf("SearchYear(%q) artwork = %+v", scraperID, got[0].Artwork)
		}
		if len(custom.searchCalls) != 2 || custom.searchCalls[0].year != 2024 || custom.searchCalls[1].year != 0 {
			t.Fatalf("SearchYear(%q) calls = %+v, want retry with year=0", scraperID, custom.searchCalls)
		}
		if custom.searchCalls[0].libraryID != lib.ID || custom.searchCalls[0].mediaClass != string(store.MediaClassVideo) || custom.searchCalls[0].externalIDs["imdb"] != "tt1234567" {
			t.Fatalf("SearchYear(%q) context = %+v", scraperID, custom.searchCalls[0])
		}
	}

	// Declarative scraper IDs continue to route to Engine.Search.
	decl, err := svc.Search(ctx, "wasm-meta", "legacy-decl", "Harbor Signal", media.ID)
	if err != nil {
		t.Fatalf("declarative Search: %v", err)
	}
	if len(decl) != 1 || decl[0].ID != "decl-1" || engine.searchCalls != 1 {
		t.Fatalf("declarative Search got=%+v engineCalls=%d", decl, engine.searchCalls)
	}
}

func TestCustomMetadataApplyRespectsFieldAndArtworkLocks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Lock Lib", false, "wasm-meta", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Class: store.MediaClassVideo, Path: "/lib/locked.mkv", Title: "Initial Title",
		ContentFingerprint: "fp-custom-locks", SizeBytes: 2048, Container: "mkv", Codec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Operator manually locks title and poster artwork slot.
	manualTitle := "Operator Locked Title"
	if err := st.UpdateMediaMetadata(ctx, media.ID, store.MediaMetadata{Title: &manualTitle}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetMediaFieldLock(ctx, media.ID, "title", true, store.LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetMediaFieldLock(ctx, media.ID, store.ArtworkLockField(artwork.SlotPoster), true, store.LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatal(err)
	}

	custom := &fakeCustomMetadataSource{
		providers: map[string]bool{"wasm-meta": true},
		fetchDoc: identify.ExternalMetadataDocument{
			ExternalID: "ext-99",
			Title:      "Plugin Title",
			Summary:    "Plugin Summary",
			Year:       2023,
			ImageURL:   "https://img.example/new-poster.jpg",
			ExternalIDs: map[string]string{
				"tmdb": "555",
			},
			Fields: []store.MediaField{
				{Name: "edition", Type: store.EntityFieldText, Text: "Director Cut"},
			},
		},
	}
	fetcher := &customMetaFetcher{data: []byte("poster-bytes")}
	art := newFakeArtworkStore()
	svc := identify.NewService(&recordingEngine{}, staticBundles{}, st)
	svc.SetCustomMetadataSource(custom)
	svc.SetArtwork(fetcher, art)

	if err := svc.Apply(ctx, media.ID, "wasm-meta", "", "ext-99"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	got, err := st.Media(ctx, media.ID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != manualTitle {
		t.Fatalf("locked title overwritten: got %q, want %q", got.Title, manualTitle)
	}
	if got.Summary != "Plugin Summary" || got.Year != 2023 {
		t.Fatalf("unlocked metadata not applied: summary=%q year=%d", got.Summary, got.Year)
	}
	if len(fetcher.urls) != 0 {
		t.Fatalf("locked poster must not be fetched; fetched %v", fetcher.urls)
	}
	extIDs, err := st.MediaExternalIDs(ctx, media.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(extIDs, func(id store.MediaExternalID) bool { return id.Scheme == "tmdb" && id.Value == "555" }) {
		t.Fatalf("expected external ID tmdb=555, got %+v", extIDs)
	}
	fields, err := st.MediaFields(ctx, media.ID, store.LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(fields, func(f store.MediaField) bool { return f.Name == "edition" && f.Text == "Director Cut" }) {
		t.Fatalf("expected typed MediaField edition, got %+v", fields)
	}
	prov, found, err := st.MediaMetadataProvenance(ctx, media.ID)
	if err != nil || !found || prov.PluginID != "wasm-meta" || prov.ScraperID != "wasm" || prov.CandidateID != "ext-99" {
		t.Fatalf("unexpected provenance: %+v found=%v err=%v", prov, found, err)
	}

	// Unlock poster via ClearLocks on ApplyFixMatch (while keeping title locked) and verify poster fetch goes through s.fetcher.
	if _, err := st.SetMediaFieldLock(ctx, media.ID, store.ArtworkLockField(artwork.SlotPoster), false, store.LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplyFixMatch(ctx, media.ID, "wasm-meta", "wasm", "ext-99", nil, nil, ""); err != nil {
		t.Fatalf("ApplyFixMatch: %v", err)
	}
	if len(fetcher.urls) != 1 || fetcher.urls[0] != "https://img.example/new-poster.jpg" {
		t.Fatalf("expected poster fetched via FetchResource, got %v", fetcher.urls)
	}
	if string(art.imported[string(media.ID)+"\x00"+artwork.SlotPoster]) != "poster-bytes" {
		t.Fatalf("poster bytes not imported into slot poster")
	}

	// Refresh works against custom metadata provenance without a declarative bundle.
	custom.fetchDoc.Summary = "Refreshed Summary"
	if err := svc.Refresh(ctx, media.ID); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	refreshed, err := st.Media(ctx, media.ID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.Title != manualTitle || refreshed.Summary != "Refreshed Summary" {
		t.Fatalf("Refresh got title=%q summary=%q", refreshed.Title, refreshed.Summary)
	}
}

func TestCustomMetadataSidecarArtworkLockPreventsFetch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Sidecar Lib", false, "wasm-meta", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Class: store.MediaClassVideo, Path: "/lib/sidecar.mkv", Title: "Sidecar",
		ContentFingerprint: "fp-custom-sidecar", SizeBytes: 512, Container: "mkv", Codec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}
	custom := &fakeCustomMetadataSource{
		providers: map[string]bool{"wasm-meta": true},
		fetchDoc: identify.ExternalMetadataDocument{
			ExternalID: "ext-s1",
			Title:      "Sidecar Updated",
			ImageURL:   "https://img.example/should-not-fetch.jpg",
		},
	}
	fetcher := &customMetaFetcher{data: []byte("img")}
	art := newFakeArtworkStore()
	art.sidecarLocked[string(media.ID)+"\x00"+artwork.SlotPoster] = true

	svc := identify.NewService(&recordingEngine{}, nil, st)
	svc.SetCustomMetadataSource(custom)
	svc.SetArtwork(fetcher, art)

	if err := svc.Apply(ctx, media.ID, "wasm-meta", "wasm", "ext-s1"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(fetcher.urls) != 0 {
		t.Fatalf("sidecar-locked poster must not be fetched, got %v", fetcher.urls)
	}
}

func TestAutoIdentifyPureWASMCustomMetadataAndDynamicScorer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Auto Lib", false, "wasm-only", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Class: store.MediaClassVideo, Path: "/lib/signal.mkv", Title: "Signal",
		ContentFingerprint: "fp-auto-wasm", SizeBytes: 512, Container: "mkv", Codec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}
	custom := &fakeCustomMetadataSource{
		providers: map[string]bool{"wasm-only": true},
		searchFn: func(int) ([]identify.ExternalMetadataCandidate, error) {
			return []identify.ExternalMetadataCandidate{
				{ExternalID: "c1", Title: "Signal", Year: 2022},
				{ExternalID: "c2", Title: "Other", Year: 2010},
			}, nil
		},
		fetchDoc: identify.ExternalMetadataDocument{
			ExternalID: "c1",
			Title:      "Signal Resolved",
			Summary:    "Auto-applied via WASM.",
			Year:       2022,
		},
	}
	svc := identify.NewService(&recordingEngine{}, nil, st)
	svc.SetCustomMetadataSource(custom)
	svc.SetAutoStores(st, st)

	scorer := &batchStubScorer{scores: []float64{0.92, 0.25}}
	svc.SetDynamicScorerLookup(func(pluginID string) (identify.MatchScorer, float64, bool) {
		if pluginID == "wasm-only" {
			return scorer, 0.8, true
		}
		return nil, 0, false
	})

	outcome, err := svc.AutoIdentify(ctx, media.ID, "wasm-only", "fp-auto-wasm", identify.ParsedMedia{
		Class: "video", Title: "Signal", Year: 2022,
	})
	if err != nil {
		t.Fatalf("AutoIdentify: %v", err)
	}
	if !outcome.Applied || outcome.ScraperID != "wasm" || outcome.Decision.Score != 0.92 {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}
	if scorer.batchCalls != 1 || scorer.lastLibID != lib.ID {
		t.Fatalf("expected 1 batch call with libraryID %q, got calls=%d lib=%q", lib.ID, scorer.batchCalls, scorer.lastLibID)
	}
	got, err := st.Media(ctx, media.ID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Signal Resolved" || got.Summary != "Auto-applied via WASM." {
		t.Fatalf("unexpected applied media: %+v", got)
	}
}

func TestCustomMetadataSchemeSurvivesSearchApplyRefreshAndAtomicExternalIDs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Scheme Lib", false, "wasm-scheme", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Class: store.MediaClassVideo, Path: "/lib/echo.mkv", Title: "Echo",
		ContentFingerprint: "fp-scheme-wasm", SizeBytes: 256, Container: "mkv", Codec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}
	custom := &fakeCustomMetadataSource{
		providers: map[string]bool{"wasm-scheme": true},
		searchFn: func(int) ([]identify.ExternalMetadataCandidate, error) {
			return []identify.ExternalMetadataCandidate{
				{ExternalID: "ext-42", Scheme: "myprov", Title: "Echo", Year: 2023},
			}, nil
		},
		fetchDoc: identify.ExternalMetadataDocument{
			ExternalID:  "ext-42",
			Title:       "Echo Resolved",
			Year:        2023,
			ExternalIDs: map[string]string{"myprov": "ext-42", "imdb": "tt0042042"},
		},
	}
	svc := identify.NewService(&recordingEngine{}, nil, st)
	svc.SetCustomMetadataSource(custom)
	svc.SetExternalIDStore(st)

	// 1. Search populates scheme without relying on compiled candidateSchemes map.
	cands, err := svc.Search(ctx, "wasm-scheme", identify.DefaultCustomMetadataScraperID, "Echo", media.ID)
	if err != nil || len(cands) != 1 || cands[0].ID != "ext-42" {
		t.Fatalf("Search = (%+v, %v)", cands, err)
	}

	// 2. Apply forwards scheme "myprov" and commits external IDs atomically.
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	if _, err := svc.ApplyFixMatchRequestReceipt(ctx, identify.FixMatchRequest{
		RequestID:   "req-scheme-1",
		MediaID:     media.ID,
		PluginID:    "wasm-scheme",
		ScraperID:   identify.DefaultCustomMetadataScraperID,
		CandidateID: "ext-42",
		Filter:      filter,
	}); err != nil {
		t.Fatalf("ApplyFixMatchRequestReceipt: %v", err)
	}
	if got := custom.fetchCalls[len(custom.fetchCalls)-1].scheme; got != "myprov" {
		t.Fatalf("FetchMetadata scheme on apply = %q, want %q", got, "myprov")
	}
	extIDs, err := st.MediaExternalIDs(ctx, media.ID)
	if err != nil || len(extIDs) != 2 {
		t.Fatalf("expected 2 atomically committed external IDs, got (%+v, %v)", extIDs, err)
	}

	// 3. Replay returns Replayed=true with external IDs already durably committed.
	receipt, err := svc.ApplyFixMatchRequestReceipt(ctx, identify.FixMatchRequest{
		RequestID:   "req-scheme-1",
		MediaID:     media.ID,
		PluginID:    "wasm-scheme",
		ScraperID:   identify.DefaultCustomMetadataScraperID,
		CandidateID: "ext-42",
		Filter:      filter,
	})
	if err != nil || !receipt.Replayed {
		t.Fatalf("replay = (%+v, %v), want replayed", receipt, err)
	}

	// 4. Refresh after restarting service (fresh empty in-memory scheme map) recovers scheme from stored external IDs.
	freshSvc := identify.NewService(&recordingEngine{}, nil, st)
	freshSvc.SetCustomMetadataSource(custom)
	freshSvc.SetExternalIDStore(st)
	prevCalls := len(custom.fetchCalls)
	if err := freshSvc.Refresh(ctx, media.ID); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if len(custom.fetchCalls) != prevCalls+1 || custom.fetchCalls[len(custom.fetchCalls)-1].scheme != "myprov" {
		t.Fatalf("FetchMetadata scheme on refresh = %+v, want myprov", custom.fetchCalls[len(custom.fetchCalls)-1])
	}
}

func TestHealthProfileDynamicWASMScorerAndCustomMetadata(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	bundles, err := plugin.NewRegistry([]plugin.Bundle{{
		ID:           "wasm-hp",
		Version:      "1.0.0",
		SDKFloor:     sdk.Version,
		SDKCeiling:   sdk.Version,
		DisplayName:  plugin.L("WASM HP"),
		MediaLabel:   plugin.L("Item"),
		MediaClasses: []string{"video"},
		Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	svc := identify.NewService(&recordingEngine{}, bundles, st)
	svc.SetCustomMetadataSource(&fakeCustomMetadataSource{providers: map[string]bool{"wasm-hp": true}})
	svc.SetDynamicScorerLookup(func(pluginID string) (identify.MatchScorer, float64, bool) {
		if pluginID == "wasm-hp" {
			return &batchStubScorer{scores: []float64{0.9}}, 0.8, true
		}
		return nil, 0, false
	})
	profile := svc.HealthProfile("wasm-hp")
	if !profile.Searchable || !profile.AutoIdentify {
		t.Fatalf("expected Searchable=true and AutoIdentify=true for dynamic WASM provider+scorer, got %+v", profile)
	}
}
