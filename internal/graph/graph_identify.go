package graph

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/plugin/wasmrt"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// PIPE-1 graph half: the Unmatched-queue read + the "Fix match"
// mutation. The scan-time pipeline (internal/identify) applies a confident match
// autonomously and parks a low-confidence one in the Unmatched queue; these
// resolvers are the operator surface ADR-0003 §4 requires for v1 — review the
// queue, then re-identify-and-pin a corrected match so the fix survives rescans.
// New resolver bodies live here (PIPE-1 collision-avoidance); only the central
// dispatch in graph.go gains a minimal additive case.

// UnmatchedItemInfo is one Unmatched-queue row on the wire — the Console's
// "couldn't auto-match these" list. Generic shape (invariant #1): pluginID
// carries the species, never a domain word. Confidence/Threshold let the Console
// render "best guess was <title> at 0.62, below the 0.75 cut" so the operator
// knows why it queued.
type UnmatchedItemInfo struct {
	MediaID        string  `json:"mediaID"`
	Title          string  `json:"title"`
	PluginID       string  `json:"pluginID"`
	ScraperID      string  `json:"scraperID"`
	Confidence     float64 `json:"confidence"`
	Threshold      float64 `json:"threshold"`
	CandidateID    string  `json:"candidateID,omitempty"`
	CandidateTitle string  `json:"candidateTitle,omitempty"`
	QueuedAt       string  `json:"queuedAt,omitempty"`
	// FailureReason is the ADR-0068 §A taxonomy word explaining why the item is
	// parked rather than matched: "no-candidates" | "below-threshold" |
	// "ambiguous". Shape words (invariant #1) the Console renders verbatim.
	FailureReason string `json:"failureReason,omitempty"`
}

// candidateReasonUnscored is the per-candidate counterpart to the ADR-0068 §A
// record taxonomy: the plugin registered no MatchScorer, so no confidence exists
// to compare against a threshold. It is deliberately NOT a store taxonomy
// constant — the record-level taxonomy explains why identity FAILED, this
// explains why one candidate carries no score.
const candidateReasonUnscored = "unscored"

// unmatchedFailureReason maps one queue row onto the ADR-0068 §A failure-reason
// taxonomy. The queue only ever holds items the pipeline refused to auto-apply,
// so the three shapes are exhaustive: no candidate at all, a best candidate that
// scored under the plugin's threshold, or a best candidate that cleared the
// threshold and was still parked — which is precisely the fail-closed ambiguous
// tie bestCandidate refuses to break (internal/identify/pipeline.go).
func unmatchedFailureReason(item store.UnmatchedItem) string {
	if item.CandidateID == "" {
		return store.UnmatchedReasonNoCandidates
	}
	if item.Confidence < item.Threshold {
		return store.UnmatchedReasonBelowThreshold
	}
	return store.UnmatchedReasonAmbiguous
}

// unmatchedQueue lists the Unmatched-queue items the caller may see (manager-
// gated, reveal-and-Library filtered in the store read). The store joins the
// live title into the visibility-filtered page, avoiding one Media query per
// queue item.
func (h *Handler) unmatchedQueue(ctx context.Context, scope auth.Scope, req request) ([]UnmatchedItemInfo, error) {
	limit := boundedIntVar(req, "limit", curationPageDefault, curationPageMax)
	offset := boundedNonNegativeInt(nonNegativeIntVar(req, "offset"), curationOffsetMax)
	items, err := h.store.UnmatchedItems(ctx, scope.LibraryFilter(), limit, offset)
	if err != nil {
		return nil, err
	}
	out := make([]UnmatchedItemInfo, 0, len(items))
	for _, item := range items {
		info := UnmatchedItemInfo{
			MediaID:        string(item.MediaID),
			Title:          item.Title,
			PluginID:       item.PluginID,
			ScraperID:      item.ScraperID,
			Confidence:     item.Confidence,
			Threshold:      item.Threshold,
			CandidateID:    item.CandidateID,
			CandidateTitle: item.CandidateTitle,
			FailureReason:  unmatchedFailureReason(item),
		}
		if !item.QueuedAt.IsZero() {
			info.QueuedAt = item.QueuedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, info)
	}
	return out, nil
}

// dismissUnmatched removes a Media item from the Unmatched queue without
// pinning a match — operator acknowledgment that the item should remain
// unidentified. The queue row is cleared; a future rescan may re-queue it if
// the pipeline confidence is still below threshold. Manager-gated; the Media
// must be visible to the caller.
func (h *Handler) dismissUnmatched(ctx context.Context, scope auth.Scope, req request) (bool, error) {
	mediaID := trimmedVariable(req, "mediaID")
	if mediaID == "" {
		return false, clientError("mediaID is required")
	}
	if _, err := h.store.Media(ctx, store.MediaID(mediaID), scope.LibraryFilter()); err != nil {
		return false, clientError("unknown media")
	}
	removed, err := h.store.ClearUnmatched(ctx, store.MediaID(mediaID))
	if err != nil {
		return false, err
	}
	return removed, nil
}

// addMediaExternalID manually attaches an external identifier to a Media item.
// Useful when the identification pipeline could not auto-match — the operator
// asserts the correct scheme/value pair so downstream processes (re-scrape,
// enrichment, migration matching) can pick it up. Manager-gated; the Media
// must be visible to the caller.
func (h *Handler) addMediaExternalID(ctx context.Context, scope auth.Scope, req request) (MediaInfo, error) {
	mediaID := trimmedVariable(req, "mediaID")
	scheme := trimmedVariable(req, "scheme")
	value := trimmedVariable(req, "value")
	if mediaID == "" || scheme == "" || value == "" {
		return MediaInfo{}, clientError("mediaID, scheme, and value are required")
	}
	filter := scope.LibraryFilter()
	media, err := h.store.Media(ctx, store.MediaID(mediaID), filter)
	if err != nil {
		return MediaInfo{}, clientError("unknown media")
	}
	if err := h.store.AddMediaExternalID(ctx, store.MediaID(mediaID), scheme, value); err != nil {
		return MediaInfo{}, err
	}
	return h.mediaInfo(ctx, scope, media)
}

// fixMatch re-identifies one Media item with an operator-chosen candidate and
// PINS the resulting match so a later rescan leaves it alone (FREEZE-3 / ADR-0009
// §7 — "Fix match re-identifies and pins against rescans", ADR-0003 §4). It
// reuses the existing identify.Apply (the same additive, file-untouching write as
// identifyApply), sets the FREEZE-3 match_pinned column on every file backing the
// Media (the pin is per content fingerprint), and clears the item's Unmatched-
// queue row now that it is resolved. Manager-gated; the Media is reveal-and-
// Library filtered like every other mutation target.
func (h *Handler) fixMatch(ctx context.Context, scope auth.Scope, req request) (MediaInfo, error) {
	mediaID := trimmedVariable(req, "mediaID")
	recordID := trimmedVariable(req, "recordID")
	importRunID := trimmedVariable(req, "importRunID")
	if recordID != "" || importRunID != "" {
		if mediaID == "" || recordID == "" || importRunID == "" {
			return MediaInfo{}, clientError("mediaID, recordID, and importRunID are required")
		}
		return h.associateImportUnmatchedRecord(ctx, scope, mediaID, recordID, importRunID)
	}
	pluginID := pluginIDVariable(req)
	scraperID := trimmedVariable(req, "scraperID")
	candidateID := trimmedVariable(req, "candidateID")
	if mediaID == "" || pluginID == "" || scraperID == "" || candidateID == "" {
		return MediaInfo{}, clientError("mediaID, pluginID, scraperID, and candidateID are required")
	}
	requestID, err := fixMatchRequestID(req)
	if err != nil {
		return MediaInfo{}, err
	}
	ordinal, err := fixMatchOrdinal(req)
	if err != nil {
		return MediaInfo{}, err
	}
	vars := newVars(req)
	clearLocks, _ := vars.StringList("clearLocks", "strings")
	keepLocks, hasKeepLocks := vars.StringList("keepLocks", "strings")
	planToken, _ := vars.String("planToken")
	if err := vars.Err(); err != nil {
		return MediaInfo{}, err
	}
	var applyPlan func(context.Context, *identify.FixMatchRequest) (string, error)
	if planToken != "" {
		applyPlan, err = h.fixMatchPlannedApply(scope, req, planToken, requestID, keepLocks, clearLocks)
		if err != nil {
			return MediaInfo{}, err
		}
		// A planned keep of the operator ordinal must not fall back to the
		// unplanned default that clears it when the candidate changes.
		if clearLocks == nil && slices.Contains(keepLocks, store.MediaOrdinalLockField) {
			clearLocks = []string{}
		}
	} else {
		if hasKeepLocks {
			return MediaInfo{}, errFixMatchKeepLocksNoPlan
		}
		applyPlan, err = h.fixMatchLegacyApply(scope, req)
		if err != nil {
			return MediaInfo{}, err
		}
	}
	filter := scope.LibraryFilter()
	media, err := h.fixMatchMedia(ctx, scope, store.MediaID(mediaID))
	if err != nil {
		return MediaInfo{}, err
	}
	fixReq := identify.FixMatchRequest{
		RequestID:       requestID,
		MediaID:         media.ID,
		PluginID:        pluginID,
		ScraperID:       scraperID,
		CandidateID:     candidateID,
		ClearLocks:      clearLocks,
		KeepLocks:       keepLocks,
		HasKeepLocks:    hasKeepLocks,
		Ordinal:         ordinal,
		Actor:           scope.ProfileID,
		Filter:          filter,
		PlanToken:       planToken,
		ApplyPlan:       applyPlan,
		ArtworkReverter: h.candidateImport,
	}
	if ordinal != nil && ordinal.Parent != "" {
		if err := h.verifyParentOrdinal(ctx, pluginID, scraperID, candidateID, *ordinal); err != nil {
			return MediaInfo{}, err
		}
		// The operator chose this parent row, so the one-cardinality links
		// it hydrates (the album link) are locked like an operator relation.
		operationID, err := newMutationOperationID()
		if err != nil {
			return MediaInfo{}, err
		}
		fixReq.RelationLock = &identify.RelationLock{
			Activity: mutationAuditEntry(scope, operationID, "", "media", string(media.ID)),
			Filter:   scope.LibraryWriteFilter(store.LibraryWriteManager),
		}
	}
	// The identification, match pin, Unmatched-queue resolution and the
	// fix-match audit revision commit together on the Media's own plane.
	ctx = wasmrt.WithProfileID(ctx, string(scope.ProfileID))
	receipt, err := h.identify.ApplyFixMatchRequestReceipt(store.WithArtworkOwner(ctx, media.LibraryID), fixReq)
	if err != nil {
		if errors.Is(err, store.ValidationError("unknown lockable field")) {
			return MediaInfo{}, clientError("unknown lockable field")
		}
		if errors.Is(err, store.ErrIdentificationStale) {
			return MediaInfo{}, errFixMatchPlanStale
		}
		if errors.Is(err, store.ErrIdentificationTooManyChanges) {
			return MediaInfo{}, errFixMatchTooManyChanges
		}
		return MediaInfo{}, fixMatchLookupError(err)
	}
	if !receipt.Replayed && len(clearLocks) != 0 {
		if err := h.logActivity(ctx, scope, store.ActivityMediaFieldLock, "media", mediaID, media.LibraryID); err != nil {
			return MediaInfo{}, err
		}
	}
	media, err = h.store.Media(ctx, media.ID, filter)
	if err != nil {
		return MediaInfo{}, clientError("unknown media")
	}
	return h.mediaInfo(ctx, scope, media)
}

// fixMatchRequestIDPattern bounds a client's Fix Match idempotency key.
var fixMatchRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)

// fixMatchRequestID returns the store request ID for a client's optional
// requestID. A retry that sends the same requestID replays the committed
// Fix Match instead of applying it twice, and one reused for a different
// intent is refused. The "client-" prefix keeps client keys apart from the
// IDs the store generates when none is sent (CORE-3511).
func fixMatchRequestID(req request) (string, error) {
	raw, ok := req.Variables["requestID"]
	if !ok || raw == nil {
		return "", nil
	}
	requestID, isString := raw.(string)
	if !isString || !fixMatchRequestIDPattern.MatchString(requestID) {
		return "", clientError("requestID must be 8 to 128 letters, digits, '-' or '_'")
	}
	return "client-" + requestID, nil
}

func fixMatchOrdinal(req request) (*store.MediaOrdinal, error) {
	sequence, hasSequence, index, hasIndex, err := ordinalVars(req)
	if err != nil {
		return nil, err
	}
	v := newVars(req)
	parent, hasParent := v.String("parentKey")
	// verifyParentOrdinal checks the key itself against the listings.
	if v.Err() != nil || (hasParent && parent == "") {
		return nil, &l10n.Error{Key: l10n.FixMatchInvalidParent, Err: clientError("invalid parentKey")}
	}
	if !hasSequence && !hasIndex {
		if hasParent {
			// A parent row alone names no track on it.
			return nil, &l10n.Error{
				Key: l10n.FixMatchInvalidParentOrdinal,
				Err: clientError("parentKey needs a sequence or index"),
			}
		}
		return nil, nil
	}
	return &store.MediaOrdinal{Sequence: sequence, Index: index, Parent: parent}, nil
}

// ordinalVars reads and bounds the sequence and index variables.
func ordinalVars(req request) (sequence string, hasSequence bool, index int, hasIndex bool, err error) {
	v := newVars(req)
	sequence, hasSequence = v.String("sequence")
	if v.Err() != nil || utf8.RuneCountInString(sequence) > 32 {
		return "", false, 0, false, &l10n.Error{
			Key: l10n.FixMatchInvalidSequence,
			Err: clientError("sequence must be a string of at most 32 characters"),
		}
	}
	number, hasIndex := v.Number("index")
	if v.Err() != nil || number != math.Trunc(number) || number < 0 || number > math.MaxInt32 {
		return "", false, 0, false, &l10n.Error{
			Key: l10n.FixMatchInvalidIndex,
			Err: clientError("index must be an integer from 0 to 2147483647"),
		}
	}
	return sequence, hasSequence, int(number), hasIndex, nil
}

// verifyParentOrdinal refuses a parentKey the candidate's listings did not
// return, or an ordinal that is not a row under it.
func (h *Handler) verifyParentOrdinal(ctx context.Context, pluginID, scraperID, candidateID string, ordinal store.MediaOrdinal) error {
	return parentOrdinalError(h.identify.VerifyParentOrdinal(ctx, pluginID, scraperID, candidateID, ordinal))
}

// parentOrdinalError gives each VerifyParentOrdinal refusal its own key.
func parentOrdinalError(err error) error {
	if errors.Is(err, identify.ErrOrdinalNotUnderParent) {
		return &l10n.Error{Key: l10n.FixMatchOrdinalNotUnderParent, Err: clientError(err.Error())}
	}
	return fixMatchChildError(err)
}

// fixMatchLookupError names a lookup that needs the parent row the operator
// did not choose.
func fixMatchLookupError(err error) error {
	if errors.Is(err, scrape.ErrLookupParentRequired) {
		return &l10n.Error{Key: l10n.FixMatchParentRequired, Err: clientError(err.Error())}
	}
	return err
}

// setMediaOrdinal stores the manual disc/track ordinal for a Media item
// without a lookup (CORE-3133). The caller must manage the item's Library.
func (h *Handler) setMediaOrdinal(ctx context.Context, scope auth.Scope, req request) (bool, error) {
	// No candidate here, so there is no parent row to key the ordinal to.
	sequence, hasSequence, index, hasIndex, err := ordinalVars(req)
	if err != nil {
		return false, err
	}
	if !hasSequence && !hasIndex {
		return false, clientError("sequence or index is required")
	}
	ordinal := &store.MediaOrdinal{Sequence: sequence, Index: index}
	id := store.MediaID(trimmedVariable(req, "mediaID"))
	if id == "" {
		return false, clientError("mediaID is required")
	}
	media, err := h.store.Media(ctx, id, scope.LibraryWriteFilter(store.LibraryWriteManager))
	if err != nil {
		return false, clientError("unknown media")
	}
	set, err := h.identify.SetMediaOrdinal(ctx, media.ID, *ordinal, scope.ProfileID)
	if err != nil {
		return false, err
	}
	if set {
		h.logMediaActivity(ctx, scope, store.ActivityMediaFieldLock, media.ID)
	}
	return set, nil
}

func (h *Handler) clearMediaOrdinal(ctx context.Context, scope auth.Scope, req request) (bool, error) {
	media, err := h.fixMatchMedia(ctx, scope, store.MediaID(trimmedVariable(req, "mediaID")))
	if err != nil {
		return false, err
	}
	cleared, err := h.identify.ClearMediaOrdinal(ctx, media.ID)
	if err != nil {
		return false, err
	}
	if cleared {
		h.logMediaActivity(ctx, scope, store.ActivityMediaFieldLock, media.ID)
	}
	return cleared, nil
}

// FixMatchSourceInfo describes a searchable scraper available to this Media.
type FixMatchSourceInfo struct {
	PluginID         string   `json:"pluginID"`
	ScraperID        string   `json:"scraperID"`
	Label            string   `json:"label"`
	SupportsChildren bool     `json:"supportsChildren"`
	ChildLevels      []string `json:"childLevels" graphshape:"nonnull"`
	AcceptsPastedID  bool     `json:"acceptsPastedID"`
	IsDefault        bool     `json:"isDefault"`
}

func (h *Handler) fixMatchSources(ctx context.Context, scope auth.Scope, req request) ([]FixMatchSourceInfo, error) {
	media, err := h.fixMatchMedia(ctx, scope, store.MediaID(trimmedVariable(req, "mediaID")))
	if err != nil {
		return nil, err
	}
	sources := []FixMatchSourceInfo{}
	pluginID, err := h.store.LibraryPluginID(ctx, media.LibraryID)
	if err != nil {
		return nil, err
	}
	if pluginID == "" {
		return sources, nil
	}
	hasCustom := h.identify != nil && h.identify.HasCustomMetadataProvider(pluginID)
	var bundle plugin.Bundle
	hasBundle := false
	if h.plugins != nil {
		bundle, hasBundle = h.plugins.Bundle(plugin.ID(pluginID))
	}
	if !hasBundle && !hasCustom {
		return sources, nil
	}
	current, _, err := h.store.MediaMetadataProvenance(ctx, media.ID)
	if err != nil {
		return nil, err
	}
	var class string
	if hasBundle {
		class, err = h.fixMatchMediaClass(ctx, media.ID, bundle)
		if err != nil {
			return nil, err
		}
	}
	defaultIndex, classIndex := -1, -1
	for _, scraper := range bundle.Scrapers {
		if scraper.SearchTemplate == "" || plugin.LocalFileScraperKind(scraper.Kind) {
			continue
		}
		label := scraper.DisplayName.Resolve("")
		if label == "" {
			label = scraper.ID
		}
		levels := make([]string, len(scraper.Children))
		for i, listing := range scraper.Children {
			levels[i] = listing.Level
		}
		source := FixMatchSourceInfo{
			PluginID:         pluginID,
			ScraperID:        scraper.ID,
			Label:            label,
			SupportsChildren: len(levels) > 0,
			ChildLevels:      levels,
			AcceptsPastedID:  scraper.LookupTemplate != "" || len(scraper.LookupByIDTemplate) != 0,
		}
		if current.PluginID == pluginID && current.ScraperID == scraper.ID {
			defaultIndex = len(sources)
		}
		if classIndex < 0 && class != "" && scraperImpliedClass(scraper) == class {
			classIndex = len(sources)
		}
		sources = append(sources, source)
	}
	if hasCustom && !slices.ContainsFunc(sources, func(s FixMatchSourceInfo) bool {
		return s.ScraperID == identify.DefaultCustomMetadataScraperID
	}) {
		label := bundle.DisplayName.Resolve("")
		if label == "" {
			label = pluginID
		}
		if current.PluginID == pluginID && current.ScraperID == identify.DefaultCustomMetadataScraperID {
			defaultIndex = len(sources)
		}
		sources = append(sources, FixMatchSourceInfo{
			PluginID:        pluginID,
			ScraperID:       identify.DefaultCustomMetadataScraperID,
			Label:           label,
			ChildLevels:     []string{},
			AcceptsPastedID: true,
		})
	}
	if len(sources) == 0 {
		return sources, nil
	}
	// The remembered match's scraper leads; without one, the first scraper
	// for the item's parsed class does, so an item parsed as a series child
	// opens on that class's source rather than the bundle's first scraper
	// (CORE-3866).
	if defaultIndex < 0 {
		defaultIndex = max(classIndex, 0)
	}
	source := sources[defaultIndex]
	source.IsDefault = true
	sources = slices.Insert(slices.Delete(sources, defaultIndex, defaultIndex+1), 0, source)
	return sources, nil
}

// fixMatchMediaClass is the item's parsed class (the Media field a scraper's
// implied class is written to), or "" when the bundle declares none or the
// item has no value.
func (h *Handler) fixMatchMediaClass(ctx context.Context, mediaID store.MediaID, bundle plugin.Bundle) (string, error) {
	field := ""
	for _, scraper := range bundle.Scrapers {
		key := "media.class"
		if _, ok := scraper.ImpliedMediaFields[key]; !ok {
			key = "class"
		}
		if _, ok := scraper.ImpliedMediaFields[key]; !ok {
			continue
		}
		if route, err := plugin.ClassifyMediaFieldKey(key, bundle.MediaFieldTypes()); err == nil {
			field = route.MediaField
			break
		}
	}
	if field == "" {
		return "", nil
	}
	values, err := h.store.MediaCardFieldValues(ctx, []store.MediaID{mediaID}, []string{field})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(values[mediaID][field].Text), nil
}

// FixMatchCurrentInfo pairs the applied candidate with the item's stored title and year.
type FixMatchCurrentInfo struct {
	PluginID    string `json:"pluginID"`
	ScraperID   string `json:"scraperID"`
	CandidateID string `json:"candidateID"`
	Title       string `json:"title"`
	Year        int    `json:"year"`
}

func (h *Handler) fixMatchCurrent(ctx context.Context, scope auth.Scope, req request) (*FixMatchCurrentInfo, error) {
	media, err := h.fixMatchMedia(ctx, scope, store.MediaID(trimmedVariable(req, "mediaID")))
	if err != nil {
		return nil, err
	}
	current, found, err := h.store.MediaMetadataProvenance(ctx, media.ID)
	if err != nil || !found {
		return nil, err
	}
	return &FixMatchCurrentInfo{
		PluginID: current.PluginID, ScraperID: current.ScraperID, CandidateID: current.CandidateID,
		Title: media.Title, Year: media.Year,
	}, nil
}

func (h *Handler) fixMatchMedia(ctx context.Context, scope auth.Scope, mediaID store.MediaID) (store.Media, error) {
	if mediaID == "" {
		return store.Media{}, clientError("mediaID is required")
	}
	media, err := h.store.Media(ctx, mediaID, scope.LibraryFilter())
	if err != nil {
		return store.Media{}, clientError("unknown media")
	}
	// An encrypted Library's Media is served from its own plane: provenance,
	// locks, ordinals, revisions and the fix-match commit all resolve the
	// Media's plane, and a sealed plane hides the Media above (CORE-3511).
	return media, nil
}

func (h *Handler) associateImportUnmatchedRecord(ctx context.Context, scope auth.Scope, mediaID, recordID, importRunID string) (MediaInfo, error) {
	if !scope.Revealed {
		return MediaInfo{}, clientError("unknown unmatched record")
	}
	filter := scope.LibraryFilter()
	if _, err := h.fixMatchMedia(ctx, scope, store.MediaID(mediaID)); err != nil {
		return MediaInfo{}, err
	}
	ok, err := h.store.AssociateImportUnmatchedRecord(ctx, recordID, importRunID, store.MediaID(mediaID), filter, time.Now().UTC())
	if err != nil {
		return MediaInfo{}, err
	}
	if !ok {
		return MediaInfo{}, clientError("unknown unmatched record")
	}
	media, err := h.store.Media(ctx, store.MediaID(mediaID), filter)
	if err != nil {
		return MediaInfo{}, clientError("unknown media")
	}
	return h.mediaInfo(ctx, scope, media)
}

// FixMatchCandidateInfo is one SCORED Fix-Match candidate on the wire
// (METAPARITY-4, ADR-0068 §A). NGAUDIT-C4's identifySearch returns a bare pick
// list; parity needs the operator to see, per candidate, how confident the
// plugin's scorer is, which source produced it, and — when it is not the
// obvious answer — the shape word saying why. Confidence/Threshold/Reason are
// the scorer's own verdict, never re-derived here.
type FixMatchCandidateInfo struct {
	ID      string            `json:"id"`
	Title   string            `json:"title"`
	Summary string            `json:"summary,omitempty"`
	Year    int               `json:"year,omitempty"`
	Artwork map[string]string `json:"artwork,omitempty"`
	// PluginID/ScraperID are the "why this candidate" source attribution: which
	// plugin's scraper produced the row. Species lives in the id (invariant #1).
	PluginID   string  `json:"pluginID"`
	ScraperID  string  `json:"scraperID"`
	Confidence float64 `json:"confidence"`
	Threshold  float64 `json:"threshold"`
	// Scored is false when the plugin registered no MatchScorer — Confidence and
	// Threshold are then meaningless and the Console must not render them as 0%.
	Scored bool `json:"scored"`
	// Reason is "" when the candidate clears the threshold unambiguously;
	// otherwise the taxonomy shape word ("below-threshold" | "ambiguous" |
	// "unscored") that explains why it is not the automatic answer.
	Reason string `json:"reason,omitempty"`
}

// fixMatchCandidates runs the scraper search and returns the candidates SCORED
// against the operator's query, best first. It is the read the
// Fix-Match panel uses in place of the bare identifySearch list. Reveal-and-
// Library gated on mediaID exactly like identifySearch — a hidden item's
// fingerprints must not seed an outbound query.
func (h *Handler) fixMatchCandidates(ctx context.Context, scope auth.Scope, req request) ([]FixMatchCandidateInfo, error) {
	pluginID := pluginIDVariable(req)
	scraperID := trimmedVariable(req, "scraperID")
	mediaID := trimmedVariable(req, "mediaID")
	query, err := boundedSearchQuery(stringVar(req, "query"))
	if err != nil {
		return nil, err
	}
	if pluginID == "" || scraperID == "" {
		return nil, clientError("pluginID and scraperID are required")
	}
	if query == "" && mediaID == "" {
		return nil, clientError("query or mediaID is required")
	}
	year, err := optionalInt(req, "year")
	if err != nil {
		return nil, err
	}
	parsed := identify.ParsedMedia{Title: query}
	if year != nil {
		if *year <= 0 {
			return nil, clientError("year must be positive")
		}
		parsed.Year = *year
	}
	var libraryID store.LibraryID
	if mediaID != "" {
		media, err := h.fixMatchMedia(ctx, scope, store.MediaID(mediaID))
		if err != nil {
			return nil, err
		}
		libraryID = media.LibraryID
	}
	ctx = wasmrt.WithProfileID(ctx, string(scope.ProfileID))
	candidates, err := h.identify.SearchYear(ctx, pluginID, scraperID, query, store.MediaID(mediaID), parsed.Year)
	if err != nil {
		return nil, err
	}
	return h.scoreFixMatchCandidates(ctx, libraryID, pluginID, scraperID, parsed, candidates), nil
}

func (h *Handler) fixMatchChildren(ctx context.Context, scope auth.Scope, req request) ([]scrape.ChildRow, error) {
	if _, err := h.fixMatchMedia(ctx, scope, store.MediaID(trimmedVariable(req, "mediaID"))); err != nil {
		return nil, err
	}
	v := newVars(req)
	candidateID, _ := v.String("candidateID")
	parent, hasParent := v.String("parentKey")
	if err := v.Err(); err != nil {
		return nil, err
	}
	level, err := optionalInt(req, "level")
	if err != nil {
		return nil, err
	}
	var parentKey *string
	if hasParent {
		parentKey = &parent
	}
	var levelNumber int
	if level != nil {
		levelNumber = *level
	}
	rows, err := h.identify.ListChildren(ctx, pluginIDVariable(req), trimmedVariable(req, "scraperID"), candidateID, levelNumber, parentKey)
	return rows, fixMatchChildError(err)
}

func fixMatchChildError(err error) error {
	var key l10n.Key
	switch err {
	case scrape.ErrNoChildListing:
		key = l10n.FixMatchNoChildListing
	case scrape.ErrNoSuchChildLevel:
		key = l10n.FixMatchNoChildLevel
	case scrape.ErrChildCandidate:
		key = l10n.FixMatchInvalidCandidate
	case scrape.ErrChildParentExtra:
		key = l10n.FixMatchExtraParent
	case scrape.ErrChildParentMissing:
		key = l10n.FixMatchMissingParent
	case scrape.ErrChildParentKey:
		key = l10n.FixMatchInvalidParent
	case scrape.ErrChildParentRow:
		key = l10n.FixMatchUnknownParent
	case scrape.ErrChildParentAmbig:
		key = l10n.FixMatchAmbiguousParent
	case scrape.ErrChildOrdinal:
		key = l10n.FixMatchInvalidParentOrdinal
	default:
		return err
	}
	return &l10n.Error{Key: key, Err: clientError(err.Error())}
}

// scoreFixMatchCandidates scores every candidate against the operator's query
// (and year, when given) as the parsed guess, orders them best-first, and stamps each with its taxonomy
// reason. The tie rule mirrors identify.bestCandidate's fail-closed posture: a
// top score shared by two or more candidates is "ambiguous", so the Console
// never presents a coin-flip as a confident answer.
func (h *Handler) scoreFixMatchCandidates(ctx context.Context, libraryID store.LibraryID, pluginID, scraperID string, parsed identify.ParsedMedia, candidates []identify.Candidate) []FixMatchCandidateInfo {
	decisions := make([]identify.MatchDecision, len(candidates))
	for i, candidate := range candidates {
		decisions[i] = h.identify.ScoreMatchWithLibrary(ctx, libraryID, pluginID, candidate, parsed)
	}
	order := make([]int, len(candidates))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return decisions[order[a]].Score > decisions[order[b]].Score
	})
	out := make([]FixMatchCandidateInfo, 0, len(order))
	for rank, index := range order {
		candidate, decision := candidates[index], decisions[index]
		out = append(out, FixMatchCandidateInfo{
			ID:         candidate.ID,
			Title:      candidate.Title,
			Summary:    candidate.Summary,
			Year:       candidate.Year,
			Artwork:    candidate.Artwork,
			PluginID:   pluginID,
			ScraperID:  scraperID,
			Confidence: decision.Score,
			Threshold:  decision.Threshold,
			Scored:     decision.Scored,
			Reason:     candidateReason(decision, rank == 0 && !tiedAtTop(decisions, order)),
		})
	}
	return out
}

// tiedAtTop reports whether the two best-scoring candidates share a score — the
// ADR-0068 fail-closed ambiguity the pipeline refuses to auto-apply.
func tiedAtTop(decisions []identify.MatchDecision, order []int) bool {
	return len(order) > 1 && decisions[order[0]].Score == decisions[order[1]].Score
}

// candidateReason names why one candidate is not the automatic answer, or ""
// when it is: the sole candidate at or above its plugin's threshold.
func candidateReason(decision identify.MatchDecision, soleTop bool) string {
	switch {
	case !decision.Scored:
		return candidateReasonUnscored
	case decision.Score < decision.Threshold:
		return store.UnmatchedReasonBelowThreshold
	case !soleTop:
		return store.UnmatchedReasonAmbiguous
	}
	return ""
}

// identifyLookup fetches ONE candidate by its scraper-native id, without writing
// (METAPARITY-4 paste-an-id). The operator who already knows the external id —
// pasted from the provider — skips the search entirely; the fetched candidate
// then flows through the same preview-then-apply path as a searched one. Read-
// only and reveal-gated on the optional mediaID like identifySearch.
func (h *Handler) identifyLookup(ctx context.Context, scope auth.Scope, req request) (IdentifyCandidate, error) {
	pluginID := pluginIDVariable(req)
	scraperID := trimmedVariable(req, "scraperID")
	candidateID := trimmedVariable(req, "candidateID")
	mediaID := trimmedVariable(req, "mediaID")
	if pluginID == "" || scraperID == "" || candidateID == "" {
		return IdentifyCandidate{}, clientError("pluginID, scraperID, and candidateID are required")
	}
	if mediaID != "" {
		if _, err := h.store.Media(ctx, store.MediaID(mediaID), scope.LibraryFilter()); err != nil {
			return IdentifyCandidate{}, clientError("unknown media")
		}
	}
	ctx = wasmrt.WithProfileID(ctx, string(scope.ProfileID))
	candidate, err := h.identify.Lookup(ctx, pluginID, scraperID, candidateID, store.MediaID(mediaID))
	if err != nil {
		return IdentifyCandidate{}, err
	}
	return IdentifyCandidate{
		ID:      candidate.ID,
		Title:   candidate.Title,
		Summary: candidate.Summary,
		Year:    candidate.Year,
		Artwork: candidate.Artwork,
	}, nil
}

// FixMatchFieldDiff is one field's before/after in the preview-before-apply diff.
// Field is the shape-named core metadata field; Current is what
// the Media row holds today and Proposed is what applying the candidate would
// write. Both are rendered as text so the Console needs no per-field typing.
type FixMatchFieldDiff struct {
	Field    string `json:"field"`
	Current  string `json:"current"`
	Proposed string `json:"proposed"`
	Changed  bool   `json:"changed"`
}

// fixMatchPreview shows what applying a candidate WOULD change, writing nothing.
// It looks the candidate up through the same engine path Apply
// uses and diffs the three core descriptive fields Apply writes onto the Media
// row (title/summary/year, identify.Apply). A field the candidate does not carry
// is reported unchanged rather than as a proposed blanking — Apply skips absent
// fields, so the preview must too or it would promise a deletion that never
// happens. Manager-gated and reveal-and-Library filtered like fixMatch itself.
func (h *Handler) fixMatchPreview(ctx context.Context, scope auth.Scope, req request) ([]FixMatchFieldDiff, error) {
	mediaID := trimmedVariable(req, "mediaID")
	pluginID := pluginIDVariable(req)
	scraperID := trimmedVariable(req, "scraperID")
	candidateID := trimmedVariable(req, "candidateID")
	if mediaID == "" || pluginID == "" || scraperID == "" || candidateID == "" {
		return nil, clientError("mediaID, pluginID, scraperID, and candidateID are required")
	}
	media, err := h.fixMatchMedia(ctx, scope, store.MediaID(mediaID))
	if err != nil {
		return nil, err
	}
	ordinal, err := fixMatchOrdinal(req)
	if err != nil {
		return nil, err
	}
	// clearLocks mirrors fixMatch so the preview runs the lookup Apply will run,
	// including a same-candidate Apply that clears the operator ordinal.
	vars := newVars(req)
	clearLocks, _ := vars.StringList("clearLocks", "strings")
	if err := vars.Err(); err != nil {
		return nil, err
	}
	if ordinal != nil && ordinal.Parent != "" {
		if err := h.verifyParentOrdinal(ctx, pluginID, scraperID, candidateID, *ordinal); err != nil {
			return nil, err
		}
	}
	ctx = wasmrt.WithProfileID(ctx, string(scope.ProfileID))
	candidate, title, err := h.identify.PreviewLookup(ctx, pluginID, scraperID, candidateID, media.ID, clearLocks, ordinal)
	if err != nil {
		return nil, fixMatchLookupError(err)
	}
	// A field a sidecar locks keeps its value whatever the candidate says:
	// Apply cannot clear that lock, so the preview proposes no change.
	locks, err := h.store.MediaFieldLocks(ctx, media.ID, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	diffs := []FixMatchFieldDiff{
		fieldDiff("title", media.Title, title),
		fieldDiff("summary", media.Summary, candidate.Summary),
		fieldDiff("year", yearText(media.Year), yearText(candidate.Year)),
	}
	for _, lock := range locks {
		if !lock.Local {
			continue
		}
		for i := range diffs {
			if diffs[i].Field == lock.Field {
				diffs[i] = fieldDiff(lock.Field, diffs[i].Current, "")
			}
		}
	}
	return diffs, nil
}

// FixMatchLockedFieldInfo carries a manually locked value alongside the preview.
type FixMatchLockedFieldInfo struct {
	Field string `json:"field"`
	Value string `json:"value"`
}

func (h *Handler) fixMatchLockedFields(ctx context.Context, scope auth.Scope, req request) ([]FixMatchLockedFieldInfo, error) {
	media, err := h.fixMatchMedia(ctx, scope, store.MediaID(trimmedVariable(req, "mediaID")))
	if err != nil {
		return nil, err
	}
	res, err := h.fixMatchLockTargets(ctx, scope, req, media, false)
	return res.targets, err
}

type fixMatchTargetsResult struct {
	targets          []FixMatchLockedFieldInfo
	locks            []store.MediaFieldLock
	relations        []store.MediaRelationLock
	ordinal          *store.MediaOrdinal
	localFields      map[string]bool
	provenanceFields map[string]bool
	artworkSlots     map[string]string
	relationTargets  map[string]store.MediaRelationLink
}

func fixMatchRelationTarget(relation string, fromEntityID store.EntityID) string {
	return "relation:" + url.QueryEscape(relation) + ":" + url.QueryEscape(string(fromEntityID))
}

func (h *Handler) isMediaArtworkLocked(id store.MediaID, slot string) bool {
	type lockChecker interface {
		IsArtworkLocked(store.MediaID, string) bool
	}
	for _, candidate := range []any{h.artwork, h.candidateImport} {
		if checker, ok := candidate.(lockChecker); ok && checker.IsArtworkLocked(id, slot) {
			return true
		}
	}
	if h.identify != nil && h.identify.IsArtworkLocked(id, slot) {
		return true
	}
	return false
}

// fixMatchLockTargets lists the manual (and when all is true, local, artwork
// and relation) locks a Fix Match may keep or clear, with their current values,
// plus the item's locks and operator ordinal as read. With all set, a lock whose
// value cannot be rendered is still listed (with no value), so a plan
// enumerates every decision it needs.
func (h *Handler) fixMatchLockTargets(ctx context.Context, scope auth.Scope, req request, media store.Media, all bool) (fixMatchTargetsResult, error) {
	filter := scope.LibraryFilter()
	locks, err := h.store.MediaFieldLocks(ctx, media.ID, filter)
	if err != nil {
		return fixMatchTargetsResult{}, err
	}
	fields := []FixMatchLockedFieldInfo{}
	ordinal, err := h.store.MediaOperatorOrdinal(ctx, media.ID)
	if err != nil {
		return fixMatchTargetsResult{}, err
	}
	if ordinal != nil {
		value := strconv.Itoa(ordinal.Index)
		if ordinal.Sequence != "" {
			value = ordinal.Sequence + " / " + value
		}
		fields = append(fields, FixMatchLockedFieldInfo{Field: store.MediaOrdinalLockField, Value: value})
	}
	res := fixMatchTargetsResult{
		locks:            locks,
		ordinal:          ordinal,
		localFields:      map[string]bool{},
		provenanceFields: map[string]bool{},
		artworkSlots:     map[string]string{},
		relationTargets:  map[string]store.MediaRelationLink{},
	}
	seenArtwork := map[string]bool{}
	var pluginValues map[string]string
	for _, lock := range locks {
		// fixMatchLockedFields (all=false) lifts only manual locks; planned mode
		// (all=true) enumerates both manual and local locks.
		if !lock.Locked || (!all && lock.Local) || (ordinal != nil && lock.Field == store.MediaOrdinalLockField) {
			continue
		}
		res.provenanceFields[lock.Field] = true
		if lock.Local {
			res.localFields[lock.Field] = true
		}
		var value string
		if slot, isArtwork := artworkSlotForLockField(lock.Field); isArtwork {
			res.artworkSlots[lock.Field] = slot
			seenArtwork[slot] = true
			value = h.mediaArtworkSlots(media.ID)[slot]
		} else {
			switch lock.Field {
			case "title":
				value = media.Title
			case "summary":
				value = media.Summary
			case "year":
				value = yearText(media.Year)
			case "sortTitle":
				value, err = h.store.MediaSortTitle(ctx, media.ID, filter)
				if err != nil {
					return fixMatchTargetsResult{}, err
				}
			default:
				if pluginValues == nil {
					stored, err := h.mediaFieldsQuery(ctx, scope, req)
					if err != nil {
						return fixMatchTargetsResult{}, err
					}
					pluginValues = make(map[string]string, len(stored))
					for _, field := range stored {
						pluginValues[field.Name] = field.Value
					}
				}
				var ok bool
				value, ok = pluginValues[lock.Field]
				if !ok && !all {
					continue
				}
			}
		}
		fields = append(fields, FixMatchLockedFieldInfo{Field: lock.Field, Value: value})
	}
	if all {
		for _, slot := range artwork.KnownSlots {
			if seenArtwork[slot] || !h.isMediaArtworkLocked(media.ID, slot) {
				continue
			}
			target := store.ArtworkLockField(slot)
			res.artworkSlots[target] = slot
			fields = append(fields, FixMatchLockedFieldInfo{Field: target, Value: h.mediaArtworkSlots(media.ID)[slot]})
		}
		relations, err := h.store.MediaRelationLocks(ctx, media.ID, filter)
		if err != nil {
			return fixMatchTargetsResult{}, err
		}
		res.relations = relations
		for _, rel := range relations {
			target := fixMatchRelationTarget(rel.Relation, rel.FromEntityID)
			res.relationTargets[target] = store.MediaRelationLink{FromEntityID: rel.FromEntityID, Name: rel.Relation}
			fields = append(fields, FixMatchLockedFieldInfo{Field: target, Value: rel.Relation + ": " + rel.EntityTitle})
		}
	}
	res.targets = fields
	return res, nil
}

// fieldDiff pairs one field's current and proposed text. An empty proposal is
// "no value carried", so it reports the current value unchanged.
func fieldDiff(field, current, proposed string) FixMatchFieldDiff {
	if proposed == "" {
		return FixMatchFieldDiff{Field: field, Current: current, Proposed: current}
	}
	return FixMatchFieldDiff{Field: field, Current: current, Proposed: proposed, Changed: proposed != current}
}

// yearText renders a year for the diff; the zero year is "no year", not "0".
func yearText(year int) string {
	if year == 0 {
		return ""
	}
	return strconv.Itoa(year)
}

// fixMatchPlanMaxDecisions bounds one plan's keep-or-clear decisions. A plan
// that would need more fails closed instead of truncating.
const fixMatchPlanMaxDecisions = 256

// fixMatchPlanTokenPrefix versions the plan token's canonical form.
const fixMatchPlanTokenPrefix = "fmp1."

const (
	errFixMatchPlanStale       = clientError("the Fix Match plan is stale; plan it again")
	errFixMatchPlanTooLarge    = clientError("the Fix Match plan needs more than 256 decisions")
	errFixMatchTooManyChanges  = clientError("the Fix Match exceeds 1024 changes")
	errFixMatchPlanToken       = clientError("planToken is not a Fix Match plan token")
	errFixMatchPlanRequestID   = clientError("requestID is required with planToken")
	errFixMatchPlanDecisions   = clientError("decide keep or clear exactly once for every planned field")
	errFixMatchKeepLocksNoPlan = clientError("keepLocks needs a planToken")
	errFixMatchPlanRequired    = clientError("a Fix Match plan is required when locked fields, relations, artwork, or ordinal must be kept or cleared")
)

// FixMatchPlanInfo is a Fix Match plan: the token that binds the candidate,
// the requested ordinal and the item's current identification state, and the
// manually locked fields the apply must keep or clear, each exactly once.
type FixMatchPlanInfo struct {
	PlanToken string                    `json:"planToken"`
	Decisions []FixMatchLockedFieldInfo `json:"decisions"`
}

// fixMatchPlanIntent is the operator's planned candidate and ordinal.
type fixMatchPlanIntent struct {
	MediaID, PluginID, ScraperID, CandidateID string
	Ordinal                                   *store.MediaOrdinal
}

func fixMatchPlanIntentFrom(req request) (fixMatchPlanIntent, error) {
	intent := fixMatchPlanIntent{
		MediaID:     trimmedVariable(req, "mediaID"),
		PluginID:    pluginIDVariable(req),
		ScraperID:   trimmedVariable(req, "scraperID"),
		CandidateID: trimmedVariable(req, "candidateID"),
	}
	if intent.MediaID == "" || intent.PluginID == "" || intent.ScraperID == "" || intent.CandidateID == "" {
		return fixMatchPlanIntent{}, clientError("mediaID, pluginID, scraperID, and candidateID are required")
	}
	ordinal, err := fixMatchOrdinal(req)
	if err != nil {
		return fixMatchPlanIntent{}, err
	}
	intent.Ordinal = ordinal
	return intent, nil
}

// fixMatchPlan plans a Fix Match without writing: it lists every manually
// locked field the apply must keep or clear and issues a token over the
// candidate, the requested ordinal and the item's current state. Any change
// to that state before the apply stales the token (CORE-0707).
func (h *Handler) fixMatchPlan(ctx context.Context, scope auth.Scope, req request) (FixMatchPlanInfo, error) {
	intent, err := fixMatchPlanIntentFrom(req)
	if err != nil {
		return FixMatchPlanInfo{}, err
	}
	if _, err := h.fixMatchMedia(ctx, scope, store.MediaID(intent.MediaID)); err != nil {
		return FixMatchPlanInfo{}, err
	}
	plan, err := h.computeFixMatchPlan(ctx, scope, req, intent)
	return plan.FixMatchPlanInfo, err
}

// computeFixMatchPlan reads the item's current state and derives its plan.
// The token is a digest of a canonical encoding of everything the plan's
// decisions depend on: the intent, the item's descriptive fields, every
// lock, relation, artwork lock, the operator ordinal, each decision target's
// value and the latest identification revision. It binds local state only, so
// a provider changing its record between plan and apply does not stale the plan.
// fixMatchPlan is a computed plan plus the store state it binds, which the
// apply hands to the commit for its in-transaction compare.
type fixMatchPlan struct {
	FixMatchPlanInfo
	state            string
	localFields      map[string]bool
	provenanceFields map[string]bool
	artworkSlots     map[string]string
	relationTargets  map[string]store.MediaRelationLink
}

func (h *Handler) computeFixMatchPlan(ctx context.Context, scope auth.Scope, req request, intent fixMatchPlanIntent) (fixMatchPlan, error) {
	media, err := h.store.Media(ctx, store.MediaID(intent.MediaID), scope.LibraryFilter())
	if err != nil {
		return fixMatchPlan{}, clientError("unknown media")
	}
	targetRes, err := h.fixMatchLockTargets(ctx, scope, req, media, true)
	if err != nil {
		return fixMatchPlan{}, err
	}
	if len(targetRes.targets) > fixMatchPlanMaxDecisions {
		return fixMatchPlan{}, errFixMatchPlanTooLarge
	}
	state, err := h.store.MediaIdentificationState(ctx, media.ID, scope.LibraryFilter())
	if err != nil {
		return fixMatchPlan{}, err
	}
	sortedLocks := slices.Clone(targetRes.locks)
	slices.SortFunc(sortedLocks, func(a, b store.MediaFieldLock) int { return strings.Compare(a.Field, b.Field) })
	payload, err := json.Marshal(struct {
		Intent          fixMatchPlanIntent
		Title, Summary  string
		Year            int
		Locks           []store.MediaFieldLock
		Relations       []store.MediaRelationLock
		OperatorOrdinal *store.MediaOrdinal
		Targets         []FixMatchLockedFieldInfo
		State           string
	}{intent, media.Title, media.Summary, media.Year, sortedLocks, targetRes.relations, targetRes.ordinal, targetRes.targets, state})
	if err != nil {
		return fixMatchPlan{}, err
	}
	sum := sha256.Sum256(payload)
	return fixMatchPlan{
		FixMatchPlanInfo: FixMatchPlanInfo{PlanToken: fixMatchPlanTokenPrefix + hex.EncodeToString(sum[:]), Decisions: targetRes.targets},
		state:            state,
		localFields:      targetRes.localFields,
		provenanceFields: targetRes.provenanceFields,
		artworkSlots:     targetRes.artworkSlots,
		relationTargets:  targetRes.relationTargets,
	}, nil
}

// fixMatchLegacyApply allows an unplanned legacy fixMatch only when the
// recomputed plan needs zero decisions, failing closed otherwise while still
// binding ExpectState against racing writers.
func (h *Handler) fixMatchLegacyApply(scope auth.Scope, req request) (func(context.Context, *identify.FixMatchRequest) (string, error), error) {
	intent, err := fixMatchPlanIntentFrom(req)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, _ *identify.FixMatchRequest) (string, error) {
		plan, err := h.computeFixMatchPlan(ctx, scope, req, intent)
		if errors.Is(err, errFixMatchPlanTooLarge) || (err == nil && len(plan.Decisions) > 0) {
			return "", errFixMatchPlanRequired
		}
		if err != nil {
			return "", err
		}
		return plan.state, nil
	}, nil
}

// fixMatchPlannedApply validates a planned apply's arguments and returns the
// check the identify write runs under the Media's lock: recompute the plan,
// refuse a stale token, then require exactly one keep-or-clear decision per
// planned field. The check runs only after a replayed requestID is ruled out,
// so an identical retry of a committed apply still replays.
func (h *Handler) fixMatchPlannedApply(scope auth.Scope, req request, planToken, requestID string, keepLocks, clearLocks []string) (func(context.Context, *identify.FixMatchRequest) (string, error), error) {
	if len(planToken) != len(fixMatchPlanTokenPrefix)+sha256.Size*2 || !strings.HasPrefix(planToken, fixMatchPlanTokenPrefix) {
		return nil, errFixMatchPlanToken
	}
	if requestID == "" {
		return nil, errFixMatchPlanRequestID
	}
	decided := make(map[string]bool, len(keepLocks)+len(clearLocks))
	for _, field := range slices.Concat(keepLocks, clearLocks) {
		if decided[field] || len(decided) >= fixMatchPlanMaxDecisions {
			return nil, errFixMatchPlanDecisions
		}
		decided[field] = true
	}
	intent, err := fixMatchPlanIntentFrom(req)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, fixReq *identify.FixMatchRequest) (string, error) {
		plan, err := h.computeFixMatchPlan(ctx, scope, req, intent)
		if errors.Is(err, errFixMatchPlanTooLarge) || (err == nil && plan.PlanToken != planToken) {
			return "", errFixMatchPlanStale
		}
		if err != nil {
			return "", err
		}
		if len(plan.Decisions) != len(decided) {
			return "", errFixMatchPlanDecisions
		}
		for _, target := range plan.Decisions {
			if !decided[target.Field] {
				return "", errFixMatchPlanDecisions
			}
		}
		var clearFieldLocks []string
		var clearLocalLocks []string
		var clearRelations []store.MediaRelationLink
		var clearArtworkSlots []string
		for _, target := range clearLocks {
			if rel, ok := plan.relationTargets[target]; ok {
				clearRelations = append(clearRelations, rel)
				continue
			}
			if slot, ok := plan.artworkSlots[target]; ok {
				clearArtworkSlots = append(clearArtworkSlots, slot)
			}
			if plan.localFields[target] {
				clearLocalLocks = append(clearLocalLocks, target)
				continue
			}
			if _, ok := plan.artworkSlots[target]; ok && !plan.provenanceFields[target] {
				continue
			}
			clearFieldLocks = append(clearFieldLocks, target)
		}
		fixReq.SetResolvedClears(clearFieldLocks, clearLocalLocks, clearRelations, clearArtworkSlots)
		return plan.state, nil
	}, nil
}
