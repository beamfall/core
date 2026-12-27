package identify_test

import (
	"context"
	"errors"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	sdk "github.com/beamfall/plugin-sdk"
)

// hintEngine resolves lookups from a fixed record set (any other ID is the
// provider's 404) and counts searches, so a test can prove a hint skipped them.
type hintEngine struct {
	records  map[string]scrape.Result
	search   []scrape.Result
	searches int
	lookups  []string
	// recordIDs maps an external ID to the resolving scraper's record ID.
	recordIDs map[string]string
	resolved  []string
}

func (e *hintEngine) Search(context.Context, plugin.ScraperSpec, string, ...scrape.Variables) ([]scrape.Result, error) {
	e.searches++
	return e.search, nil
}

func (e *hintEngine) Lookup(_ context.Context, _ plugin.ScraperSpec, id string, _ ...scrape.Variables) (scrape.Result, error) {
	e.lookups = append(e.lookups, id)
	if result, ok := e.records[id]; ok {
		return result, nil
	}
	return scrape.Result{}, errors.New("scrape: document request returned 404")
}

func (e *hintEngine) ResolveID(_ context.Context, spec plugin.ScraperSpec, provider, id string, _ ...scrape.Variables) (string, error) {
	if spec.LookupByIDTemplate[provider] == spec.LookupTemplate {
		return id, nil
	}
	e.resolved = append(e.resolved, spec.ID+" "+provider+" "+id)
	if recordID := e.recordIDs[id]; recordID != "" {
		return recordID, nil
	}
	return "", errors.New("scrape: resolved to no record")
}

// recordingPins is a MatchPinStore that also records pin writes.
type recordingPins struct {
	pinned bool
	set    []string
}

func (p *recordingPins) MatchPinned(context.Context, string) (bool, bool, error) {
	return p.pinned, p.pinned, nil
}

func (p *recordingPins) SetMatchPinned(_ context.Context, fingerprint string, pinned bool) (bool, error) {
	if pinned {
		p.set = append(p.set, fingerprint)
	}
	return true, nil
}

// hintScraper is autoScraper with its own record ID declared as the "tmdb"
// id lookup, as filmtv's tmdb-movie declares it.
func hintScraper() plugin.ScraperSpec {
	spec := autoScraper()
	spec.LookupByIDTemplate = map[string]string{"tmdb": spec.LookupTemplate}
	return spec
}

func newHintService(engine *hintEngine, queue *fakeQueue, pins *recordingPins) (*identify.Service, *fakeStore) {
	st := &fakeStore{}
	service := identify.NewService(engine, demoBundles(hintScraper()), st)
	service.RegisterScorer("demo", titleScorer{}, 0.75)
	service.SetAutoStores(queue, pins)
	return service, st
}

func hintedParse(id string) identify.ParsedMedia {
	return identify.ParsedMedia{
		Title: "The Matrix", Class: "movie", Year: 1999,
		ProviderIDs: map[string]string{"tmdb": id}, HintSource: sdk.ParseHintSourceFilename,
	}
}

// A parser-carried tmdb ID identifies by lookup with no search, pins the
// match and reports hint:filename (CORE-0360).
func TestAutoIdentifyProviderHintSkipsSearch(t *testing.T) {
	t.Parallel()
	engine := &hintEngine{records: map[string]scrape.Result{"603": {Fields: map[string]any{"title": "The Matrix", "year": "1999"}}}}
	queue := &fakeQueue{}
	pins := &recordingPins{}
	service, st := newHintService(engine, queue, pins)

	outcome, err := service.AutoIdentify(context.Background(), "media-matrix", "demo", "sha256:matrix", hintedParse("603"))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Applied || outcome.MatchSource != "hint:filename" {
		t.Fatalf("outcome = %#v, want Applied from hint:filename", outcome)
	}
	if engine.searches != 0 {
		t.Fatalf("searched %d times, want 0", engine.searches)
	}
	if len(engine.lookups) != 1 || engine.lookups[0] != "603" || st.calls != 1 {
		t.Fatalf("lookups = %v, writes = %d; want one lookup of 603 and one write", engine.lookups, st.calls)
	}
	if len(pins.set) != 1 || pins.set[0] != "sha256:matrix" {
		t.Fatalf("pinned %v, want the file's fingerprint", pins.set)
	}
	if len(queue.queued) != 0 || len(queue.cleared) != 1 {
		t.Fatalf("queue = %#v, want no row and the stale row cleared", queue)
	}
}

// A hint whose lookup 404s falls back to search, and the search outcome alone
// decides the queue: a matching candidate applies, nothing is queued for the
// hint and nothing is pinned.
func TestAutoIdentifyBadProviderHintFallsBackToSearch(t *testing.T) {
	t.Parallel()
	engine := &hintEngine{
		records: map[string]scrape.Result{"10": {Fields: map[string]any{"title": "The Matrix", "year": "1999"}}},
		search:  []scrape.Result{{ID: "10", Fields: map[string]any{"title": "The Matrix", "year": "1999"}}},
	}
	queue := &fakeQueue{}
	pins := &recordingPins{}
	service, _ := newHintService(engine, queue, pins)

	outcome, err := service.AutoIdentify(context.Background(), "media-matrix", "demo", "sha256:matrix", hintedParse("999999"))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Applied || outcome.MatchSource != identify.MatchSourceSearch {
		t.Fatalf("outcome = %#v, want Applied by search", outcome)
	}
	if engine.searches != 1 {
		t.Fatalf("searched %d times, want 1", engine.searches)
	}
	if len(queue.queued) != 0 || len(pins.set) != 0 {
		t.Fatalf("bad hint queued %#v / pinned %v", queue.queued, pins.set)
	}
}

// An operator pin beats a conflicting hint: nothing is looked up or written.
func TestAutoIdentifyOperatorPinBeatsProviderHint(t *testing.T) {
	t.Parallel()
	engine := &hintEngine{records: map[string]scrape.Result{"603": {Fields: map[string]any{"title": "The Matrix"}}}}
	queue := &fakeQueue{}
	service, st := newHintService(engine, queue, &recordingPins{pinned: true})

	outcome, err := service.AutoIdentify(context.Background(), "media-matrix", "demo", "sha256:matrix", hintedParse("603"))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Skipped || outcome.SkipReason != identify.SkipPinned {
		t.Fatalf("outcome = %#v, want Skipped pinned", outcome)
	}
	if len(engine.lookups) != 0 || st.calls != 0 || len(queue.queued) != 0 {
		t.Fatalf("pinned item looked up %v, wrote %d, queued %#v", engine.lookups, st.calls, queue.queued)
	}
}

// A provider the scraper cannot resolve as its own record ID is not a hint
// for it: the search runs as before.
func TestAutoIdentifyForeignProviderHintSearches(t *testing.T) {
	t.Parallel()
	engine := &hintEngine{
		records: map[string]scrape.Result{"10": {Fields: map[string]any{"title": "The Matrix"}}},
		search:  []scrape.Result{{ID: "10", Fields: map[string]any{"title": "The Matrix"}}},
	}
	service, _ := newHintService(engine, &fakeQueue{}, &recordingPins{})
	parsed := hintedParse("603")
	parsed.ProviderIDs = map[string]string{"imdb": "tt0133093"}

	outcome, err := service.AutoIdentify(context.Background(), "media-matrix", "demo", "sha256:matrix", parsed)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Applied || outcome.MatchSource != identify.MatchSourceSearch || engine.searches != 1 {
		t.Fatalf("outcome = %#v after %d searches, want a search match", outcome, engine.searches)
	}
}

// scraperBundles is demoBundles with several scrapers.
func scraperBundles(specs ...plugin.ScraperSpec) fakeBundles {
	bundles := demoBundles(specs[0])
	bundle := bundles["demo"]
	bundle.Scrapers = specs
	bundles["demo"] = bundle
	return bundles
}

// resolverBundle is hintScraper beside a second scraper of the same class whose
// "imdb" id lookup only names its record, and an artwork-only scraper that
// declares the same provider (CORE-5110).
func resolverBundle() fakeBundles {
	resolver := autoScraper()
	resolver.ID = "resolver"
	resolver.LookupTemplate = "/record/{id}"
	resolver.LookupByIDTemplate = map[string]string{"tvdb": resolver.LookupTemplate, "imdb": "/find/{id}"}
	resolver.LookupByIDRecordIDPaths = map[string]string{"imdb": "data.0.id"}
	artwork := plugin.ScraperSpec{
		ID: "artwork", Kind: "http-json", LookupTemplate: "/art/{id}",
		LookupByIDTemplate: map[string]string{"imdb": "/art/{id}"},
		ImpliedMediaFields: resolver.ImpliedMediaFields,
	}
	return scraperBundles(hintScraper(), artwork, resolver)
}

// An ID the searched scraper cannot resolve goes to any scraper of the class
// that declares its provider, and applies through it under its own record ID,
// which later refreshes look up again.
func TestAutoIdentifyProviderHintResolvesThroughDeclaringScraper(t *testing.T) {
	t.Parallel()
	engine := &hintEngine{
		records:   map[string]scrape.Result{"77": {Fields: map[string]any{"title": "The Matrix"}}},
		recordIDs: map[string]string{"tt0133093": "77"},
	}
	provenance := &fakeProvenanceStore{}
	st := &fakeStore{provenance: provenance}
	pins := &recordingPins{}
	service := identify.NewService(engine, resolverBundle(), st)
	service.RegisterScorer("demo", titleScorer{}, 0.75)
	service.SetAutoStores(&fakeQueue{}, pins)
	parsed := hintedParse("")
	parsed.ProviderIDs = map[string]string{"imdb": "tt0133093"}

	outcome, err := service.AutoIdentify(context.Background(), "media-matrix", "demo", "sha256:matrix", parsed)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Applied || outcome.ScraperID != "resolver" || outcome.MatchSource != "hint:filename" || engine.searches != 0 {
		t.Fatalf("outcome = %#v after %d searches, want the resolver's record applied", outcome, engine.searches)
	}
	if len(engine.lookups) != 1 || engine.lookups[0] != "77" || len(pins.set) != 1 {
		t.Fatalf("lookups = %v, pins = %v; want the record ID 77 looked up and the match pinned", engine.lookups, pins.set)
	}
	if got := provenance.byMedia["media-matrix"]; got.scraperID != "resolver" || got.candidateID != "77" {
		t.Fatalf("provenance = %+v, want the resolver's own record ID", got)
	}
}

// An NFO beside an item numbered in a sequence names that item, so its ID is
// not looked up as another scraper's container record.
func TestAutoIdentifyItemNFOHintStaysWithSearchedScraper(t *testing.T) {
	t.Parallel()
	engine := &hintEngine{records: map[string]scrape.Result{"9001": {Fields: map[string]any{"title": "Unrelated"}}}}
	service := identify.NewService(engine, resolverBundle(), &fakeStore{})
	service.RegisterScorer("demo", titleScorer{}, 0.75)
	service.SetAutoStores(&fakeQueue{}, &recordingPins{})
	parsed := hintedParse("")
	parsed.ProviderIDs = map[string]string{"tvdb": "9001"}
	parsed.HintSource = sdk.ParseHintSourceNFO
	parsed.Sequence, parsed.Index = "1", 2

	outcome, err := service.AutoIdentify(context.Background(), "media-item", "demo", "sha256:item", parsed)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Applied || engine.searches != 1 || len(engine.lookups) != 0 {
		t.Fatalf("outcome = %#v after lookups %v, want the search to decide", outcome, engine.lookups)
	}
}

// A search scraper that looks up each item's own detail is not displaced by one
// that knows only containers, whether or not the item is numbered: the ID may be
// the item's own, and the item would lose its detail.
func TestAutoIdentifyHintKeepsPerItemScraper(t *testing.T) {
	t.Parallel()
	for _, source := range []sdk.ParseHintSource{sdk.ParseHintSourceNFO, sdk.ParseHintSourceFilename} {
		engine := &hintEngine{records: map[string]scrape.Result{"9001": {Fields: map[string]any{"title": "Unrelated"}}}}
		bundles := resolverBundle()
		bundles["demo"].Scrapers[0].ItemLookupTemplate = "/record/{id}/{sequence}/{index}"
		pins := &recordingPins{}
		service := identify.NewService(engine, bundles, &fakeStore{})
		service.RegisterScorer("demo", titleScorer{}, 0.75)
		service.SetAutoStores(&fakeQueue{}, pins)
		parsed := hintedParse("")
		parsed.ProviderIDs = map[string]string{"tvdb": "9001"}
		parsed.HintSource = source

		outcome, err := service.AutoIdentify(context.Background(), "media-item", "demo", "sha256:item", parsed)
		if err != nil {
			t.Fatal(err)
		}
		if outcome.Applied || engine.searches != 1 || len(engine.lookups) != 0 || len(pins.set) != 0 {
			t.Fatalf("%s: outcome = %#v after lookups %v, pins %v; want the search to decide", source, outcome, engine.lookups, pins.set)
		}
	}
}

type fixedProviderIDs []identify.ProviderIDHints

func (f fixedProviderIDs) MediaProviderIDs(context.Context, store.MediaID, string, identify.ParsedMedia) ([]identify.ProviderIDHints, error) {
	return f, nil
}

// The ProviderIDSource's hints are tried in order ahead of the parser's, and
// one that resolves to nothing gives way to the next.
func TestAutoIdentifyProviderIDSourceBeforeParser(t *testing.T) {
	t.Parallel()
	engine := &hintEngine{records: map[string]scrape.Result{
		"20": {Fields: map[string]any{"title": "From the tag"}},
		"30": {Fields: map[string]any{"title": "From the name"}},
	}}
	service, _ := newHintService(engine, &fakeQueue{}, &recordingPins{})
	service.SetProviderIDSource(fixedProviderIDs{
		{Source: "sidecar", IDs: map[string]string{"tmdb": "10"}},
		{Source: "tag", IDs: map[string]string{"tmdb": "20"}},
	})
	outcome, err := service.AutoIdentify(context.Background(), "media-matrix", "demo", "sha256:matrix", hintedParse("30"))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Applied || outcome.MatchSource != "hint:tag" || len(engine.lookups) != 2 {
		t.Fatalf("outcome = %#v after lookups %v, want the stale sidecar ID then the tag", outcome, engine.lookups)
	}
}

// A bundle none of whose scrapers implies a class has one searchable scraper
// for every class: its first (CORE-5110). One scraper that implies a class
// keeps the rest from serving another class.
func TestAutoIdentifyClasslessBundleSearchesFirstScraper(t *testing.T) {
	t.Parallel()
	first, second := autoScraper(), autoScraper()
	first.ImpliedMediaFields, second.ImpliedMediaFields = nil, nil
	second.ID = "second"
	for name, tc := range map[string]struct {
		bundles fakeBundles
		scraper string
	}{
		"no class implied":       {scraperBundles(first, second), first.ID},
		"another class declared": {scraperBundles(first, hintScraper()), ""},
	} {
		service := identify.NewService(&hintEngine{}, tc.bundles, &fakeStore{})
		service.RegisterScorer("demo", titleScorer{}, 0.75)
		service.SetAutoStores(&fakeQueue{}, &recordingPins{})
		outcome, err := service.AutoIdentify(context.Background(), "media-x", "demo", "", identify.ParsedMedia{Title: "Tale", Class: "tale"})
		if err != nil || outcome.ScraperID != tc.scraper {
			t.Errorf("%s: outcome = %#v, %v; want scraper %q", name, outcome, err, tc.scraper)
		}
	}
}
