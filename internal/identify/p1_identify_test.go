package identify_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	sdk "github.com/beamfall/plugin-sdk"
)

type errHintEngine struct {
	err      error
	records  map[string]scrape.Result
	searches int
}

func (e *errHintEngine) Search(context.Context, plugin.ScraperSpec, string, ...scrape.Variables) ([]scrape.Result, error) {
	e.searches++
	return nil, nil
}

func (e *errHintEngine) Lookup(_ context.Context, _ plugin.ScraperSpec, id string, _ ...scrape.Variables) (scrape.Result, error) {
	if e.err != nil {
		return scrape.Result{}, e.err
	}
	return e.records[id], nil
}

func TestAutoIdentifyProviderHintPropagatesTransientAndContextErrors(t *testing.T) {
	t.Parallel()

	t.Run("transient 503 does not fall back to search", func(t *testing.T) {
		t.Parallel()
		engine := &errHintEngine{err: scrape.NewStatusError("tmdb", http.StatusServiceUnavailable)}
		queue := &fakeQueue{}
		service := identify.NewService(engine, demoBundles(hintScraper()), &fakeStore{})
		service.RegisterScorer("demo", titleScorer{}, 0.75)
		service.SetAutoStores(queue, fakePins{})

		_, err := service.AutoIdentify(context.Background(), "media-matrix", "demo", "sha256:matrix", hintedParse("603"))
		if !scrape.IsTransient(err) {
			t.Fatalf("err = %v, want transient error", err)
		}
		if engine.searches != 0 || len(queue.queued) != 0 {
			t.Fatalf("searches = %d, queued = %d; want 0", engine.searches, len(queue.queued))
		}
	})

	t.Run("context cancellation does not fall back to search", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		engine := &errHintEngine{err: context.Canceled}
		queue := &fakeQueue{}
		service := identify.NewService(engine, demoBundles(hintScraper()), &fakeStore{})
		service.RegisterScorer("demo", titleScorer{}, 0.75)
		service.SetAutoStores(queue, fakePins{})

		_, err := service.AutoIdentify(ctx, "media-matrix", "demo", "sha256:matrix", hintedParse("603"))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if engine.searches != 0 {
			t.Fatalf("searches = %d, want 0", engine.searches)
		}
	})

	t.Run("410 Gone falls back to search", func(t *testing.T) {
		t.Parallel()
		engine := &errHintEngine{err: scrape.NewStatusError("tmdb", http.StatusGone)}
		queue := &fakeQueue{}
		service := identify.NewService(engine, demoBundles(hintScraper()), &fakeStore{})
		service.RegisterScorer("demo", titleScorer{}, 0.75)
		service.SetAutoStores(queue, fakePins{})

		outcome, err := service.AutoIdentify(context.Background(), "media-matrix", "demo", "sha256:matrix", hintedParse("603"))
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if engine.searches != 1 || !outcome.Queued {
			t.Fatalf("searches = %d, outcome = %#v; want search fallback + queued", engine.searches, outcome)
		}
	})
}

func TestAutoIdentifyNFOYearMismatchDemotesToUnmatched(t *testing.T) {
	t.Parallel()
	engine := &hintEngine{
		records: map[string]scrape.Result{
			"603": {Fields: map[string]any{"title": "The Matrix", "year": "2021"}},
		},
	}
	queue := &fakeQueue{}
	pins := &recordingPins{}
	service, st := newHintService(engine, queue, pins)

	parsed := identify.ParsedMedia{
		Title:       "The Matrix",
		Class:       "movie",
		Year:        1999,
		ProviderIDs: map[string]string{"tmdb": "603"},
		HintSource:  sdk.ParseHintSourceNFO,
	}
	outcome, err := service.AutoIdentify(context.Background(), "media-matrix", "demo", "sha256:matrix", parsed)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Applied || !outcome.Queued {
		t.Fatalf("outcome = %#v, want Queued on NFO year mismatch", outcome)
	}
	if st.calls != 0 || engine.searches != 0 {
		t.Fatalf("writes = %d, searches = %d; want 0", st.calls, engine.searches)
	}
	if len(queue.queued) != 1 || queue.queued[0].CandidateID != "603" {
		t.Fatalf("queued = %#v, want candidate 603", queue.queued)
	}
}

type ctxRecordingScorer struct {
	seenCtx bool
	score   float64
}

func (s *ctxRecordingScorer) Score(identify.Candidate, identify.ParsedMedia) float64 {
	return s.score
}

func (s *ctxRecordingScorer) ScoreContext(ctx context.Context, _ identify.Candidate, _ identify.ParsedMedia) float64 {
	s.seenCtx = ctx.Value(ctxKey{}) == "ok"
	return s.score
}

type ctxKey struct{}

type candidateSourceStub struct {
	scorer identify.MatchScorer
	called bool
}

func (c *candidateSourceStub) ScorerFor(_ context.Context, _ identify.CandidateScoring) identify.MatchScorer {
	c.called = true
	return c.scorer
}

func TestAutoIdentifyPreferEmbeddedUsesScoreCandidateAndRejectsConflicts(t *testing.T) {
	t.Parallel()

	t.Run("routes through scoreCandidate with context", func(t *testing.T) {
		t.Parallel()
		engine := &fakeEngine{
			searchResults: []scrape.Result{
				{ID: "rec-embedded", Fields: map[string]any{"title": "Northern Lights"}},
			},
			lookupResult: scrape.Result{Fields: map[string]any{"title": "Northern Lights"}},
		}
		queue := &fakeQueue{}
		service := identify.NewService(engine, demoBundles(autoScraper()), &fakeStore{})
		cs := &ctxRecordingScorer{score: 0.9}
		src := &candidateSourceStub{scorer: cs}
		service.RegisterScorer("demo", titleScorer{}, 0.75)
		service.SetCandidateScorerSource("demo", src)
		service.SetAutoStores(queue, fakePins{})
		service.BindCandidateIDScheme("demo", "tmdb-movie", "demo-recording")
		service.SetExternalIDStore(fakeExternalIDs{{Scheme: "demo-recording", Value: "rec-embedded"}})

		ctx := context.WithValue(context.Background(), ctxKey{}, "ok")
		outcome, err := service.AutoIdentify(ctx, "media-track", "demo", "sha256:track",
			identify.ParsedMedia{Title: "Northern Lights", Class: "movie"})
		if err != nil {
			t.Fatal(err)
		}
		if !outcome.Applied || !src.called || !cs.seenCtx {
			t.Fatalf("outcome=%#v src.called=%v cs.seenCtx=%v, want all true", outcome, src.called, cs.seenCtx)
		}
	})

	t.Run("conflicting recorded and hinted IDs fail closed", func(t *testing.T) {
		t.Parallel()
		engine := &fakeEngine{
			searchResults: []scrape.Result{
				{ID: "rec-1", Fields: map[string]any{"title": "Northern Lights"}},
				{ID: "rec-2", Fields: map[string]any{"title": "Northern Lights"}},
			},
		}
		queue := &fakeQueue{}
		service := newAutoService(t, engine, 0.75, queue, fakePins{})
		service.BindCandidateIDScheme("demo", "tmdb-movie", "demo-recording")
		service.SetExternalIDStore(fakeExternalIDs{{Scheme: "demo-recording", Value: "rec-1"}})

		outcome, err := service.AutoIdentify(context.Background(), "media-track", "demo", "sha256:track",
			identify.ParsedMedia{
				Title:       "Northern Lights",
				Class:       "movie",
				ProviderIDs: map[string]string{"demo-recording": "rec-2"},
				HintSource:  sdk.ParseHintSourceNFO,
			})
		if err != nil {
			t.Fatal(err)
		}
		if outcome.Applied || !outcome.Queued {
			t.Fatalf("outcome = %#v, want Queued on conflicting IDs", outcome)
		}
	})
}

func TestAutoIdentifyAmbiguityMargin(t *testing.T) {
	t.Parallel()
	// The engine records what it is asked, so each parallel case has its own.
	newEngine := func() *fakeEngine {
		return &fakeEngine{
			searchResults: []scrape.Result{
				{ID: "10", Fields: map[string]any{"title": "Dune"}},
				{ID: "11", Fields: map[string]any{"title": "Dune (1984)"}},
			},
			lookupResult: scrape.Result{Fields: map[string]any{"title": "Dune"}},
		}
	}

	t.Run("default 0.05 margin queues near-tie", func(t *testing.T) {
		t.Parallel()
		queue := &fakeQueue{}
		service := identify.NewService(newEngine(), demoBundles(autoScraper()), &fakeStore{})
		service.RegisterScorer("demo", scoreByIDScorer{"10": 1.0, "11": 0.96}, 0.75)
		service.SetAutoStores(queue, fakePins{})

		outcome, err := service.AutoIdentify(context.Background(), "media-dune", "demo", "sha256:dune",
			identify.ParsedMedia{Title: "Dune", Class: "movie"})
		if err != nil {
			t.Fatal(err)
		}
		if outcome.Applied || !outcome.Queued {
			t.Fatalf("outcome = %#v, want Queued within 0.05 margin", outcome)
		}
	})

	t.Run("configurable margin 0 allows 1.0 vs 0.96", func(t *testing.T) {
		t.Parallel()
		queue := &fakeQueue{}
		service := identify.NewService(newEngine(), demoBundles(autoScraper()), &fakeStore{})
		service.RegisterScorer("demo", scoreByIDScorer{"10": 1.0, "11": 0.96}, 0.75)
		service.SetAmbiguityMargin(0)
		service.SetAutoStores(queue, fakePins{})

		outcome, err := service.AutoIdentify(context.Background(), "media-dune", "demo", "sha256:dune",
			identify.ParsedMedia{Title: "Dune", Class: "movie"})
		if err != nil {
			t.Fatal(err)
		}
		if !outcome.Applied {
			t.Fatalf("outcome = %#v, want Applied when margin is 0", outcome)
		}
	})
}

var _ store.UnmatchedItem
