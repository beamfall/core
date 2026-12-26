package graph

import (
	"context"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/store"
)

type stubMediaParsedSource struct {
	parsed identify.ParsedMedia
	ok     bool
}

func (s stubMediaParsedSource) ParsedMediaTitle(context.Context, store.MediaID, string) (string, error) {
	return "", nil
}

func (s stubMediaParsedSource) ParsedMedia(context.Context, store.MediaID, string) (identify.ParsedMedia, bool, error) {
	return s.parsed, s.ok, nil
}

func TestTiedAtTopUsesAmbiguityMargin(t *testing.T) {
	candidates := []identify.Candidate{{ID: "a"}, {ID: "b"}}
	decisions := []identify.MatchDecision{
		{Score: 0.95, Threshold: 0.75, Scored: true},
		{Score: 0.92, Threshold: 0.75, Scored: true},
	}
	order := []int{0, 1}
	if !tiedAtTop(decisions, order, candidates, identify.DefaultAmbiguityMargin) {
		t.Fatal("expected 0.95 vs 0.92 to be ambiguous under 0.05 margin")
	}
	if tiedAtTop(decisions, order, candidates, 0.01) {
		t.Fatal("expected 0.95 vs 0.92 not to be ambiguous under 0.01 margin")
	}
}

func TestRemediationReportsRealOutcomeCounts(t *testing.T) {
	st, handler, libraryID := setupHealthIdentifyStore(t)
	m1 := importScrapeFailure(t, st, string(libraryID), "blue harvest", "sha256:rem1", "aaaa000000000081")
	m2 := importScrapeFailure(t, st, string(libraryID), "other title", "sha256:rem2", "aaaa000000000082")

	// Wire a MediaParsedSource that supplies a plugin class ("video" matches
	// setupHealthIdentifyStore's scraper ImpliedMediaFields["media.class"]).
	handler.identify.SetMediaTitles(stubMediaParsedSource{
		parsed: identify.ParsedMedia{Title: "blue harvest", Class: "video"},
		ok:     true,
	})
	openAdmin(t, handler)

	rescrapeSel := `{"query":"mutation R($libraryID:String!,$mediaIDs:[String!]!){ bulkRescrapeScrapeFailuresSelected(libraryID:$libraryID,mediaIDs:$mediaIDs){ affected applied queued skipped } }","variables":{"libraryID":"` + string(libraryID) + `","mediaIDs":["` + string(m1) + `","` + string(m2) + `"]}}`
	data, errs := post(t, handler, rescrapeSel, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("errors = %#v", errs)
	}
	var result BulkOpResult
	mustUnmarshal(t, data["bulkRescrapeScrapeFailuresSelected"], &result)
	if result.Queued != 2 || result.Affected != 2 || result.Applied != 0 || result.Skipped != 0 {
		t.Fatalf("result = %+v, want Queued=2 Affected=2", result)
	}
}
