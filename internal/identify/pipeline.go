package identify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	sdk "github.com/beamfall/plugin-sdk"
)

// UnmatchedStore is the Unmatched-queue write seam;
// *store.Store satisfies it. Defined at the consumer. Below-threshold
// items are queued here instead of guessed; a confident match clears the row.
type UnmatchedStore interface {
	QueueUnmatched(ctx context.Context, item store.UnmatchedItem) error
	ClearUnmatched(ctx context.Context, mediaID store.MediaID) (bool, error)
}

// MatchPinStore is the import match-pin read seam;
// *store.Store satisfies it. AutoIdentify reads it so a pinned match — one an
// operator asserted through "Fix match" — is left alone on rescan rather than
// re-identified. The fingerprint keys the pin (the file's stable content
// identity), so the caller passes it from the scanned file it already holds.
type MatchPinStore interface {
	MatchPinned(ctx context.Context, fingerprint string) (bool, bool, error)
}

// SetAutoStores wires the scan-time auto-apply pipeline's two extra seams: the
// Unmatched queue (below-threshold parking) and the import match-pin (rescan
// respects an operator-pinned match). Nil (the default) makes AutoIdentify report
// it is not wired; the manual Search/Apply flow is unaffected either way.
func (s *Service) SetAutoStores(queue UnmatchedStore, pins MatchPinStore) {
	s.queue = queue
	s.pins = pins
}

// ExternalIDStore reads the provider IDs recorded on a Media item, such as an
// ID embedded in the file's tags; *store.Store satisfies it.
type ExternalIDStore interface {
	MediaExternalIDs(ctx context.Context, id store.MediaID) ([]store.MediaExternalID, error)
}

// SetExternalIDStore wires the store AutoIdentify reads embedded IDs from.
// Nil leaves auto-identification on the scorer alone.
func (s *Service) SetExternalIDStore(ids ExternalIDStore) {
	s.externalIDs = ids
}

// ProviderIDHints are the provider IDs one kind of evidence states for a Media
// item, keyed like ParsedMedia.ProviderIDs. Source names the evidence in the
// outcome's MatchSource ("hint:<source>").
type ProviderIDHints struct {
	Source string
	IDs    map[string]string
}

// ProviderIDSource supplies provider IDs a plugin knows for a Media item beyond
// its filename parse, such as a file's embedded tags or a sidecar beside it
// (CORE-5110). The hints come back most trusted first, and all of them are
// tried before the parser's own.
type ProviderIDSource interface {
	MediaProviderIDs(ctx context.Context, mediaID store.MediaID, pluginID string, parsed ParsedMedia) ([]ProviderIDHints, error)
}

// SetProviderIDSource wires the source AutoIdentify reads more provider IDs
// from. Nil leaves the parser's own IDs as the only hints.
func (s *Service) SetProviderIDSource(source ProviderIDSource) {
	s.providerIDs = source
}

// BindCandidateIDScheme declares that the candidate IDs pluginID's scraperID
// returns are values of the external ID scheme. A Media item that already
// records an ID in that scheme only auto-applies the candidate carrying it
// (CORE-3027).
func (s *Service) BindCandidateIDScheme(pluginID, scraperID, scheme string) {
	if pluginID == "" || scraperID == "" || scheme == "" {
		return
	}
	if s.candidateSchemes == nil {
		s.candidateSchemes = map[candidateSchemeKey]string{}
	}
	s.candidateSchemes[candidateSchemeKey{pluginID: pluginID, scraperID: scraperID}] = scheme
}

type candidateSchemeKey struct {
	pluginID  string
	scraperID string
}

// embeddedCandidateIDs returns the IDs in the scheme bound to this scraper's
// candidate IDs that the Media records, and the one the parser found beside
// the file (a sidecar NFO's uniqueid or a filename tag, CORE-0395), or none
// when no scheme is bound.
func (s *Service) embeddedCandidateIDs(ctx context.Context, mediaID store.MediaID, pluginID, scraperID string, parsed ParsedMedia) (recorded []string, hinted string, err error) {
	scheme := s.candidateSchemes[candidateSchemeKey{pluginID: pluginID, scraperID: scraperID}]
	if scheme == "" {
		return nil, "", nil
	}
	if s.externalIDs != nil {
		ids, err := s.externalIDs.MediaExternalIDs(ctx, mediaID)
		if err != nil {
			return nil, "", err
		}
		for _, id := range ids {
			if id.Scheme == scheme && strings.TrimSpace(id.Value) != "" {
				recorded = append(recorded, strings.TrimSpace(id.Value))
			}
		}
	}
	if parsed.HintSource != "" {
		hinted = strings.TrimSpace(parsed.ProviderIDs[scheme])
	}
	return recorded, hinted, nil
}

// preferEmbedded applies an embedded ID to the scored choice: the candidate
// carrying it wins and applies, and with no such candidate nothing applies,
// because a different provider item would contradict the file (CORE-3027).
// A parser hint (veto false) only picks: an item NFO's ID never names its
// series candidate, so with no candidate carrying it the scored choice stands.
func (s *Service) preferEmbedded(pluginID string, candidates []Candidate, parsed ParsedMedia, embedded []string, veto bool, best Candidate, decision MatchDecision, hasBest bool) (Candidate, MatchDecision, bool) {
	if len(embedded) == 0 {
		return best, decision, hasBest
	}
	for _, candidate := range candidates {
		for _, id := range embedded {
			if strings.EqualFold(strings.TrimSpace(candidate.ID), id) {
				matched := s.ScoreMatch(pluginID, candidate, parsed)
				matched.AutoApply = matched.Scored
				return candidate, matched, true
			}
		}
	}
	if veto {
		decision.AutoApply = false
	}
	return best, decision, hasBest
}

// AutoOutcome reports what AutoIdentify did with one scanned item, so the caller
// (scan, via the composition-root adapter) can log honestly and tests can assert
// the branch taken. Exactly one of Applied/Queued/Skipped is true on success.
type AutoOutcome struct {
	// Applied is true when the top candidate cleared the plugin's threshold and
	// its lookup document was written onto the Media (the autonomous path,
	// invariant #6 — allowed because Trash is ON).
	Applied bool
	// Queued is true when no candidate cleared the threshold (or none was found):
	// an Unmatched-queue row was written and nothing was applied.
	Queued bool
	// Skipped is true when the item was not a pipeline candidate: the plugin
	// registered no scorer, the bundle declares no searchable scraper for the
	// parsed class, or the match is pinned (an operator already fixed it).
	Skipped bool
	// SkipReason says why a Skipped item was not a candidate (one of the
	// Skip* constants); "" unless Skipped.
	SkipReason string
	// ScraperID is the scraper searched for an Applied or Queued item; ""
	// when no scraper was searched.
	ScraperID string
	// Decision carries the top candidate's score vs threshold when one was scored
	// (Applied or Queued-with-candidate); the zero value otherwise.
	Decision MatchDecision
	// MatchSource says how an Applied item was matched: MatchSourceSearch for
	// a scored search candidate, or "hint:<source>" (for example
	// "hint:filename") when a parser-carried provider ID resolved it by ID
	// lookup (CORE-0360). "" unless Applied.
	MatchSource string
}

// MatchSourceSearch marks an Applied match chosen by search and scoring.
const MatchSourceSearch = "search"

// matchPinWriter is the optional pin write side of the MatchPinStore;
// *store.Store satisfies it. A hint match is pinned through it.
type matchPinWriter interface {
	SetMatchPinned(ctx context.Context, fingerprint string, pinned bool) (bool, error)
}

// Why AutoIdentify skipped an item. A skip writes nothing, not even an
// Unmatched row, so the caller reports it.
const (
	// SkipNoScorer: the plugin registered no MatchScorer (manual-only).
	SkipNoScorer = "no-scorer"
	// SkipNotWired: the Unmatched queue is not wired.
	SkipNotWired = "not-wired"
	// SkipPinned: an operator pinned the match.
	SkipPinned = "pinned"
	// SkipNoBundle: the plugin is not loaded.
	SkipNoBundle = "no-bundle"
	// SkipNoScraper: the plugin declares no searchable scraper for the
	// parsed class, so the item can never be matched automatically.
	SkipNoScraper = "no-scraper"
)

func skipped(reason string) AutoOutcome {
	return AutoOutcome{Skipped: true, SkipReason: reason}
}

// AutoIdentify runs the scan-time parse → identify → apply pipeline
// for one freshly scanned/changed Media item. It:
//
//  1. leaves a pinned match alone (FREEZE-3 rescan rule — an operator's "Fix
//     match" must survive rescans);
//  2. resolves the plugin's searchable scraper for the parsed class (the
//     ImpliedMediaFields["media.class"] match, or the first one of a bundle
//     whose scrapers imply no class), skipping when none exists;
//  3. searches that scraper, scores each candidate with the plugin's registered
//     MatchScorer against the parsed guess, and keeps the best;
//  4. auto-applies the top candidate when it clears the plugin's per-plugin
//     threshold — autonomous, allowed because Trash is ON (invariant #6) — and
//     clears any stale Unmatched-queue row;
//  5. otherwise writes an Unmatched-queue row (the recoverable path) and applies
//     nothing.
//
// A plugin with no registered scorer Skips (keeps the manual-only behaviour
// ADR-0044 §2 specifies until a scorer ships). fingerprint is the scanned file's
// content fingerprint, used only for the pin read; "" skips the pin check.
func (s *Service) AutoIdentify(ctx context.Context, mediaID store.MediaID, pluginID, fingerprint string, parsed ParsedMedia) (AutoOutcome, error) {
	if mediaID == "" {
		return AutoOutcome{}, errors.New("identify: media ID is required")
	}
	if _, ok := s.scorers[pluginID]; !ok {
		return skipped(SkipNoScorer), nil // no scorer → manual-only (ADR-0044 §2)
	}
	if s.queue == nil {
		return skipped(SkipNotWired), nil // pipeline not wired
	}
	// A pinned match is operator/import-authoritative — a rescan leaves it alone
	// rather than re-identify it. This is the test (c)
	// invariant: the pin survives rescans.
	if pinned, err := s.matchPinned(ctx, fingerprint); err != nil || pinned {
		return skipped(SkipPinned), err
	}
	bundle, ok := s.bundles.Bundle(plugin.ID(pluginID))
	if !ok {
		return skipped(SkipNoBundle), nil
	}
	scraper, ok := s.searchableScraperForClass(pluginID, bundle, parsed.Class, parsed.Hints)
	if !ok {
		return skipped(SkipNoScraper), nil
	}
	if outcome, applied, err := s.applyProviderHint(ctx, mediaID, pluginID, fingerprint, bundle, scraper, parsed); err != nil || applied {
		return outcome, err
	}
	results, err := s.searchResults(ctx, pluginID, scraper.ID, parsed.Title, mediaID, parsed.Year, parsed.Hints)
	if err != nil {
		return AutoOutcome{}, err
	}
	candidates := candidatesFromResults(results)
	recorded, hinted, err := s.embeddedCandidateIDs(ctx, mediaID, pluginID, scraper.ID, parsed)
	if err != nil {
		return AutoOutcome{}, err
	}
	best, decision, hasBest := s.bestCandidate(ctx, pluginID, scraper, results, parsed)
	if len(recorded) > 0 {
		best, decision, hasBest = s.preferEmbedded(pluginID, candidates, parsed, recorded, true, best, decision, hasBest)
	} else if hinted != "" {
		best, decision, hasBest = s.preferEmbedded(pluginID, candidates, parsed, []string{hinted}, false, best, decision, hasBest)
	}
	// A Fix Match can land while the provider search runs. It pins the file
	// under this lock, so check the pin again before writing: the operator's
	// match is neither overwritten nor sent back to the queue (CORE-3866).
	unlock := s.writes.lock(mediaID)
	defer unlock()
	if pinned, err := s.matchPinned(ctx, fingerprint); err != nil || pinned {
		return skipped(SkipPinned), err
	}
	if hasBest && decision.AutoApply {
		if err := s.apply(ctx, mediaID, pluginID, scraper.ID, best.ID, store.MediaMetadata{}); err != nil {
			return AutoOutcome{}, err
		}
		// A successful auto-apply clears any stale queue row from a prior scan.
		if _, err := s.queue.ClearUnmatched(ctx, mediaID); err != nil {
			return AutoOutcome{}, err
		}
		return AutoOutcome{Applied: true, ScraperID: scraper.ID, Decision: decision, MatchSource: MatchSourceSearch}, nil
	}
	// Below threshold (or no candidate): park it, never guess.
	item := store.UnmatchedItem{
		MediaID:   mediaID,
		PluginID:  pluginID,
		ScraperID: scraper.ID,
		Threshold: decision.Threshold,
	}
	if hasBest {
		item.Confidence = decision.Score
		item.CandidateID = best.ID
		item.CandidateTitle = best.Title
	}
	if err := s.queue.QueueUnmatched(ctx, item); err != nil {
		return AutoOutcome{}, err
	}
	return AutoOutcome{Queued: true, ScraperID: scraper.ID, Decision: decision}, nil
}

// applyProviderHint resolves the item by a provider ID it carries (a tag in the
// file name, an NFO uniqueid, or what the ProviderIDSource adds) before any
// search (CORE-0360). Any scraper of the bundle that declares the provider may
// resolve it (hintTargets): the ID is first turned into that scraper's own
// record ID, so the match is applied through that scraper under the candidate
// ID its lookup and every later refresh run with (CORE-5110). The match applies
// without scoring, is pinned like an operator Fix Match so a rescan keeps it,
// and reports MatchSource "hint:<source>". An ID that resolves to nothing (a
// stale or mistyped one) is logged and the next is tried; when none is left the
// search runs as if no hint had been carried, and nothing is queued for the
// hint. The caller has already checked the operator pin, which the hint never
// overrides.
func (s *Service) applyProviderHint(ctx context.Context, mediaID store.MediaID, pluginID, fingerprint string, bundle plugin.Bundle, searched plugin.ScraperSpec, parsed ParsedMedia) (AutoOutcome, bool, error) {
	targets := s.hintTargets(pluginID, bundle, searched, parsed, s.providerHints(ctx, mediaID, pluginID, parsed))
	if len(targets) == 0 {
		return AutoOutcome{}, false, nil
	}
	unlock := s.writes.lock(mediaID)
	defer unlock()
	if pinned, err := s.matchPinned(ctx, fingerprint); err != nil || pinned {
		return skipped(SkipPinned), true, err
	}
	for _, target := range targets {
		err := s.applyHintTarget(ctx, mediaID, pluginID, target)
		var failed hintLookupError
		if errors.As(err, &failed) {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return AutoOutcome{}, false, ctxErr
			}
			slog.Info("identify: provider-ID hint did not resolve", "plugin", pluginID, "scraper", target.scraper.ID, "provider", target.provider, "id", target.id, "error", err.Error())
			continue
		}
		if err != nil {
			return AutoOutcome{}, false, err
		}
		if pins, ok := s.pins.(matchPinWriter); ok && fingerprint != "" {
			if _, err := pins.SetMatchPinned(ctx, fingerprint, true); err != nil {
				return AutoOutcome{}, false, err
			}
		}
		if _, err := s.queue.ClearUnmatched(ctx, mediaID); err != nil {
			return AutoOutcome{}, false, err
		}
		return AutoOutcome{Applied: true, ScraperID: target.scraper.ID, MatchSource: "hint:" + target.source}, true, nil
	}
	return AutoOutcome{}, false, nil
}

// applyHintTarget resolves one hint to its scraper's record ID and applies it.
func (s *Service) applyHintTarget(ctx context.Context, mediaID store.MediaID, pluginID string, target hintTarget) error {
	recordID, err := s.engine.ResolveID(ctx, target.scraper, target.provider, target.id, scrape.Variables{PluginID: pluginID})
	if err != nil {
		return hintLookupError{err}
	}
	if strings.TrimSpace(recordID) == "" {
		return hintLookupError{fmt.Errorf("identify: scraper %q resolved no record", target.scraper.ID)}
	}
	return s.apply(ctx, mediaID, pluginID, target.scraper.ID, recordID, store.MediaMetadata{})
}

// providerHints lists the item's provider-ID hints, the ProviderIDSource's
// ahead of the parser's. A failed read leaves the parser's alone.
func (s *Service) providerHints(ctx context.Context, mediaID store.MediaID, pluginID string, parsed ParsedMedia) []ProviderIDHints {
	var hints []ProviderIDHints
	if s.providerIDs != nil {
		found, err := s.providerIDs.MediaProviderIDs(ctx, mediaID, pluginID, parsed)
		if err != nil {
			slog.Warn("identify: provider IDs unavailable", "media", string(mediaID), "error", err.Error())
		}
		hints = append(hints, found...)
	}
	return append(hints, ProviderIDHints{Source: string(parsed.HintSource), IDs: parsed.ProviderIDs})
}

// hintTarget is one provider ID and a scraper that can resolve it.
type hintTarget struct {
	scraper  plugin.ScraperSpec
	provider string
	id       string
	source   string
}

// hintTargets orders the ways to resolve hints: by hint, then IDs that are a
// scraper's own record ID ahead of ones it must look up, then the searched
// scraper ahead of the rest in bundle order, then by provider name.
func (s *Service) hintTargets(pluginID string, bundle plugin.Bundle, searched plugin.ScraperSpec, parsed ParsedMedia, hints []ProviderIDHints) []hintTarget {
	var targets []hintTarget
	for _, hint := range hints {
		if len(hint.IDs) == 0 {
			continue
		}
		scrapers := []plugin.ScraperSpec{searched}
		// An NFO beside an item numbered in a sequence states the item's own
		// IDs, which would name an unrelated record of a scraper that looks up
		// whole containers, so it reaches no scraper but the searched one.
		if parsed.Sequence == "" && parsed.AbsoluteOrdinal == 0 || hint.Source != string(sdk.ParseHintSourceNFO) {
			for _, scraper := range bundle.Scrapers {
				// A scraper that knows only containers would cost the item the
				// per-item detail the searched one looks up, and take an item's
				// own ID for a container's.
				if searched.ItemLookupTemplate != "" && scraper.ItemLookupTemplate == "" {
					continue
				}
				if scraper.ID != searched.ID && s.resolvesHints(pluginID, scraper, impliedClass(searched)) {
					scrapers = append(scrapers, scraper)
				}
			}
		}
		for _, native := range []bool{true, false} {
			for _, scraper := range scrapers {
				for _, provider := range slices.Sorted(maps.Keys(hint.IDs)) {
					template, id := scraper.LookupByIDTemplate[provider], strings.TrimSpace(hint.IDs[provider])
					if template == "" || id == "" || (template == scraper.LookupTemplate) != native ||
						!native && scraper.LookupByIDRecordIDPaths[provider] == "" {
						continue
					}
					targets = append(targets, hintTarget{scraper: scraper, provider: provider, id: id, source: hint.Source})
				}
			}
		}
	}
	return targets
}

// resolvesHints reports whether a scraper other than the searched one may
// identify an item by a provider ID: it is available, identifies the same
// class, maps a title (an artwork-only source identifies nothing), and needs
// no operator-chosen parent row.
func (s *Service) resolvesHints(pluginID string, scraper plugin.ScraperSpec, class string) bool {
	return len(scraper.LookupByIDTemplate) > 0 && scraper.LookupTemplate != "" && scraper.FieldMap["title"] != "" &&
		impliedClass(scraper) == class && !scrape.NamesParent(scraper) && s.scraperAvailable(pluginID, scraper)
}

// matchPinned reports whether the file with this content fingerprint carries
// a match pin. An empty fingerprint or an unwired pin store is never pinned.
func (s *Service) matchPinned(ctx context.Context, fingerprint string) (bool, error) {
	if fingerprint == "" || s.pins == nil {
		return false, nil
	}
	pinned, found, err := s.pins.MatchPinned(ctx, fingerprint)
	return found && pinned, err
}

const manualScraperID = store.UnmatchedManualScraperID

// QueueManual parks a scanned item in the Unmatched queue for plugins with no
// searchable catalog to score or auto-apply against. Local file/folder/sidecar
// hints remain useful context for manual matching.
func (s *Service) QueueManual(ctx context.Context, mediaID store.MediaID, pluginID, fingerprint string, parsed ParsedMedia) (AutoOutcome, error) {
	if mediaID == "" {
		return AutoOutcome{}, errors.New("identify: media ID is required")
	}
	if pluginID == "" {
		return AutoOutcome{}, errors.New("identify: plugin ID is required")
	}
	if s.queue == nil {
		return skipped(SkipNotWired), nil
	}
	if fingerprint != "" && s.pins != nil {
		pinned, found, err := s.pins.MatchPinned(ctx, fingerprint)
		if err != nil {
			return AutoOutcome{}, err
		}
		if found && pinned {
			return skipped(SkipPinned), nil
		}
	}
	if _, ok := s.bundles.Bundle(plugin.ID(pluginID)); !ok {
		return skipped(SkipNoBundle), nil
	}
	if err := s.queue.QueueUnmatched(ctx, store.UnmatchedItem{
		MediaID:        mediaID,
		PluginID:       pluginID,
		ScraperID:      manualScraperID,
		CandidateTitle: strings.TrimSpace(parsed.Title),
	}); err != nil {
		return AutoOutcome{}, err
	}
	return AutoOutcome{Queued: true, ScraperID: manualScraperID}, nil
}

// bestCandidate scores every candidate with the plugin's MatchScorer and returns
// the highest-scoring one with its MatchDecision. hasBest is false when the
// candidate list is empty.
//
// Fail-closed tie rule: a top score shared by two or more distinct candidates
// (different provider IDs) is a genuine ambiguity, so the decision never
// auto-applies and the item is queued for review. Nothing outside the score
// breaks the tie (popularity in particular is not consulted): the first
// candidate at the top score is reported. Duplicates of one provider ID are the
// same item and do not make a tie.
//
// A plugin that registered a CandidateScorerSource scores each candidate with
// the scorer the source returns for it (CORE-0362).
func (s *Service) bestCandidate(ctx context.Context, pluginID string, scraper plugin.ScraperSpec, results []scrape.Result, parsed ParsedMedia) (Candidate, MatchDecision, bool) {
	var (
		best      Candidate
		bestDec   MatchDecision
		hasBest   bool
		tiedAtTop bool
	)
	for _, result := range results {
		candidate := candidateFromResult(result)
		decision := s.scoreCandidate(ctx, pluginID, scraper, candidate, result.Fields, parsed)
		switch {
		case !hasBest || decision.Score > bestDec.Score:
			best, bestDec, hasBest, tiedAtTop = candidate, decision, true, false
		case decision.Score == bestDec.Score && candidate.ID != best.ID:
			tiedAtTop = true
		}
	}
	if tiedAtTop {
		bestDec.AutoApply = false // ambiguous top — defer to manual (fail-closed)
	}
	return best, bestDec, hasBest
}

// searchableScraperForClass picks the bundle's scraper whose implied class equals
// the parsed class and that can run a free-text search (the ADR-0028 §4
// SearchTemplate → CandidateIDPath chain). When parsed.Class is empty (the parser
// could not classify), the sole searchable scraper is used if there is exactly
// one — an unambiguous bundle still auto-identifies; an ambiguous one defers to
// the manual flow rather than guess a class. A bundle none of whose scrapers
// implies a class has nothing to tell classes apart by, so its first searchable
// scraper serves every class (CORE-5110). A scraper whose
// RequiredSearchHints the parsed hints do not all supply is skipped for this
// item, so a later scraper for the class (a broader search) can serve it. A
// scraper whose lookups name {parent} is manual-only: only an operator's
// chosen parent row can feed it.
func (s *Service) searchableScraperForClass(pluginID string, bundle plugin.Bundle, class string, hints map[string]string) (plugin.ScraperSpec, bool) {
	class = strings.TrimSpace(class)
	var (
		firstSearchable plugin.ScraperSpec
		searchableCount int
	)
	classless := !slices.ContainsFunc(bundle.Scrapers, func(spec plugin.ScraperSpec) bool { return impliedClass(spec) != "" })
	for _, scraper := range bundle.Scrapers {
		if scraper.SearchTemplate == "" || scraper.CandidateIDPath == "" || scrape.NamesParent(scraper) || !scrape.RequiredSearchHintsPresent(scraper, hints) {
			continue
		}
		if !s.scraperAvailable(pluginID, scraper) {
			continue
		}
		searchableCount++
		if searchableCount == 1 {
			firstSearchable = scraper
		}
		if class != "" && impliedClass(scraper) == class {
			return scraper, true
		}
	}
	if searchableCount == 1 && class == "" || searchableCount > 0 && class != "" && classless {
		return firstSearchable, true
	}
	return plugin.ScraperSpec{}, false
}

// scraperAvailable reports whether scraper can be used now: an optional-auth
// scraper without its credential is skipped, and logged once.
func (s *Service) scraperAvailable(pluginID string, scraper plugin.ScraperSpec) bool {
	if !scraper.OptionalAuth || s.credentialAvailable(scraper.AuthRef) {
		return true
	}
	key := pluginID + "\x00" + scraper.ID
	if _, loaded := s.optionalAuthSkips.LoadOrStore(key, struct{}{}); !loaded {
		slog.Info("identify: optional-auth scraper unavailable; skipping", "plugin", pluginID, "scraper", scraper.ID)
	}
	return false
}

type credentialAvailability interface {
	CredentialAvailable(ref string) bool
}

func (s *Service) credentialAvailable(ref string) bool {
	checker, ok := s.engine.(credentialAvailability)
	return ok && checker.CredentialAvailable(ref)
}

// impliedClass reads a scraper's ImpliedMediaFields class constant, tolerating
// both the bare "class" key and the BF-24-namespaced "media.class" key the
// first-party bundles declare.
func impliedClass(scraper plugin.ScraperSpec) string {
	if v, ok := scraper.ImpliedMediaFields["media.class"]; ok {
		return v
	}
	return scraper.ImpliedMediaFields["class"]
}
