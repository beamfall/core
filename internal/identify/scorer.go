package identify

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"strconv"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	sdk "github.com/beamfall/plugin-sdk"
)

// ContextMatchScorer is optionally implemented by a MatchScorer that
// honours cancellation and deadlines from the caller's context.
type ContextMatchScorer interface {
	MatchScorer
	ScoreContext(ctx context.Context, candidate Candidate, parsed ParsedMedia) float64
}

// MatchScorer is a first-party compiled plugin hook:
// it scores how confidently one identification Candidate matches a file's parsed
// guess, so identification can auto-apply a high-confidence match and queue a
// low-confidence one. Like FilenameParser it is declared at its consumer
// and is domain-agnostic at this seam — Candidate and ParsedMedia are
// shape-named, and the Film & TV specifics live in the registered impl, keyed by
// plugin ID. The result is the match confidence in [0,1]; the Service clamps
// out-of-range values before comparing against the per-plugin threshold.
type MatchScorer = sdk.MatchScorer

// ParsedMedia is the parser's best guess for an unidentified file, carried into
// the scorer so it can weigh a Candidate against what the filename implied. It
// mirrors the scan-side parser output by shape (the core vocab gate bans domain
// names here just as in internal/scan): a plugin reads Sequence/Index/IndexEnd
// as its own concepts. identify cannot import internal/scan (arch §4), so the
// composition root maps scan.ParsedMedia onto this identify-local twin when it
// registers a scorer.
type ParsedMedia = sdk.ParsedMedia

// scorerBinding pairs a plugin's MatchScorer with its auto-apply threshold.
type scorerBinding struct {
	scorer    MatchScorer
	threshold float64
	// source, when set, narrows the scorer to one search candidate.
	source CandidateScorerSource
}

// CandidateScoring is one search candidate offered to a CandidateScorerSource:
// the scraper that found it, the candidate, the parsed guess, and the raw
// fetch of the candidate's lookup document from that scraper.
type CandidateScoring struct {
	Scraper   plugin.ScraperSpec
	Candidate Candidate
	Parsed    ParsedMedia
	// LookupDocument fetches the scraper's LookupTemplate document for the
	// candidate, unmapped. Nil when the engine cannot fetch raw documents.
	LookupDocument func(ctx context.Context) ([]byte, error)
}

// CandidateScorerSource is an optional per-plugin hook (CORE-0362): it
// returns the scorer to use for one search candidate, such as the Film & TV
// scorer given the candidate series' absolute order. A nil scorer keeps the
// plugin's registered scorer, so a source that cannot help changes nothing.
type CandidateScorerSource interface {
	ScorerFor(ctx context.Context, request CandidateScoring) MatchScorer
}

// SetCandidateScorerSource binds source to pluginID's registered scorer. It is
// a no-op when the plugin registered no scorer.
func (s *Service) SetCandidateScorerSource(pluginID string, source CandidateScorerSource) {
	binding, ok := s.scorers[pluginID]
	if !ok || source == nil {
		return
	}
	binding.source = source
	s.scorers[pluginID] = binding
}

// documentLookup is the raw lookup fetch *scrape.Engine provides.
type documentLookup interface {
	LookupDocument(ctx context.Context, spec plugin.ScraperSpec, id string) ([]byte, error)
}

type documentLookupWithVars interface {
	LookupDocument(ctx context.Context, spec plugin.ScraperSpec, id string, vars ...scrape.Variables) ([]byte, error)
}

func scoreWithContext(ctx context.Context, scorer MatchScorer, candidate Candidate, parsed ParsedMedia) float64 {
	if cs, ok := scorer.(ContextMatchScorer); ok {
		return cs.ScoreContext(ctx, candidate, parsed)
	}
	return scorer.Score(candidate, parsed)
}

// scoreCandidate is ScoreMatch with the plugin's CandidateScorerSource, if
// any, choosing the scorer for this candidate.
func (s *Service) scoreCandidate(ctx context.Context, pluginID string, scraper plugin.ScraperSpec, candidate Candidate, parsed ParsedMedia) MatchDecision {
	binding, ok := s.scorers[pluginID]
	if !ok {
		return MatchDecision{}
	}
	if binding.source == nil {
		return decide(clampScore(scoreWithContext(ctx, binding.scorer, candidate, parsed)), binding.threshold)
	}
	scorer := binding.source.ScorerFor(ctx, s.candidateScoring(pluginID, scraper, candidate, parsed))
	if scorer == nil {
		return decide(clampScore(scoreWithContext(ctx, binding.scorer, candidate, parsed)), binding.threshold)
	}
	return decide(clampScore(scoreWithContext(ctx, scorer, candidate, parsed)), binding.threshold)
}

func (s *Service) candidateScoring(pluginID string, scraper plugin.ScraperSpec, candidate Candidate, parsed ParsedMedia) CandidateScoring {
	request := CandidateScoring{Scraper: scraper, Candidate: candidate, Parsed: parsed}
	if lookup, ok := s.engine.(documentLookupWithVars); ok {
		request.LookupDocument = func(ctx context.Context) ([]byte, error) {
			return lookup.LookupDocument(ctx, scraper, candidate.ID, scrape.Variables{PluginID: pluginID})
		}
	} else if lookup, ok := s.engine.(documentLookup); ok {
		request.LookupDocument = func(ctx context.Context) ([]byte, error) {
			return lookup.LookupDocument(ctx, scraper, candidate.ID)
		}
	}
	return request
}

// AbsoluteOrdinalPlacer is optionally implemented by a CandidateScorerSource
// (CORE-0362). It places an absolute-numbered file on the candidate series'
// sequence and index, such as the Film & TV source turning "[Group] Title - 13"
// into sequence 2 index 1 through the series' absolute order. It reports false
// when it cannot place the ordinal.
type AbsoluteOrdinalPlacer interface {
	PlaceAbsolute(ctx context.Context, request CandidateScoring) (sequence string, index int, ok bool)
}

// placeAbsolute is the sequence and index the plugin's AbsoluteOrdinalPlacer
// gives mediaID's parsed absolute ordinal under candidateID, nil when the
// parser carries no absolute ordinal or the placer cannot place it. It runs
// wherever the parser's ordinal feeds a lookup, so identify, Fix Match and a
// refresh agree on the placement.
func (s *Service) placeAbsolute(ctx context.Context, mediaID store.MediaID, pluginID string, scraper plugin.ScraperSpec, candidateID string) *store.MediaOrdinal {
	placer, ok := s.scorers[pluginID].source.(AbsoluteOrdinalPlacer)
	if !ok {
		return nil
	}
	source, ok := s.titles.(MediaAbsoluteOrdinalSource)
	if !ok {
		return nil
	}
	absolute, err := source.ParsedMediaAbsoluteOrdinal(ctx, mediaID, pluginID)
	if err != nil || absolute < 1 {
		if err != nil {
			slog.Debug("identify: parser absolute ordinal unavailable", "media", mediaID, "error", err)
		}
		return nil
	}
	sequence, index, ok := placer.PlaceAbsolute(ctx, s.candidateScoring(pluginID, scraper, Candidate{ID: candidateID}, ParsedMedia{AbsoluteOrdinal: absolute}))
	if !ok || sequence == "" || index < 1 {
		return nil
	}
	return &store.MediaOrdinal{Sequence: sequence, Index: index}
}

// withPlacedOrdinal adds a placed sequence and index to an identification's
// Media fields, so the item files under its sequence like a parsed SxxEyy file.
// A value the scraper's own document supplied is kept.
func withPlacedOrdinal(fields []store.MediaField, placed *store.MediaOrdinal) []store.MediaField {
	if placed == nil {
		return fields
	}
	sequence, err := strconv.ParseFloat(placed.Sequence, 64)
	if err != nil {
		return fields
	}
	for _, add := range []store.MediaField{
		{Name: "sequence", Type: store.EntityFieldNumber, Number: sequence},
		{Name: "index", Type: store.EntityFieldNumber, Number: float64(placed.Index)},
	} {
		if !slices.ContainsFunc(fields, func(field store.MediaField) bool { return field.Name == add.Name }) {
			fields = append(fields, add)
		}
	}
	return fields
}

// HasScorer reports whether pluginID already has a registered MatchScorer.
func (s *Service) HasScorer(pluginID string) bool {
	_, ok := s.scorers[pluginID]
	return ok
}

// RegisterScorer binds a plugin's MatchScorer and its auto-apply threshold,
// keyed by plugin ID, so a plugin's matches are scored by its own scorer (the
// composition root registers the Film & TV scorer under "filmtv"). The threshold
// is clamped to [0,1]. A plugin with no registered scorer keeps identification's
// existing manual-apply behaviour (ScoreMatch reports applied=false, scored=false).
func (s *Service) RegisterScorer(pluginID string, scorer MatchScorer, threshold float64) {
	if scorer == nil {
		return
	}
	if s.scorers == nil {
		s.scorers = map[string]scorerBinding{}
	}
	s.scorers[pluginID] = scorerBinding{scorer: scorer, threshold: clampThreshold(threshold)}
}

// MatchDecision is one candidate's auto-apply verdict. It is the
// seam PIPE-1 wires into scan: a Score at or above the plugin's threshold means
// the match is confident enough to apply without a human; below it, the file
// queues for manual identification. Scored is false when the plugin registered
// no scorer, in which case the caller falls back to its existing manual flow.
type MatchDecision struct {
	Score     float64 // clamped match confidence in [0,1]
	Threshold float64 // the plugin's auto-apply threshold in [0,1]
	Scored    bool    // a scorer was registered for the plugin
	AutoApply bool    // Scored && Score >= Threshold
}

// ScoreMatch scores one Candidate against a file's parsed guess using the
// plugin's registered scorer and reports whether it clears the auto-apply
// threshold. With no scorer registered for the plugin it returns a zero
// MatchDecision (Scored=false) — identification keeps its manual-apply
// behaviour, exactly as ADR-0044 §2 specifies until a scorer ships per plugin.
func (s *Service) ScoreMatch(pluginID string, candidate Candidate, parsed ParsedMedia) MatchDecision {
	binding, ok := s.scorers[pluginID]
	if !ok {
		return MatchDecision{}
	}
	return decide(clampScore(binding.scorer.Score(candidate, parsed)), binding.threshold)
}

func decide(score, threshold float64) MatchDecision {
	return MatchDecision{Score: score, Threshold: threshold, Scored: true, AutoApply: score >= threshold}
}

// clampUnit pins a score or threshold to [0,1]: a scorer returning a value
// outside the contract (or an out-of-range registered threshold) is clamped
// rather than trusted, so the auto-apply comparison stays well-defined.
func clampUnit(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	default:
		return v
	}
}

func clampScore(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return clampUnit(v)
}

func clampThreshold(v float64) float64 {
	if math.IsNaN(v) {
		return 1
	}
	return clampUnit(v)
}
