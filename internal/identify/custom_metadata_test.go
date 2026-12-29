package identify_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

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
		if len(got) != 1 || got[0].ID != "bfscheme:customid:ext-42" || got[0].Year != 2021 || got[0].Sequence != 2 || got[0].Index != 5 || got[0].Popularity != 9.5 {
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

	// 1. Search encodes scheme directly into Candidate.ID (stateless).
	cands, err := svc.Search(ctx, "wasm-scheme", identify.DefaultCustomMetadataScraperID, "Echo", media.ID)
	if err != nil || len(cands) != 1 || cands[0].ID == "ext-42" {
		t.Fatalf("Search = (%+v, %v), want scheme-encoded ID", cands, err)
	}
	chosenID := cands[0].ID

	// 2. Apply on a brand-new Service (simulating restart) still forwards scheme "myprov" and raw ID "ext-42",
	// and commits external IDs atomically.
	applySvc := identify.NewService(&recordingEngine{}, nil, st)
	applySvc.SetCustomMetadataSource(custom)
	applySvc.SetExternalIDStore(st)
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	if _, err := applySvc.ApplyFixMatchRequestReceipt(ctx, identify.FixMatchRequest{
		RequestID:   "req-scheme-1",
		MediaID:     media.ID,
		PluginID:    "wasm-scheme",
		ScraperID:   identify.DefaultCustomMetadataScraperID,
		CandidateID: chosenID,
		Filter:      filter,
	}); err != nil {
		t.Fatalf("ApplyFixMatchRequestReceipt: %v", err)
	}
	if got := custom.fetchCalls[len(custom.fetchCalls)-1]; got.scheme != "myprov" || got.externalID != "ext-42" {
		t.Fatalf("FetchMetadata on apply = %+v, want scheme=myprov externalID=ext-42", got)
	}
	extIDs, err := st.MediaExternalIDs(ctx, media.ID)
	if err != nil || len(extIDs) != 2 {
		t.Fatalf("expected 2 atomically committed external IDs, got (%+v, %v)", extIDs, err)
	}

	// 3. Replay returns Replayed=true with external IDs already durably committed.
	receipt, err := applySvc.ApplyFixMatchRequestReceipt(ctx, identify.FixMatchRequest{
		RequestID:   "req-scheme-1",
		MediaID:     media.ID,
		PluginID:    "wasm-scheme",
		ScraperID:   identify.DefaultCustomMetadataScraperID,
		CandidateID: chosenID,
		Filter:      filter,
	})
	if err != nil || !receipt.Replayed {
		t.Fatalf("replay = (%+v, %v), want replayed", receipt, err)
	}

	// 4. Refresh on a third fresh Service still passes scheme "myprov" and raw ID "ext-42".
	freshSvc := identify.NewService(&recordingEngine{}, nil, st)
	freshSvc.SetCustomMetadataSource(custom)
	freshSvc.SetExternalIDStore(st)
	prevCalls := len(custom.fetchCalls)
	if err := freshSvc.Refresh(ctx, media.ID); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := custom.fetchCalls[len(custom.fetchCalls)-1]; len(custom.fetchCalls) != prevCalls+1 || got.scheme != "myprov" || got.externalID != "ext-42" {
		t.Fatalf("FetchMetadata on refresh = %+v, want scheme=myprov externalID=ext-42", got)
	}
}

func TestCustomMetadataEncodedCandidateIDDisambiguatesSchemesAndColons(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Multi Scheme Lib", false, "wasm-multi", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Class: store.MediaClassVideo, Path: "/lib/dual.mkv", Title: "Dual",
		ContentFingerprint: "fp-dual-wasm", SizeBytes: 256, Container: "mkv", Codec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}
	custom := &fakeCustomMetadataSource{
		providers: map[string]bool{"wasm-multi": true},
		searchFn: func(int) ([]identify.ExternalMetadataCandidate, error) {
			return []identify.ExternalMetadataCandidate{
				{ExternalID: "42", Scheme: "tmdb", Title: "Dual TMDB", Year: 2024},
				{ExternalID: "42", Scheme: "tvdb", Title: "Dual TVDB", Year: 2024},
				{ExternalID: "42", Scheme: "", Title: "Schemeless", Year: 2024},
				{ExternalID: "urn:foo:123", Scheme: "custom:ns", Title: "Colon ID", Year: 2024},
				{ExternalID: "bfscheme:tmdb:42", Title: "Reserved"},
				{ExternalID: "bfscheme::bfscheme:tmdb:42", Title: "Nested"},
				{ExternalID: "bfscheme:tmdb:42", Scheme: "custom", Title: "Scoped"},
			}, nil
		},
		fetchDoc: identify.ExternalMetadataDocument{Title: "Resolved", Year: 2024},
	}

	// Search on Service #1.
	searchSvc := identify.NewService(&recordingEngine{}, nil, st)
	searchSvc.SetCustomMetadataSource(custom)
	cands, err := searchSvc.Search(ctx, "wasm-multi", identify.DefaultCustomMetadataScraperID, "Dual", media.ID)
	if err != nil || len(cands) != 7 {
		t.Fatalf("Search = (%+v, %v)", cands, err)
	}
	if cands[0].ID == cands[1].ID {
		t.Fatalf("same raw ID under tmdb and tvdb must produce distinct Candidate.IDs: %+v", cands[:2])
	}
	// Lookup on fresh Service #2 (simulating restart) resolves every scheme and raw ID exactly.
	lookupSvc := identify.NewService(&recordingEngine{}, nil, st)
	lookupSvc.SetCustomMetadataSource(custom)
	wants := []struct{ scheme, extID string }{
		{"tmdb", "42"},
		{"tvdb", "42"},
		{"", "42"},
		{"custom:ns", "urn:foo:123"},
		{"", "bfscheme:tmdb:42"},
		{"", "bfscheme::bfscheme:tmdb:42"},
		{"custom", "bfscheme:tmdb:42"},
	}
	for i, want := range wants {
		before := len(custom.fetchCalls)
		if _, err := lookupSvc.Lookup(ctx, "wasm-multi", identify.DefaultCustomMetadataScraperID, cands[i].ID, media.ID); err != nil {
			t.Fatalf("Lookup(%q): %v", cands[i].ID, err)
		}
		got := custom.fetchCalls[before]
		if got.scheme != want.scheme || got.externalID != want.extID {
			t.Fatalf("Lookup[%d] fetched (%q, %q), want (%q, %q)", i, got.scheme, got.externalID, want.scheme, want.extID)
		}
	}

	// Apply tvdb:42 on Service #2, then Refresh on fresh Service #3 -> preserves tvdb + 42 and writes raw external ID.
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	if _, err := lookupSvc.ApplyFixMatchRequestReceipt(ctx, identify.FixMatchRequest{
		RequestID:   "req-tvdb-42",
		MediaID:     media.ID,
		PluginID:    "wasm-multi",
		ScraperID:   identify.DefaultCustomMetadataScraperID,
		CandidateID: cands[1].ID,
		Filter:      filter,
	}); err != nil {
		t.Fatalf("Apply(tvdb:42): %v", err)
	}
	extIDs, err := st.MediaExternalIDs(ctx, media.ID)
	if err != nil || len(extIDs) != 1 || extIDs[0].Scheme != "tvdb" || extIDs[0].Value != "42" {
		t.Fatalf("expected raw external ID {tvdb, 42} committed, got (%+v, %v)", extIDs, err)
	}

	refreshSvc := identify.NewService(&recordingEngine{}, nil, st)
	refreshSvc.SetCustomMetadataSource(custom)
	before := len(custom.fetchCalls)
	if err := refreshSvc.Refresh(ctx, media.ID); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := custom.fetchCalls[before]; got.scheme != "tvdb" || got.externalID != "42" {
		t.Fatalf("Refresh fetched (%q, %q), want (tvdb, 42)", got.scheme, got.externalID)
	}
	// A stored ID from an earlier match must not change a schemeless selection.
	lookupSvc.SetExternalIDStore(st)
	before = len(custom.fetchCalls)
	if _, err := lookupSvc.Lookup(ctx, "wasm-multi", identify.DefaultCustomMetadataScraperID, cands[2].ID, media.ID); err != nil {
		t.Fatal(err)
	}
	if got := custom.fetchCalls[before]; got.scheme != "" || got.externalID != "42" {
		t.Fatalf("explicit schemeless lookup = (%q, %q)", got.scheme, got.externalID)
	}
	if err := st.AddMediaExternalID(ctx, media.ID, "custom", "bfscheme:tmdb:42"); err != nil {
		t.Fatal(err)
	}
	before = len(custom.fetchCalls)
	if _, err := lookupSvc.Lookup(ctx, "wasm-multi", identify.DefaultCustomMetadataScraperID, cands[4].ID, media.ID); err != nil {
		t.Fatal(err)
	}
	if got := custom.fetchCalls[before]; got.scheme != "" || got.externalID != "bfscheme:tmdb:42" {
		t.Fatalf("schemeless lookup = (%q, %q)", got.scheme, got.externalID)
	}

}

func TestCustomMetadataLookupPreservesEncodedIdentityIntoApplyAndRefresh(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Lookup Identity Lib", false, "wasm-id", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Class: store.MediaClassVideo, Path: "/lib/roundtrip.mkv", Title: "Roundtrip",
		ContentFingerprint: "fp-roundtrip-wasm", SizeBytes: 256, Container: "mkv", Codec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}
	custom := &fakeCustomMetadataSource{
		providers: map[string]bool{"wasm-id": true},
		searchFn: func(int) ([]identify.ExternalMetadataCandidate, error) {
			return []identify.ExternalMetadataCandidate{
				{ExternalID: "42", Scheme: "tmdb", Title: "TMDB Match", Year: 2024},
				{ExternalID: "42", Scheme: "tvdb", Title: "TVDB Match", Year: 2024},
			}, nil
		},
		fetchDoc: identify.ExternalMetadataDocument{
			ExternalID: "42",
			Title:      "Resolved Match",
			Year:       2024,
		},
	}

	// 1. Search on Service #1.
	searchSvc := identify.NewService(&recordingEngine{}, nil, st)
	searchSvc.SetCustomMetadataSource(custom)
	cands, err := searchSvc.Search(ctx, "wasm-id", identify.DefaultCustomMetadataScraperID, "Roundtrip", media.ID)
	if err != nil || len(cands) != 2 {
		t.Fatalf("Search = (%+v, %v)", cands, err)
	}

	// 2. Lookup on fresh Service #2 must preserve the encoded scheme identity in returned Candidate.ID.
	lookupSvc := identify.NewService(&recordingEngine{}, nil, st)
	lookupSvc.SetCustomMetadataSource(custom)
	lookupCand, err := lookupSvc.Lookup(ctx, "wasm-id", identify.DefaultCustomMetadataScraperID, cands[1].ID, media.ID)
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if lookupCand.ID != cands[1].ID {
		t.Fatalf("Lookup returned ID %q, want encoded identity %q", lookupCand.ID, cands[1].ID)
	}
	if got := custom.fetchCalls[len(custom.fetchCalls)-1]; got.scheme != "tvdb" || got.externalID != "42" {
		t.Fatalf("Lookup FetchMetadata = %+v, want (tvdb, 42)", got)
	}

	// 3. Apply on fresh Service #3 using Lookup's returned ID (not Search's ID).
	applySvc := identify.NewService(&recordingEngine{}, nil, st)
	applySvc.SetCustomMetadataSource(custom)
	if err := applySvc.Apply(ctx, media.ID, "wasm-id", identify.DefaultCustomMetadataScraperID, lookupCand.ID); err != nil {
		t.Fatalf("Apply(lookupCand.ID): %v", err)
	}
	if got := custom.fetchCalls[len(custom.fetchCalls)-1]; got.scheme != "tvdb" || got.externalID != "42" {
		t.Fatalf("Apply FetchMetadata = %+v, want (tvdb, 42)", got)
	}
	extIDs, err := st.MediaExternalIDs(ctx, media.ID)
	if err != nil || len(extIDs) != 1 || extIDs[0].Scheme != "tvdb" || extIDs[0].Value != "42" {
		t.Fatalf("expected raw external ID {tvdb, 42} (no bfscheme: prefix), got (%+v, %v)", extIDs, err)
	}

	// 4. Refresh on fresh Service #4 preserves (tvdb, 42).
	refreshSvc := identify.NewService(&recordingEngine{}, nil, st)
	refreshSvc.SetCustomMetadataSource(custom)
	before := len(custom.fetchCalls)
	if err := refreshSvc.Refresh(ctx, media.ID); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := custom.fetchCalls[before]; got.scheme != "tvdb" || got.externalID != "42" {
		t.Fatalf("Refresh FetchMetadata = %+v, want (tvdb, 42)", got)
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

func TestCustomMetadataCorrectionReplacesExternalIDForSubsequentSearch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Replace ID Lib", false, "wasm-replace", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Class: store.MediaClassVideo, Path: "/lib/replace.mkv", Title: "Replace",
		ContentFingerprint: "fp-replace-tmdb", SizeBytes: 256, Container: "mkv", Codec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddMediaExternalID(ctx, media.ID, "imdb", "tt1111111"); err != nil {
		t.Fatal(err)
	}
	custom := &fakeCustomMetadataSource{
		providers: map[string]bool{"wasm-replace": true},
		fetchDoc: identify.ExternalMetadataDocument{
			ExternalID:  "10",
			Title:       "First Match",
			Year:        2020,
			ExternalIDs: map[string]string{"tmdb": "10", "tvdb": "100"},
		},
	}
	svc := identify.NewService(&recordingEngine{}, nil, st)
	svc.SetCustomMetadataSource(custom)
	svc.SetExternalIDStore(st)
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}

	if _, err := svc.ApplyFixMatchRequestReceipt(ctx, identify.FixMatchRequest{
		RequestID:   "req-replace-1",
		MediaID:     media.ID,
		PluginID:    "wasm-replace",
		ScraperID:   identify.DefaultCustomMetadataScraperID,
		CandidateID: "bfscheme:tmdb:10",
		Filter:      filter,
	}); err != nil {
		t.Fatalf("first ApplyFixMatch: %v", err)
	}

	custom.fetchDoc = identify.ExternalMetadataDocument{
		ExternalID:  "20",
		Title:       "Corrected Match",
		Year:        2024,
		ExternalIDs: map[string]string{"tmdb": "20"},
	}
	if _, err := svc.ApplyFixMatchRequestReceipt(ctx, identify.FixMatchRequest{
		RequestID:   "req-replace-2",
		MediaID:     media.ID,
		PluginID:    "wasm-replace",
		ScraperID:   identify.DefaultCustomMetadataScraperID,
		CandidateID: "bfscheme:tmdb:20",
		Filter:      filter,
	}); err != nil {
		t.Fatalf("second ApplyFixMatch: %v", err)
	}

	if _, err := svc.SearchYear(ctx, "wasm-replace", identify.DefaultCustomMetadataScraperID, "Corrected", media.ID, 2024); err != nil {
		t.Fatalf("SearchYear: %v", err)
	}
	last := custom.searchCalls[len(custom.searchCalls)-1]
	if last.externalIDs["tmdb"] != "20" || last.externalIDs["tvdb"] != "" || last.externalIDs["imdb"] != "tt1111111" {
		t.Fatalf("subsequent SearchYear externalIDs = %+v, want tmdb=20 no tvdb imdb=tt1111111", last.externalIDs)
	}
}

func TestCustomMetadataPrunesScraperLinksAndAppliesTagsPreservingUserTags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Tags & Links Lib", false, "wasm-tags", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Class: store.MediaClassVideo, Path: "/lib/tags.mkv", Title: "Tags Film",
		ContentFingerprint: "fp-tags-links", SizeBytes: 256, Container: "mkv", Codec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Seed one scraper-owned entity link (should be pruned) and one operator-owned link (must stay).
	now := time.Now().UTC()
	if err := st.UpsertEntity(ctx, store.Entity{ID: "dir-old", LibraryID: lib.ID, Kind: "person", Title: "Old Scraper Director"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(ctx, store.Entity{ID: "dir-user", LibraryID: lib.ID, Kind: "person", Title: "User Director"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertHydratedEntityRelation(ctx, store.EntityRelation{
		FromEntityID: "dir-old", ToMediaID: media.ID, Name: "directed-by", Writer: "scraper:demo/lookup",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertHydratedEntityRelation(ctx, store.EntityRelation{
		FromEntityID: "dir-user", ToMediaID: media.ID, Name: "directed-by", Writer: store.LocalRelationWriter,
	}); err != nil {
		t.Fatal(err)
	}

	// Seed a user-added tag (must be preserved).
	userTag, err := st.CreateTag(ctx, "favorite-keep", "", now)
	if err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	if _, err := st.AssignTag(ctx, userTag.ID, store.TagTargetMedia, string(media.ID), filter); err != nil {
		t.Fatal(err)
	}

	custom := &fakeCustomMetadataSource{
		providers: map[string]bool{"wasm-tags": true},
		fetchDoc: identify.ExternalMetadataDocument{
			ExternalID: "tag-1",
			Title:      "Tags Film Resolved",
			Tags:       []string{"Sci-Fi", "Indie", "favorite-keep"},
		},
	}
	svc := identify.NewService(&recordingEngine{}, nil, st)
	svc.SetCustomMetadataSource(custom)
	svc.SetExternalIDStore(st)
	svc.SetEntities(st)

	if _, err := svc.ApplyFixMatchRequestReceipt(ctx, identify.FixMatchRequest{
		RequestID:   "req-tags-links-1",
		MediaID:     media.ID,
		PluginID:    "wasm-tags",
		ScraperID:   identify.DefaultCustomMetadataScraperID,
		CandidateID: "bfscheme:tmdb:tag-1",
		Filter:      filter,
	}); err != nil {
		t.Fatalf("ApplyFixMatchRequestReceipt: %v", err)
	}

	rels, err := st.EntitiesForMedia(ctx, media.ID, "", filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(rels) != 1 || rels[0].Entity.ID != "dir-user" {
		t.Fatalf("EntitiesForMedia = %+v, want only dir-user (dir-old pruned)", rels)
	}

	assigned, err := st.TagAssignments(ctx, store.TagTargetMedia, string(media.ID), filter)
	if err != nil {
		t.Fatal(err)
	}
	gotTags := make([]string, len(assigned.Tags))
	for i, tg := range assigned.Tags {
		gotTags[i] = tg.Name
	}
	for _, want := range []string{"favorite-keep", "Sci-Fi", "Indie"} {
		if !slices.Contains(gotTags, want) {
			t.Fatalf("TagAssignments = %v, missing %q", gotTags, want)
		}
	}
	custom.fetchDoc.Tags = []string{"indie", "new-provider-tag"}
	if err := svc.Refresh(ctx, media.ID); err != nil {
		t.Fatal(err)
	}
	assigned, err = st.TagAssignments(ctx, store.TagTargetMedia, string(media.ID), filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(assigned.Tags) != 3 {
		t.Fatalf("replacement assignments = %+v", assigned.Tags)
	}
	var retained store.TagID
	for _, tag := range assigned.Tags {
		if tag.Name == "Indie" {
			retained = tag.ID
		}
		if tag.Name == "Sci-Fi" {
			t.Fatal("stale provider assignment survived refresh")
		}
	}
	if retained == "" {
		t.Fatal("case-insensitive match failed")
	}
	// A manual re-assignment of the same tag is a new link.
	if _, err := st.UnassignTag(ctx, retained, store.TagTargetMedia, string(media.ID), filter); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AssignTag(ctx, retained, store.TagTargetMedia, string(media.ID), filter); err != nil {
		t.Fatal(err)
	}
	custom.fetchDoc.Tags = nil
	if err := svc.Refresh(ctx, media.ID); err != nil {
		t.Fatal(err)
	}
	assigned, err = st.TagAssignments(ctx, store.TagTargetMedia, string(media.ID), filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(assigned.Tags) != 2 {
		t.Fatalf("expected only user assignments, got %+v", assigned.Tags)
	}
	for _, tag := range assigned.Tags {
		if tag.ID != userTag.ID && tag.ID != retained {
			t.Fatalf("unwanted tag: %+v", tag)
		}
	}

}

type failingPruneEntityStore struct {
	*store.Store
	failsRemaining int
}

func (f *failingPruneEntityStore) PruneWrittenMediaRelations(ctx context.Context, mediaID store.MediaID, writerPrefix string, keep []store.MediaRelationLink, preserve []store.WrittenRelation) error {
	if f.failsRemaining > 0 {
		f.failsRemaining--
		return errors.New("injected prune failure")
	}
	return f.Store.PruneWrittenMediaRelations(ctx, mediaID, writerPrefix, keep, preserve)
}

func TestCustomMetadataFixMatchReplayRetriesPruneWithoutReapplyingTags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Replay Lib", false, "wasm-tags", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Class: store.MediaClassVideo, Path: "/lib/replay.mkv", Title: "Replay Film",
		ContentFingerprint: "fp-replay-tags", SizeBytes: 256, Container: "mkv", Codec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(ctx, store.Entity{ID: "dir-stale", LibraryID: lib.ID, Kind: "person", Title: "Stale Director"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertHydratedEntityRelation(ctx, store.EntityRelation{
		FromEntityID: "dir-stale", ToMediaID: media.ID, Name: "directed-by", Writer: "scraper:demo/lookup",
	}); err != nil {
		t.Fatal(err)
	}
	custom := &fakeCustomMetadataSource{
		providers: map[string]bool{"wasm-tags": true},
		fetchDoc: identify.ExternalMetadataDocument{
			ExternalID: "replay-1",
			Title:      "Replay Film Resolved",
			Tags:       []string{"Neo-Noir"},
		},
	}
	svc := identify.NewService(&recordingEngine{}, nil, st)
	svc.SetCustomMetadataSource(custom)
	svc.SetExternalIDStore(st)
	svc.SetEntities(&failingPruneEntityStore{Store: st, failsRemaining: 1})

	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	req := identify.FixMatchRequest{
		RequestID:   "req-custom-replay-1",
		MediaID:     media.ID,
		PluginID:    "wasm-tags",
		ScraperID:   identify.DefaultCustomMetadataScraperID,
		CandidateID: "bfscheme:tmdb:replay-1",
		Filter:      filter,
	}
	if _, err := svc.ApplyFixMatchRequestReceipt(ctx, req); err == nil {
		t.Fatal("expected first ApplyFixMatchRequestReceipt to fail on prune")
	}
	// The tags committed before the prune failed. A replay must honor a subsequent user removal.
	before, err := st.TagAssignments(ctx, store.TagTargetMedia, string(media.ID), filter)
	if err != nil || len(before.Tags) != 1 || before.Tags[0].Name != "Neo-Noir" {
		t.Fatalf("committed tags = %+v, %v", before, err)
	}
	if _, err := st.UnassignTag(ctx, before.Tags[0].ID, store.TagTargetMedia, string(media.ID), filter); err != nil {
		t.Fatal(err)
	}
	delete(custom.providers, "wasm-tags")
	svc.SetCustomMetadataSource(nil)
	custom.fetchDoc.Tags = nil
	custom.fetchErr = errors.New("provider unavailable during replay")
	receipt, err := svc.ApplyFixMatchRequestReceipt(ctx, req)
	if err != nil {
		t.Fatalf("replay ApplyFixMatchRequestReceipt: %v", err)
	}
	if !receipt.Replayed {
		t.Fatal("expected second ApplyFixMatchRequestReceipt to report Replayed=true")
	}
	rels, err := st.EntitiesForMedia(ctx, media.ID, "", filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(rels) != 0 {
		t.Fatalf("EntitiesForMedia = %+v, want dir-stale pruned on replay", rels)
	}
	assigned, err := st.TagAssignments(ctx, store.TagTargetMedia, string(media.ID), filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(assigned.Tags) != 0 {
		t.Fatalf("TagAssignments = %+v, want user removal preserved on replay", assigned.Tags)
	}
}
