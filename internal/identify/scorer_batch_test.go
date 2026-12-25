package identify_test

import (
	"context"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type batchStubScorer struct {
	scores     []float64
	plainCalls int
	batchCalls int
	lastLibID  store.LibraryID
	lastCount  int
}

func (b *batchStubScorer) Score(identify.Candidate, identify.ParsedMedia) float64 {
	b.plainCalls++
	return 0.5
}

func (b *batchStubScorer) ScoreBatch(_ context.Context, libraryID store.LibraryID, candidates []identify.Candidate, _ identify.ParsedMedia) []float64 {
	b.batchCalls++
	b.lastLibID = libraryID
	b.lastCount = len(candidates)
	return b.scores
}

type contextualStubScorer struct {
	score     float64
	ctxCalls  int
	lastLibID store.LibraryID
}

func (c *contextualStubScorer) Score(identify.Candidate, identify.ParsedMedia) float64 {
	return 0.1
}

func (c *contextualStubScorer) ScoreWithLibrary(_ context.Context, libraryID store.LibraryID, _ identify.Candidate, _ identify.ParsedMedia) float64 {
	c.ctxCalls++
	c.lastLibID = libraryID
	return c.score
}

func TestDynamicScorerHotReloadAndContextualFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc := identify.NewService(nil, nil, nil)

	active := &contextualStubScorer{score: 0.4}
	threshold := 0.7
	svc.SetDynamicScorerLookup(func(pluginID string) (identify.MatchScorer, float64, bool) {
		if pluginID == "dyn-plugin" && active != nil {
			return active, threshold, true
		}
		return nil, 0, false
	})

	dec := svc.ScoreMatchWithLibrary(ctx, store.LibraryID("lib-1"), "dyn-plugin", identify.Candidate{ID: "1"}, identify.ParsedMedia{Title: "A"})
	if !dec.Scored || dec.AutoApply || dec.Score != 0.4 || active.ctxCalls != 1 || active.lastLibID != "lib-1" {
		t.Fatalf("initial dynamic score = %+v calls=%d lib=%q", dec, active.ctxCalls, active.lastLibID)
	}

	// Simulate hot reload swapping scorer and threshold without restart.
	active = &contextualStubScorer{score: 0.91}
	threshold = 0.8
	dec = svc.ScoreMatchWithLibrary(ctx, store.LibraryID("lib-2"), "dyn-plugin", identify.Candidate{ID: "1"}, identify.ParsedMedia{Title: "A"})
	if !dec.Scored || !dec.AutoApply || dec.Score != 0.91 || active.ctxCalls != 1 || active.lastLibID != "lib-2" {
		t.Fatalf("reloaded dynamic score = %+v calls=%d lib=%q", dec, active.ctxCalls, active.lastLibID)
	}

	// Unloading clears dynamic resolution immediately.
	active = nil
	dec = svc.ScoreMatchWithLibrary(ctx, store.LibraryID("lib-2"), "dyn-plugin", identify.Candidate{ID: "1"}, identify.ParsedMedia{Title: "A"})
	if dec.Scored || dec.AutoApply {
		t.Fatalf("unloaded dynamic scorer should not score: %+v", dec)
	}
}

func TestBatchScorerMismatchedLengthFallsBackCleanly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Batch Lib", false, "batch-plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Class: store.MediaClassVideo, Path: "/lib/batch.mkv", Title: "Batch",
		ContentFingerprint: "fp-batch", SizeBytes: 128, Container: "mkv", Codec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}
	custom := &fakeCustomMetadataSource{
		providers: map[string]bool{"batch-plugin": true},
		searchFn: func(int) ([]identify.ExternalMetadataCandidate, error) {
			return []identify.ExternalMetadataCandidate{
				{ExternalID: "a", Title: "One"},
				{ExternalID: "b", Title: "Two"},
			}, nil
		},
	}
	scorer := &batchStubScorer{scores: []float64{0.9}} // wrong length (1 != 2)
	svc := identify.NewService(&recordingEngine{}, staticBundles{
		"batch-plugin": {ID: plugin.ID("batch-plugin")},
	}, st)
	svc.SetCustomMetadataSource(custom)
	svc.SetAutoStores(st, st)
	svc.RegisterScorer("batch-plugin", scorer, 0.8)

	outcome, err := svc.AutoIdentify(ctx, media.ID, "batch-plugin", "fp-batch", identify.ParsedMedia{Class: "video", Title: "Batch"})
	if err != nil {
		t.Fatalf("AutoIdentify: %v", err)
	}
	if !outcome.Queued || outcome.Applied {
		t.Fatalf("expected queued after fallback tie, got %+v", outcome)
	}
	if scorer.batchCalls != 1 || scorer.plainCalls != 2 {
		t.Fatalf("expected 1 batch call + 2 fallback plain calls, got batch=%d plain=%d", scorer.batchCalls, scorer.plainCalls)
	}
}
