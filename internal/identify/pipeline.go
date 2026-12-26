package identify

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"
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
// Multiple distinct IDs in embedded conflict and fail closed.
// A parser hint (veto false) only picks: an item NFO's ID never names its
// series candidate, so with no candidate carrying it the scored choice stands.
func (s *Service) preferEmbedded(ctx context.Context, pluginID string, scraper plugin.ScraperSpec, candidates []Candidate, parsed ParsedMedia, embedded []string, veto bool, best Candidate, decision MatchDecision, hasBest bool) (Candidate, MatchDecision, bool) {
	if len(embedded) == 0 {
		return best, decision, hasBest
	}
	distinct := make([]string, 0, len(embedded))
	for _, raw := range embedded {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		dup := false
		for _, seen := range distinct {
			if strings.EqualFold(seen, id) {
				dup = true
				break
			}
		}
		if !dup {
			distinct = append(distinct, id)
		}
	}
	if len(distinct) == 0 {
		return best, decision, hasBest
	}
	if len(distinct) > 1 {
		decision.AutoApply = false
		return best, decision, hasBest
	}
	target := distinct[0]
	for _, candidate := range candidates {
		if strings.EqualFold(strings.TrimSpace(candidate.ID), target) {
			matched := s.scoreCandidate(ctx, pluginID, scraper, candidate, parsed)
			matched.AutoApply = matched.Scored
			return candidate, matched, true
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

// DefaultAmbiguityMargin is the minimum score lead over the runner-up required
// for AutoIdentify and Fix Match ranking to consider the top match unambiguous.
const DefaultAmbiguityMargin = 0.05

// TooClose reports that a runner-up is within margin of the top score. A lead
// of exactly margin is enough, despite float rounding (0.95-0.90 < 0.05).
func TooClose(top, second, margin float64) bool {
	return top == second || top-second < margin-1e-9
}

// SetAmbiguityMargin configures the fail-closed ambiguity margin (default 0.05).
// Negative values clamp to 0 (exact-tie only).
func (s *Service) SetAmbiguityMargin(margin float64) {
	if margin < 0 {
		margin = 0
	}
	s.ambiguityMargin = margin
	s.hasAmbiguityMargin = true
}

// AmbiguityMargin returns the configured ambiguity margin.
func (s *Service) AmbiguityMargin() float64 {
	if !s.hasAmbiguityMargin {
		return DefaultAmbiguityMargin
	}
	return s.ambiguityMargin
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
//     ImpliedMediaFields["media.class"] match), skipping when none exists;
//  3. searches that scraper, scores each candidate with the plugin's registered
//     MatchScorer against the parsed guess, and keeps the best;
//  4. auto-applies the top candidate when it clears the plugin's per-plugin
//     threshold — autonomous, allowed because Trash is ON (invariant #6) — and
//     clears any stale Unmatched-queue row;
//  5. otherwise writes an Unmatched-queue row (the recoverable path) and applies
//     nothing.
//
// A plugin without a scorer never searches automatically. An explicit auto
// policy can opt into exact identifier resolution. fingerprint is the scanned file's
// content fingerprint, used only for the pin read; "" skips the pin check.
func (s *Service) AutoIdentify(ctx context.Context, mediaID store.MediaID, pluginID, fingerprint string, parsed ParsedMedia) (AutoOutcome, error) {
	if mediaID == "" {
		return AutoOutcome{}, errors.New("identify: media ID is required")
	}
	_, scored := s.scorers[pluginID]
	if !scored && len(parsed.ProviderIDs) == 0 {
		return skipped(SkipNoScorer), nil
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
	if bundle.IdentificationPolicy == sdk.IdentificationPolicyQueue {
		return s.QueueManual(ctx, mediaID, pluginID, fingerprint, parsed)
	}
	if bundle.IdentificationPolicy == sdk.IdentificationPolicyAuto && len(parsed.ProviderIDs) != 0 && sdk.ValidateParseHints(parsed) == nil {
		for _, spec := range bundle.Scrapers {
			if class := impliedClass(spec); class != "" && class != parsed.Class {
				continue
			}
			id, err := s.resolvedHint(ctx, pluginID, mediaID, spec, parsed.ProviderIDs)
			if err != nil {
				return AutoOutcome{}, err
			}
			if id != "" {
				outcome, applied, err := s.applyHintIDs(ctx, mediaID, pluginID, fingerprint, spec, parsed, []string{id})
				if err != nil || applied {
					return outcome, err
				}
			}
		}
	}
	if !scored {
		return skipped(SkipNoScorer), nil
	}
	scraper, ok := s.searchableScraperForClass(pluginID, bundle, parsed.Class, parsed.Hints)
	if !ok {
		return skipped(SkipNoScraper), nil
	}
	if outcome, applied, err := s.applyProviderHint(ctx, mediaID, pluginID, fingerprint, scraper, parsed); err != nil || applied {
		return outcome, err
	}
	candidates, err := s.search(ctx, pluginID, scraper.ID, parsed.Title, mediaID, parsed.Year, parsed.Hints)
	if err != nil {
		return AutoOutcome{}, err
	}
	recorded, hinted, err := s.embeddedCandidateIDs(ctx, mediaID, pluginID, scraper.ID, parsed)
	if err != nil {
		return AutoOutcome{}, err
	}
	best, decision, hasBest := s.bestCandidate(ctx, pluginID, scraper, candidates, parsed)
	if len(recorded) > 0 {
		if hinted != "" && !containsFold(recorded, hinted) {
			decision.AutoApply = false
		} else {
			best, decision, hasBest = s.preferEmbedded(ctx, pluginID, scraper, candidates, parsed, recorded, true, best, decision, hasBest)
		}
	} else if hinted != "" {
		best, decision, hasBest = s.preferEmbedded(ctx, pluginID, scraper, candidates, parsed, []string{hinted}, false, best, decision, hasBest)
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
		// It stays a separate last step: the identify job drops a request that
		// fails, so clearing with the metadata commit would lose the item when
		// an entity write after it fails.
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

type recordResolver interface {
	ResolveRecordID(context.Context, plugin.ScraperSpec, string, string, scrape.Variables) (string, error)
}

func (s *Service) resolvedHint(ctx context.Context, pluginID string, mediaID store.MediaID, spec plugin.ScraperSpec, ids map[string]string) (string, error) {
	resolver, ok := s.engine.(recordResolver)
	if !ok || len(spec.LookupByIDRecordIDPaths) == 0 || scrape.NamesParent(spec) || (spec.OptionalAuth && !s.credentialAvailable(spec.AuthRef)) {
		return "", nil
	}
	var providers []string
	for provider, path := range spec.LookupByIDRecordIDPaths {
		if path != "" && spec.LookupByIDTemplate[provider] != "" && strings.TrimSpace(ids[provider]) != "" {
			providers = append(providers, provider)
		}
	}
	sort.Strings(providers)
	for _, provider := range providers {
		vars, err := s.variables(ctx, mediaID)
		if err != nil {
			return "", err
		}
		vars.PluginID = pluginID
		id, err := resolver.ResolveRecordID(ctx, spec, provider, strings.TrimSpace(ids[provider]), vars)
		if status, ok := scrape.HTTPStatus(err); ok && ctx.Err() == nil && (status == http.StatusNotFound || status == http.StatusGone) {
			continue
		}
		if err != nil || id != "" {
			return id, err
		}
	}
	return "", nil
}

func containsFold(values []string, target string) bool {
	for _, v := range values {
		if strings.EqualFold(strings.TrimSpace(v), target) {
			return true
		}
	}
	return false
}

// applyProviderHint tries native record IDs before search (CORE-0360) so
// refresh can reuse the candidate ID. A hint never creates an operator pin.
// Unresolved hints fall through to search; implausible NFO years need review.
func (s *Service) applyProviderHint(ctx context.Context, mediaID store.MediaID, pluginID, fingerprint string, scraper plugin.ScraperSpec, parsed ParsedMedia) (AutoOutcome, bool, error) {
	ids := nativeHintIDs(scraper, parsed.ProviderIDs)
	return s.applyHintIDs(ctx, mediaID, pluginID, fingerprint, scraper, parsed, ids)
}

func (s *Service) applyHintIDs(ctx context.Context, mediaID store.MediaID, pluginID, fingerprint string, scraper plugin.ScraperSpec, parsed ParsedMedia, ids []string) (AutoOutcome, bool, error) {
	if len(ids) == 0 {
		return AutoOutcome{}, false, nil
	}
	unlock := s.writes.lock(mediaID)
	defer unlock()
	if pinned, err := s.matchPinned(ctx, fingerprint); err != nil || pinned {
		return skipped(SkipPinned), true, err
	}
	for _, id := range ids {
		lookup, err := s.lookupForApply(ctx, mediaID, pluginID, scraper.ID, id, store.MediaMetadata{})
		var failed hintLookupError
		if errors.As(err, &failed) {
			slog.Info("identify: provider-ID hint did not resolve; searching", "plugin", pluginID, "scraper", scraper.ID, "id", id, "error", err.Error())
			continue
		}
		if err != nil {
			return AutoOutcome{}, false, err
		}
		if parsed.HintSource == sdk.ParseHintSourceNFO && parsed.Year > 0 && lookup.metadata.Year != nil && *lookup.metadata.Year > 0 {
			diff := *lookup.metadata.Year - parsed.Year
			if diff < 0 {
				diff = -diff
			}
			if diff > 1 {
				slog.Info("identify: NFO provider-ID hint year mismatch; queuing unmatched",
					"plugin", pluginID, "scraper", scraper.ID, "id", id,
					"parsedYear", parsed.Year, "lookupYear", *lookup.metadata.Year)
				candidateTitle := ""
				if lookup.metadata.Title != nil {
					candidateTitle = *lookup.metadata.Title
				}
				if err := s.queue.QueueUnmatched(ctx, store.UnmatchedItem{
					MediaID:        mediaID,
					PluginID:       pluginID,
					ScraperID:      scraper.ID,
					CandidateID:    id,
					CandidateTitle: candidateTitle,
				}); err != nil {
					return AutoOutcome{}, false, err
				}
				return AutoOutcome{Queued: true, ScraperID: scraper.ID}, true, nil
			}
		}
		if err := s.commitLookedUp(ctx, mediaID, pluginID, scraper.ID, id, store.MediaMetadata{}, lookup); err != nil {
			return AutoOutcome{}, false, err
		}
		if _, err := s.queue.ClearUnmatched(ctx, mediaID); err != nil {
			return AutoOutcome{}, false, err
		}
		return AutoOutcome{Applied: true, ScraperID: scraper.ID, MatchSource: "hint:" + string(parsed.HintSource)}, true, nil
	}
	return AutoOutcome{}, false, nil
}

// nativeHintIDs returns the carried provider IDs that are scraper's own record
// IDs, in provider-name order.
func nativeHintIDs(scraper plugin.ScraperSpec, carried map[string]string) []string {
	if scraper.LookupTemplate == "" {
		return nil
	}
	providers := make([]string, 0, len(carried))
	for provider := range carried {
		if scraper.LookupByIDTemplate[provider] == scraper.LookupTemplate && strings.TrimSpace(carried[provider]) != "" {
			providers = append(providers, provider)
		}
	}
	sort.Strings(providers)
	ids := make([]string, len(providers))
	for i, provider := range providers {
		ids[i] = strings.TrimSpace(carried[provider])
	}
	return ids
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
func (s *Service) bestCandidate(ctx context.Context, pluginID string, scraper plugin.ScraperSpec, candidates []Candidate, parsed ParsedMedia) (Candidate, MatchDecision, bool) {
	var (
		best            Candidate
		bestDec         MatchDecision
		hasBest         bool
		secondBestScore float64
		hasSecondBest   bool
	)
	for _, candidate := range candidates {
		decision := s.scoreCandidate(ctx, pluginID, scraper, candidate, parsed)
		switch {
		case !hasBest || decision.Score > bestDec.Score:
			if hasBest && candidate.ID != best.ID {
				secondBestScore = bestDec.Score
				hasSecondBest = true
			}
			best, bestDec, hasBest = candidate, decision, true
		case candidate.ID != best.ID && (!hasSecondBest || decision.Score > secondBestScore):
			secondBestScore = decision.Score
			hasSecondBest = true
		}
	}
	margin := s.AmbiguityMargin()
	if hasBest && hasSecondBest && TooClose(bestDec.Score, secondBestScore, margin) {
		bestDec.AutoApply = false // ambiguous top — defer to manual (fail-closed)
	}
	return best, bestDec, hasBest
}

// searchableScraperForClass picks the bundle's scraper whose implied class equals
// the parsed class and that can run a free-text search (the ADR-0028 §4
// SearchTemplate → CandidateIDPath chain). When parsed.Class is empty (the parser
// could not classify), the sole searchable scraper is used if there is exactly
// one — an unambiguous bundle still auto-identifies; an ambiguous one defers to
// the manual flow rather than guess a class. A scraper whose
// RequiredSearchHints the parsed hints do not all supply is skipped for this
// item, so a later scraper for the class (a broader search) can serve it. A
// scraper whose lookups name {parent} is manual-only: only an operator's
// chosen parent row can feed it.
func (s *Service) searchableScraperForClass(pluginID string, bundle plugin.Bundle, class string, hints map[string]string) (plugin.ScraperSpec, bool) {
	class = strings.TrimSpace(class)
	var (
		soleSearchable  plugin.ScraperSpec
		searchableCount int
	)
	for _, scraper := range bundle.Scrapers {
		if scraper.SearchTemplate == "" || scraper.CandidateIDPath == "" || scrape.NamesParent(scraper) || !scrape.RequiredSearchHintsPresent(scraper, hints) {
			continue
		}
		if scraper.OptionalAuth && !s.credentialAvailable(scraper.AuthRef) {
			key := pluginID + "\x00" + scraper.ID
			if _, loaded := s.optionalAuthSkips.LoadOrStore(key, struct{}{}); !loaded {
				slog.Info("identify: optional-auth scraper unavailable; skipping", "plugin", pluginID, "scraper", scraper.ID)
			}
			continue
		}
		searchableCount++
		soleSearchable = scraper
		if class != "" && impliedClass(scraper) == class {
			return scraper, true
		}
	}
	if class == "" && searchableCount == 1 {
		return soleSearchable, true
	}
	return plugin.ScraperSpec{}, false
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
