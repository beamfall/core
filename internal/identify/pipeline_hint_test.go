package identify_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	sdk "github.com/beamfall/plugin-sdk"
)

type parsedHintSource struct{ fakeTitles }

func (*parsedHintSource) ParsedMedia(context.Context, store.MediaID, string) (identify.ParsedMedia, bool, error) {
	return hintedParse("603"), true, nil
}

func TestResolvedProviderHintUsesNativeID(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.RequestURI() {
		case "/find?external=603":
			fmt.Fprint(w, `{"items":[{"key":"native"}]}`)
		case "/movie/native":
			fmt.Fprint(w, `{"title":"Resolved"}`)
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	for _, tc := range []struct {
		name                       string
		policy                     sdk.IdentificationPolicy
		pinned, auth, manual, want bool
	}{
		{name: "explicit", policy: sdk.IdentificationPolicyAuto, want: true},
		{name: "manual", manual: true, want: true},
		{name: "no scorer"},
		{name: "queue", policy: sdk.IdentificationPolicyQueue},
		{name: "pinned", policy: sdk.IdentificationPolicyAuto, pinned: true},
		{name: "missing credential", policy: sdk.IdentificationPolicyAuto, auth: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests.Store(0)
			spec := autoScraper()
			spec.Kind, spec.Endpoint = "http-json", server.URL
			spec.LookupByIDTemplate = map[string]string{"tmdb": "/find?external={id}"}
			spec.LookupByIDRecordIDPaths = map[string]string{"tmdb": "items.0.key"}
			spec.OptionalAuth, spec.AuthRef = tc.auth, ""
			if tc.auth {
				spec.AuthRef = "credential"
			}
			bundles := demoBundles(spec)
			bundle := bundles["demo"]
			bundle.IdentificationPolicy = tc.policy
			bundles["demo"] = bundle
			st := &fakeStore{provenance: &fakeProvenanceStore{}}
			s := identify.NewService(scrape.New(scrape.WithInsecureLoopback()), bundles, st)
			s.SetAutoStores(&fakeQueue{}, fakePins{pinned: tc.pinned, found: tc.pinned})
			s.SetMediaTitles(&parsedHintSource{})
			if tc.manual {
				got, err := s.Search(t.Context(), "demo", spec.ID, "", "item")
				if err != nil || len(got) != 1 || got[0].ID != "native" || st.calls != 0 {
					t.Fatalf("manual lookup %+v %v writes=%d", got, err, st.calls)
				}
			} else {
				got, err := s.AutoIdentify(t.Context(), "item", "demo", "fp", hintedParse("603"))
				if err != nil || got.Applied != tc.want || (tc.want && st.provenance.byMedia["item"].candidateID != "native") {
					t.Fatalf("auto lookup %+v %v provenance=%+v", got, err, st.provenance)
				}
			}
			if (tc.want && requests.Load() != 2) || (!tc.want && requests.Load() != 0) {
				t.Fatalf("provider requests %d", requests.Load())
			}
		})
	}
}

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
	return scrape.Result{}, scrape.NewStatusError("demo", http.StatusNotFound)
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

// A parser-carried tmdb ID identifies without search or an operator pin
// and reports hint:filename (CORE-0360).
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
	if len(pins.set) != 0 {
		t.Fatalf("pinned %v, want provider-ID hint not to set operator match_pinned", pins.set)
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
