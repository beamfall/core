package graph

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// METAPARITY-6/7 (ADR-0068 §A) graph half of the Media-INDEPENDENT Unmatched
// Record inbox: read the pending records, create a hand-authored no-match Media
// from one, and manage the three independently-resettable suppression scopes.
// Resolver bodies live here rather than in graph_identify.go, which owns the
// Media-KEYED scan queue — the two inboxes have different identities.

// UnmatchedRecordInfo is one pending Media-independent Unmatched Record on the
// wire. Generic shape (invariant #1): origin and failureReason are shape words;
// importerID carries the species. sourceHandle is display context — a path or an
// external-id summary — never a durable identity.
type UnmatchedRecordInfo struct {
	ID             string  `json:"id"`
	Origin         string  `json:"origin"`
	LibraryID      string  `json:"libraryID,omitempty"`
	MediaID        string  `json:"mediaID,omitempty"`
	ImportRunID    string  `json:"importRunID,omitempty"`
	ImporterID     string  `json:"importerID,omitempty"`
	SourceHandle   string  `json:"sourceHandle,omitempty"`
	CandidateID    string  `json:"candidateID,omitempty"`
	CandidateTitle string  `json:"candidateTitle,omitempty"`
	Confidence     float64 `json:"confidence"`
	FailureReason  string  `json:"failureReason,omitempty"`
	QueuedAt       string  `json:"queuedAt,omitempty"`
}

// unmatchedRecords lists the pending Media-independent records the caller may
// see. The store read applies the reveal-and-Library filter and fails closed on
// Library-less (operator-global) records, so this resolver adds no visibility
// logic of its own.
func (h *Handler) unmatchedRecords(ctx context.Context, scope auth.Scope, req request) ([]UnmatchedRecordInfo, error) {
	filter := scope.LibraryFilter()
	var records []store.UnmatchedRecord
	var err error
	if recordID := trimmedVariable(req, "recordID"); recordID != "" {
		var record store.UnmatchedRecord
		record, err = h.store.UnmatchedRecordByID(ctx, recordID, filter)
		if errors.Is(err, store.ErrUnmatchedRecordNotFound) || (err == nil && !record.ResolvedAt.IsZero()) {
			return []UnmatchedRecordInfo{}, nil
		}
		records = []store.UnmatchedRecord{record}
	} else {
		records, err = h.store.UnmatchedRecords(ctx, filter)
	}
	if err != nil {
		return nil, err
	}
	out := make([]UnmatchedRecordInfo, 0, len(records))
	for _, record := range records {
		info := UnmatchedRecordInfo{
			ID:             record.ID,
			Origin:         record.Origin,
			LibraryID:      string(record.LibraryID),
			MediaID:        string(record.MediaID),
			ImportRunID:    record.ImportRunID,
			ImporterID:     record.ImporterID,
			SourceHandle:   record.SourceHandle,
			CandidateID:    record.CandidateID,
			CandidateTitle: record.CandidateTitle,
			Confidence:     record.Confidence,
			FailureReason:  record.FailureReason,
		}
		if !record.QueuedAt.IsZero() {
			info.QueuedAt = record.QueuedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, info)
	}
	return out, nil
}

// createMediaFromUnmatched is METAPARITY-6's associate-vs-CREATE half: the
// operator decided no provider candidate is right and typed the identity
// themselves, so a normal browsable/playable Media is created with hand-entered
// title/year, the file the record pointed at, and NO external ID — Beamfall must
// never imply it found or requires a provider identifier for this Media.
//
// The record is then resolved so it leaves the review inbox. Ordering is
// deliberate: the Media ID is derived, so a retry after a failed resolve lands
// on the SAME Media rather than forking a duplicate, and a failure anywhere
// leaves the record OPEN rather than half-resolved. Manager-gated; the target
// Library must be visible to the caller, which is what rejects a cross-Library
// create.
func (h *Handler) createMediaFromUnmatched(ctx context.Context, scope auth.Scope, req request) (MediaInfo, error) {
	recordID := trimmedVariable(req, "recordID")
	libraryID := trimmedVariable(req, "libraryID")
	title := trimmedVariable(req, "title")
	if recordID == "" || libraryID == "" || title == "" {
		return MediaInfo{}, clientError("recordID, libraryID, and title are required")
	}
	return h.createMediaFromUnmatchedInput(ctx, scope, recordID, libraryID, title, nonNegativeIntVar(req, "year"), nil)
}

// CreateMediaFromUnmatchedArtwork is the multipart HTTP seam for the approved
// create-Media form. The HTTP boundary validates the image bytes and manager
// session first; this method preserves the GraphQL resolver's visibility,
// idempotency, and resolve-last ordering while placing the upload in the normal
// poster candidate/pin pipeline.
func (h *Handler) CreateMediaFromUnmatchedArtwork(
	ctx context.Context,
	scope auth.Scope,
	recordID, libraryID, title string,
	year int,
	data []byte,
) (string, error) {
	if recordID == "" || libraryID == "" || title == "" || len(data) == 0 {
		return "", clientError("recordID, libraryID, title, and artwork are required")
	}
	media, err := h.createMediaFromUnmatchedInput(ctx, scope, recordID, libraryID, title, year, data)
	if err != nil {
		return "", err
	}
	return media.ID, nil
}

func (h *Handler) createMediaFromUnmatchedInput(
	ctx context.Context,
	scope auth.Scope,
	recordID, libraryID, title string,
	year int,
	artworkData []byte,
) (MediaInfo, error) {
	if _, err := h.visibleUnmatchedRecord(ctx, scope, recordID); err != nil {
		return MediaInfo{}, err
	}
	filter := scope.LibraryFilter()
	// The reveal-and-Library visibility check IS the cross-Library guard: a
	// Library the caller cannot see is indistinguishable from one that does not
	// exist, so an unauthorized create can never be told apart from a typo.
	visible, err := h.store.LibraryVisible(ctx, store.LibraryID(libraryID), filter)
	if err != nil || !visible {
		return MediaInfo{}, clientError("unknown library")
	}
	artworkDigest := ""
	if len(artworkData) > 0 {
		sum := sha256.Sum256(artworkData)
		artworkDigest = hex.EncodeToString(sum[:])
	}
	var beforeFinalize []func(store.MediaID) error
	if len(artworkData) > 0 {
		beforeFinalize = append(beforeFinalize, func(mediaID store.MediaID) error {
			return h.pinUploadedArtwork(ctx, scope, mediaID, store.LibraryID(libraryID), artworkData)
		})
	}
	mediaID, err := h.store.CreateManualMediaFromUnmatched(
		ctx,
		recordID,
		store.LibraryID(libraryID),
		title,
		year,
		artworkDigest,
		time.Now().UTC(),
		beforeFinalize...,
	)
	if err != nil {
		return MediaInfo{}, err
	}
	media, err := h.store.Media(ctx, mediaID, filter)
	if err != nil {
		return MediaInfo{}, clientError("unknown media")
	}
	return h.mediaInfo(ctx, scope, media)
}

func (h *Handler) pinUploadedArtwork(ctx context.Context, scope auth.Scope, mediaID store.MediaID, libraryID store.LibraryID, data []byte) error {
	media, err := h.store.Media(ctx, mediaID, scope.LibraryFilter())
	if err != nil || media.LibraryID != libraryID {
		return clientError("unknown media")
	}
	apply, err := h.prepareUploadedArtwork(ctx, scope, media, artwork.SlotPoster, data, true, scope.LibraryWriteFilter(store.LibraryWriteManager))
	if err != nil {
		return err
	}
	return h.store.ApplyArtworkCandidate(ctx, apply)
}

// visibleUnmatchedRecord resolves one pending record the caller may see. It
// reuses the store's visibility-filtered inbox read rather than adding a second
// filtering rule, so an invisible record is indistinguishable from an unknown
// one — the same fail-closed posture the Media lookups take.
func (h *Handler) visibleUnmatchedRecord(ctx context.Context, scope auth.Scope, recordID string) (store.UnmatchedRecord, error) {
	record, err := h.store.UnmatchedRecordByID(ctx, recordID, scope.LibraryFilter())
	if err != nil {
		if errors.Is(err, store.ErrUnmatchedRecordNotFound) {
			return store.UnmatchedRecord{}, clientError("unknown unmatched record")
		}
		return store.UnmatchedRecord{}, err
	}
	return record, nil
}

// PrepareUploadedArtwork validates a previously-checked upload against its
// visible Media and returns the candidate/file/activity operation for the HTTP
// boundary to execute through store.ApplyArtworkCandidate. The synthetic source
// identity is derived from the bytes, so identical retries converge on the same
// provenance row and are never dereferenced.
//
// Exported so internal/server's multipart upload route can drive it through
// the server.ArtworkImporter structural interface without internal/server
// importing this package — the GraphQL endpoint is deliberately wired into
// internal/server as an opaque http.Handler (docs/architecture/ARCHITECTURE.md
// §4 "no transport leaks").
func (h *Handler) PrepareUploadedArtwork(
	ctx context.Context,
	scope auth.Scope,
	mediaID store.MediaID,
	slot string,
	data []byte,
) (store.ArtworkCandidateApply, error) {
	if mediaID == "" || !artwork.ValidSlot(slot) {
		return store.ArtworkCandidateApply{}, store.ValidationError("mediaID and a known artwork slot are required")
	}
	if len(data) == 0 {
		return store.ArtworkCandidateApply{}, store.ValidationError("artwork data is required")
	}
	if h.candidateImport == nil {
		return store.ArtworkCandidateApply{}, store.ValidationError("artwork upload unavailable")
	}
	media, err := h.store.Media(ctx, mediaID, scope.LibraryFilter())
	if err != nil {
		return store.ArtworkCandidateApply{}, store.ValidationError("unknown media")
	}
	// The upload handler's request-time role check is not enough: the pin
	// commits later, so the write scope is re-resolved under its writer. An
	// upload is the operator's manual pick, so like a pinned candidate it
	// overrides a slot a local sidecar locked against scrapes (CORE-1489).
	return h.prepareUploadedArtwork(ctx, scope, media, slot, data, true, scope.LibraryWriteFilter(store.LibraryWriteManager|store.LibraryWriteAdult))
}

// uploadedCandidateKeeper is the optional ArtworkCandidateImporter extension
// that keeps an uploaded candidate's original bytes and returns them, so the
// candidate can be previewed and pinned again without a network fetch
// (CORE-2937). *artwork.Service satisfies it.
type uploadedCandidateKeeper interface {
	KeepUploadedCandidate(ctx context.Context, id store.MediaID, data []byte) error
	UploadedCandidate(id store.MediaID, sourceURL string) ([]byte, error)
}

// keepUploadedCandidate keeps an upload's original when the importer can. It
// is best effort: the upload itself has already been applied, so a failed keep
// only means a later re-pin asks for the upload again, and it never adds a
// failure point that would roll the applied artwork back.
func (h *Handler) keepUploadedCandidate(ctx context.Context, mediaID store.MediaID, data []byte) {
	keeper, ok := h.candidateImport.(uploadedCandidateKeeper)
	if !ok {
		return
	}
	if err := keeper.KeepUploadedCandidate(ctx, mediaID, data); err != nil {
		slog.Warn("keeping uploaded artwork original failed", "media_id", mediaID, "error", err)
	}
}

// artworkCandidateBytes returns a candidate's image: an upload's kept bytes,
// or the fetched SourceURL for a scraped candidate.
func (h *Handler) artworkCandidateBytes(ctx context.Context, candidate store.ArtworkCandidate, libraryID store.LibraryID) ([]byte, error) {
	if !artwork.IsUploadedSource(candidate.SourceURL) {
		if h.candidateFetch == nil {
			return nil, clientError("artwork candidate pin unavailable")
		}
		return h.candidateFetch.FetchResource(ctx, candidate.SourceURL)
	}
	keeper, ok := h.candidateImport.(uploadedCandidateKeeper)
	if !ok {
		return nil, clientError("artwork candidate pin unavailable")
	}
	var data []byte
	err := h.store.WithPlaintextMediaArtwork(ctx, candidate.MediaID, libraryID, func() error {
		var err error
		data, err = keeper.UploadedCandidate(candidate.MediaID, candidate.SourceURL)
		return err
	})
	if errors.Is(err, artwork.ErrUploadedCandidateMissing) || errors.Is(err, store.ErrArtworkProtected) {
		return nil, clientError("uploaded artwork is no longer available; upload it again")
	}
	return data, err
}

func (h *Handler) artworkCandidateApply(scope auth.Scope, media store.Media, slot, sourceURL string, data []byte, manual bool) store.ArtworkCandidateApply {
	return store.ArtworkCandidateApply{
		MediaID:   media.ID,
		Slot:      slot,
		SourceURL: sourceURL,
		Activity: store.ActivityEntry{
			OccurredAt: time.Now().UTC(),
			SessionID:  scope.SessionID,
			DeviceID:   scope.DeviceID,
			ProfileID:  scope.ProfileID,
			LibraryID:  media.LibraryID,
			TokenID:    scope.APITokenID,
			APIKeyID:   scope.APIKeyID,
		},
		WithPublication: func(ctx context.Context, commit func(store.ArtworkFilePublication) error) error {
			return h.candidateImport.WithArtworkPublication(ctx, media.ID, media.LibraryID, slot, sourceURL, data, manual, func(publication store.ArtworkFilePublication) error {
				if artwork.IsUploadedSource(sourceURL) && publication.Finish != nil {
					// Kept only once an authorized catalog commit names these
					// bytes: Finish runs after that commit, so a refused pin
					// leaves no original behind. The keep completes that
					// committed decision, so like the publication's own Finish
					// it no longer re-resolves the caller's write scope: a
					// session that expires after the commit must not leave an
					// applied upload with no original (CORE-3763). The
					// plaintext guard still refuses a Sealed or Encrypted
					// Library.
					finish := publication.Finish
					publication.Finish = func() error {
						done := store.WithoutArtworkWriteFilter(context.WithoutCancel(store.WithArtworkOwner(ctx, media.LibraryID)))
						h.keepUploadedCandidate(done, media.ID, data)
						return finish()
					}
				}
				return commit(publication)
			})
		},
	}
}

func (h *Handler) prepareUploadedArtwork(
	ctx context.Context,
	scope auth.Scope,
	media store.Media,
	slot string,
	data []byte,
	manual bool,
	writeFilter store.LibraryFilter,
) (store.ArtworkCandidateApply, error) {
	if h.candidateImport == nil {
		return store.ArtworkCandidateApply{}, store.ValidationError("artwork upload unavailable")
	}
	if err := h.store.WithPlaintextMediaArtwork(ctx, media.ID, media.LibraryID, nil); err != nil {
		return store.ArtworkCandidateApply{}, store.ValidationError("artwork upload unavailable")
	}
	sourceURL := artwork.UploadedSourceURL(data)
	// A repeat upload can write the kept original here, before any pin: the
	// file write re-resolves the write scope under its own guard.
	keepCtx := store.WithArtworkWriteFilter(store.WithArtworkOwner(ctx, media.LibraryID), writeFilter)
	h.keepAppliedUploadedCandidate(keepCtx, scope.LibraryFilter(), media.ID, slot, sourceURL, data)
	apply := h.artworkCandidateApply(scope, media, slot, sourceURL, data, manual)
	apply.WriteFilter = writeFilter
	return apply, nil
}

// keepAppliedUploadedCandidate keeps the bytes of an upload that matches the
// slot's already-applied candidate. ApplyArtworkCandidate does nothing for that
// candidate, so this is how a repeat upload restores an original that an
// earlier upload never kept.
func (h *Handler) keepAppliedUploadedCandidate(ctx context.Context, filter store.LibraryFilter, mediaID store.MediaID, slot, sourceURL string, data []byte) {
	candidate, err := h.store.ArtworkCandidate(ctx, store.ArtworkCandidateID(mediaID, slot, sourceURL), filter)
	if err != nil || !candidate.Applied {
		return
	}
	h.keepUploadedCandidate(ctx, mediaID, data)
}

// UnmatchedSuppressionInfo is one active scoped suppression on the wire, with
// the provenance the operator surface renders beside its own reset control.
type UnmatchedSuppressionInfo struct {
	Scope          string `json:"scope"`
	Key            string `json:"key"`
	RecordID       string `json:"recordID,omitempty"`
	CandidateID    string `json:"candidateID,omitempty"`
	SourceHandle   string `json:"sourceHandle,omitempty"`
	ActorProfileID string `json:"actorProfileID,omitempty"`
	CreatedAt      string `json:"createdAt,omitempty"`
}

// unmatchedSuppressions lists the active suppressions, optionally narrowed to
// one record's panel. Manager-gated by the dispatch registry.
func (h *Handler) unmatchedSuppressions(ctx context.Context, _ auth.Scope, req request) ([]UnmatchedSuppressionInfo, error) {
	suppressions, err := h.store.UnmatchedSuppressions(ctx, trimmedVariable(req, "recordID"))
	if err != nil {
		return nil, err
	}
	out := make([]UnmatchedSuppressionInfo, 0, len(suppressions))
	for _, suppression := range suppressions {
		info := UnmatchedSuppressionInfo{
			Scope:          suppression.Scope,
			Key:            suppression.Key,
			RecordID:       suppression.RecordID,
			SourceHandle:   suppression.SourceHandle,
			ActorProfileID: string(suppression.ActorProfileID),
		}
		if suppression.Scope == store.SuppressionScopeCandidate {
			info.CandidateID = candidateIDFromSuppressionKey(suppression.RecordID, suppression.Key)
		}
		if !suppression.CreatedAt.IsZero() {
			info.CreatedAt = suppression.CreatedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, info)
	}
	return out, nil
}

// candidateIDFromSuppressionKey recovers the candidate half of a composite
// candidate key so the Console can name the exact suggestion it is resetting
// without re-deriving the store's key composition.
func candidateIDFromSuppressionKey(recordID, key string) string {
	prefix := store.CandidateSuppressionKey(recordID, "")
	if len(key) > len(prefix) && key[:len(prefix)] == prefix {
		return key[len(prefix):]
	}
	return ""
}

// suppressUnmatched records ONE scoped suppression. The scope is always stated
// by the caller (ADR-0068: never inferred from a generic "Ignore"), and the key
// is derived per scope so a candidate suppression can never be mistaken for a
// whole-record one. Manager-gated; every scope, the file scope included, must
// name a record the caller can see.
func (h *Handler) suppressUnmatched(ctx context.Context, scope auth.Scope, req request) (bool, error) {
	suppression, err := h.suppressionTarget(ctx, scope, req)
	if err != nil {
		return false, err
	}
	suppression.ActorProfileID = scope.ProfileID
	suppression.CreatedAt = time.Now().UTC()
	if err := h.store.SuppressUnmatched(ctx, suppression); err != nil {
		return false, err
	}
	return true, nil
}

// resetUnmatchedSuppression lifts exactly one scoped suppression and reports
// whether one was active. Resetting one scope leaves both siblings suppressed.
func (h *Handler) resetUnmatchedSuppression(ctx context.Context, scope auth.Scope, req request) (bool, error) {
	// A legacy file suppression written before suppressions were plane-routed
	// carries no record; it lives only in the shared catalog and is reset by
	// its fingerprint alone. Every other reset names a visible record.
	if trimmedVariable(req, "scope") == store.SuppressionScopeFile && trimmedVariable(req, "recordID") == "" {
		fingerprint := trimmedVariable(req, "fingerprint")
		if fingerprint == "" {
			return false, clientError("fingerprint is required for the file scope")
		}
		return h.store.ResetUnmatchedSuppression(ctx, store.SuppressionScopeFile, fingerprint, "")
	}
	suppression, err := h.suppressionTarget(ctx, scope, req)
	if err != nil {
		return false, err
	}
	return h.store.ResetUnmatchedSuppression(ctx, suppression.Scope, suppression.Key, suppression.RecordID)
}

// suppressionTarget resolves the (scope, key) pair plus its provenance from the
// request. Suppress and reset MUST address identities identically or a reset
// could silently miss its own suppression, so both route through this one place.
func (h *Handler) suppressionTarget(ctx context.Context, scope auth.Scope, req request) (store.UnmatchedSuppression, error) {
	suppressionScope := trimmedVariable(req, "scope")
	recordID := trimmedVariable(req, "recordID")
	switch suppressionScope {
	case store.SuppressionScopeSourceRecord:
		record, err := h.visibleUnmatchedRecord(ctx, scope, recordID)
		if err != nil {
			return store.UnmatchedSuppression{}, err
		}
		return store.UnmatchedSuppression{
			Scope: suppressionScope, Key: record.ID,
			RecordID: record.ID, SourceHandle: record.SourceHandle,
		}, nil
	case store.SuppressionScopeFile:
		fingerprint := trimmedVariable(req, "fingerprint")
		if fingerprint == "" {
			return store.UnmatchedSuppression{}, clientError("fingerprint is required for the file scope")
		}
		// The file scope is stored beside its record so an Encrypted
		// Library's fingerprint never reaches the shared catalog; the source
		// handle comes from the record, never from the client.
		record, err := h.visibleUnmatchedRecord(ctx, scope, recordID)
		if err != nil {
			return store.UnmatchedSuppression{}, err
		}
		return store.UnmatchedSuppression{
			Scope: suppressionScope, Key: fingerprint,
			RecordID: record.ID, SourceHandle: record.SourceHandle,
		}, nil
	case store.SuppressionScopeCandidate:
		candidateID := trimmedVariable(req, "candidateID")
		if candidateID == "" {
			return store.UnmatchedSuppression{}, clientError("candidateID is required for the candidate scope")
		}
		record, err := h.visibleUnmatchedRecord(ctx, scope, recordID)
		if err != nil {
			return store.UnmatchedSuppression{}, err
		}
		return store.UnmatchedSuppression{
			Scope: suppressionScope, Key: store.CandidateSuppressionKey(record.ID, candidateID),
			RecordID: record.ID, SourceHandle: record.SourceHandle,
		}, nil
	}
	return store.UnmatchedSuppression{}, clientError("scope must be source-record, file, or candidate")
}
