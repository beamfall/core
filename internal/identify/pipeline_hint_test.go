package identify_test

import (
	"context"
	"errors"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	sdk "github.com/beamfall/plugin-sdk"
)

// hintEngine resolves lookups from a fixed record set (any other ID is the
// provider's 404) and counts searches, so a test can prove a hint skipped them.
type hintEngine struct {
	records  map[string]scrape.Result
	search   []scrape.Result
	searches int
	lookups  []string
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
