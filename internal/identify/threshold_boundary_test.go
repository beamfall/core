package identify_test

import (
	"context"
	"math"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/scrape"
)

// GCR-003-C: the auto-apply threshold boundary and the below-threshold →
// Unmatched fallback, end to end through AutoIdentify. At or above the
// plugin's threshold the best candidate applies; anything else (just below,
// a NaN score, a NaN threshold, no candidate at all) parks the file in the
// Unmatched queue and applies nothing. NaN fails closed on both sides: a NaN
// score is 0 and a NaN threshold is 1.
func TestAutoIdentifyThresholdBoundary(t *testing.T) {
	t.Parallel()
	const threshold = 0.75
	cases := []struct {
		name      string
		threshold float64
		results   []scrape.Result
		scores    map[string]float64
		applied   bool
		guess     string // candidate the queued row carries; "" = none
	}{
		{name: "at threshold applies", threshold: threshold, results: oneResult("10"), scores: map[string]float64{"10": threshold}, applied: true},
		{name: "above threshold applies", threshold: threshold, results: oneResult("10"), scores: map[string]float64{"10": 0.9}, applied: true},
		{name: "just below threshold queues", threshold: threshold, results: oneResult("10"), scores: map[string]float64{"10": math.Nextafter(threshold, 0)}, guess: "10"},
		{name: "NaN score queues", threshold: threshold, results: oneResult("10"), scores: map[string]float64{"10": math.NaN()}, guess: "10"},
		{name: "NaN threshold queues a near-perfect score", threshold: math.NaN(), results: oneResult("10"), scores: map[string]float64{"10": 0.99}, guess: "10"},
		{name: "score above one is clamped and applies", threshold: threshold, results: oneResult("10"), scores: map[string]float64{"10": 7}, applied: true},
		{name: "negative score queues", threshold: threshold, results: oneResult("10"), scores: map[string]float64{"10": -1}, guess: "10"},
		{name: "threshold above one clamps to one", threshold: 2, results: oneResult("10"), scores: map[string]float64{"10": 0.99}, guess: "10"},
		{name: "no candidates queues without a guess", threshold: threshold},
		{name: "best of several below threshold queues the best guess", threshold: threshold, results: append(oneResult("10"), oneResult("11")...), scores: map[string]float64{"10": 0.4, "11": 0.7}, guess: "11"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			engine := &fakeEngine{
				searchResults: tc.results,
				lookupResult:  scrape.Result{Fields: map[string]any{"title": "Blue Harvest"}},
			}
			queue := &fakeQueue{}
			service := identify.NewService(engine, demoBundles(autoScraper()), &fakeStore{})
			service.RegisterScorer("demo", scoreByIDScorer(tc.scores), tc.threshold)
			service.SetAutoStores(queue, fakePins{})

			outcome, err := service.AutoIdentify(context.Background(), "media-boundary", "demo", "sha256:boundary",
				identify.ParsedMedia{Title: "Blue Harvest", Class: "movie"})
			if err != nil {
				t.Fatal(err)
			}
			if outcome.Skipped {
				t.Fatalf("outcome = %#v, want Applied or Queued", outcome)
			}
			if tc.applied {
				if !outcome.Applied || outcome.Queued || engine.lookedUpID != "10" || len(queue.queued) != 0 {
					t.Fatalf("outcome = %#v, lookedUp %q, queued %#v; want 10 applied, nothing queued", outcome, engine.lookedUpID, queue.queued)
				}
				return
			}
			if outcome.Applied || !outcome.Queued || outcome.Decision.AutoApply {
				t.Fatalf("outcome = %#v, want Queued without AutoApply", outcome)
			}
			if engine.lookedUpID != "" {
				t.Fatalf("queued item was applied (looked up %q)", engine.lookedUpID)
			}
			if len(queue.queued) != 1 {
				t.Fatalf("len(queued) = %d, want 1", len(queue.queued))
			}
			row := queue.queued[0]
			if row.MediaID != "media-boundary" || row.PluginID != "demo" || row.ScraperID != "tmdb-movie" {
				t.Fatalf("queued row = %#v", row)
			}
			if row.CandidateID != tc.guess {
				t.Fatalf("queued row guess = %q, want %q", row.CandidateID, tc.guess)
			}
			if math.IsNaN(row.Confidence) || math.IsNaN(row.Threshold) || row.Confidence < 0 || row.Confidence > 1 || row.Threshold < 0 || row.Threshold > 1 {
				t.Fatalf("queued row carries an unclamped score: confidence %v threshold %v", row.Confidence, row.Threshold)
			}
			if tc.guess == "" {
				if row.Confidence != 0 || row.CandidateTitle != "" {
					t.Fatalf("no-candidate row carries a guess: %#v", row)
				}
				return
			}
			if row.Confidence >= row.Threshold {
				t.Fatalf("queued row confidence %v >= threshold %v", row.Confidence, row.Threshold)
			}
		})
	}
}

func oneResult(id string) []scrape.Result {
	return []scrape.Result{{ID: id, Fields: map[string]any{"title": "Blue Harvest " + id}}}
}
