package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
)

// Identification revision kinds (catalog 0140 / encrypted-library 0018).
const (
	IdentificationKindIdentify = "identify"
	IdentificationKindFixMatch = "fix-match"
)

// MaxIdentificationChanges bounds how many field, lock, relation, and artwork
// changes one identification commit may apply without truncating.
const MaxIdentificationChanges = 1024

// ErrIdentificationTooManyChanges reports an identification whose change set
// exceeds MaxIdentificationChanges and therefore fails closed.
const ErrIdentificationTooManyChanges = ValidationError("identification exceeds 1024 changes")

// ErrIdentificationRequestConflict reports a request ID that already committed
// a different identification for the same Media. The earlier commit stands.
const ErrIdentificationRequestConflict = ValidationError("identification request ID was already used for a different identification")

// IdentificationCommit is one identification's local Media changes. RequestID
// is the idempotency receipt: a replay with the same content returns the
// committed revision without writing; "" mints a fresh ID, so the commit is
// never deduplicated.
//
// ExpectState, when set, is a MediaIdentificationState digest the commit
// re-reads inside its transaction after a replay is ruled out: a mismatch
// refuses it with ErrIdentificationStale. It is a precondition, not content,
// so it stays out of the request digest.
type IdentificationCommit struct {
	RequestID        string
	Metadata         MediaMetadata
	Provenance       MediaMetadataProvenance
	Fields           []MediaField
	ClearLocalLocks  []string
	ExpectState      string
	ExtraChangeCount int
	ClearUnmatched   bool
}

// IdentificationReceipt is the committed revision of an identification.
// Replayed is true when the request had already committed and nothing was
// written this time.
type IdentificationReceipt struct {
	RequestID string
	Revision  int64
	Replayed  bool
}

// IdentificationRevision is one immutable identification revision row.
type IdentificationRevision struct {
	Revision    int64
	RequestID   string
	Kind        string
	PluginID    string
	ScraperID   string
	CandidateID string
	ActorID     ProfileID
	DetailJSON  string
	AppliedAt   time.Time
}

// CommitMediaIdentification commits the replacement metadata, selected lock
// clears, candidate provenance, plugin fields and one immutable revision row
// together at operator precedence, on the plane that owns the Media. An
// Encrypted Library's Media commits on its own plane and emits no shared
// event; a sealed plane's Media is refused as not found.
func (s *Store) CommitMediaIdentification(ctx context.Context, id MediaID, commit IdentificationCommit) (IdentificationReceipt, error) {
	return s.commitIdentification(ctx, id, commit, IdentificationKindIdentify, nil, nil, nil)
}

// FixMatchCommit is a Fix Match: the identification plus the match pin and
// Unmatched-queue resolution, visible under Filter. IntentDigest captures the
// immutable operator request parameters so replays stay idempotent across
// provider metadata changes.
type FixMatchCommit struct {
	IdentificationCommit
	Filter                LibraryFilter
	IntentDigest          string
	ClearRelations        []MediaRelationLink
	ClearArtworkSlots     []string
	ArtworkRevertJournals map[string]func() (string, error)
}

// FixMatchAudit is the detail_json of a fix-match revision.
type FixMatchAudit struct {
	ClearedLocks        []string            `json:"clearedLocks"`
	ClearedLocalLocks   []string            `json:"clearedLocalLocks,omitempty"`
	ClearedRelations    []MediaRelationLink `json:"clearedRelations,omitempty"`
	ClearedArtworkSlots []string            `json:"clearedArtworkSlots,omitempty"`
	Ordinal             string              `json:"ordinal"`
	OperatorOrdinal     *MediaOrdinal       `json:"operatorOrdinal,omitempty"`
	IntentDigest        string              `json:"intentDigest,omitempty"`
	PinnedFiles         int64               `json:"pinnedFiles"`
	UnmatchedCleared    bool                `json:"unmatchedCleared"`
}

type fixMatchDigestExtra struct {
	ClearRelations    []MediaRelationLink `json:"clearRelations,omitempty"`
	ClearArtworkSlots []string            `json:"clearArtworkSlots,omitempty"`
}

// CommitFixMatch applies a Fix Match in one transaction on the Media's own
// plane: the identification, the match pin on every fingerprinted file, the
// Unmatched-queue resolution and an immutable fix-match revision that audits
// them. A replay of the same request commits nothing and returns the original
// revision, so the audit converges to exactly one row per request.
func (s *Store) CommitFixMatch(ctx context.Context, id MediaID, commit FixMatchCommit) (IdentificationReceipt, error) {
	metadata := commit.Metadata
	var digestExtra any
	if len(commit.ClearRelations) > 0 || len(commit.ClearArtworkSlots) > 0 {
		digestExtra = fixMatchDigestExtra{
			ClearRelations:    commit.ClearRelations,
			ClearArtworkSlots: commit.ClearArtworkSlots,
		}
	}
	return s.commitIdentification(ctx, id, commit.IdentificationCommit, IdentificationKindFixMatch, &commit.Filter, digestExtra,
		func(ctx context.Context, tx *sql.Tx, plane catalogPlane) (string, int, error) {
			changes := 0
			clearedSlots, err := clearFixMatchArtworkTx(ctx, tx, plane, id, commit.ClearArtworkSlots, commit.ArtworkRevertJournals)
			if err != nil {
				return "", 0, err
			}
			changes += countUncoveredClearedArtworkSlots(clearedSlots, metadata.ClearLocks, commit.ClearLocalLocks)
			clearedRels, err := clearFixMatchRelationsTx(ctx, tx, id, commit.ClearRelations, commit.ExpectState != "")
			if err != nil {
				return "", 0, err
			}
			changes += len(clearedRels)
			audit := FixMatchAudit{
				ClearedLocks:        append([]string{}, metadata.ClearLocks...),
				ClearedLocalLocks:   append([]string{}, commit.ClearLocalLocks...),
				ClearedRelations:    clearedRels,
				ClearedArtworkSlots: clearedSlots,
				Ordinal:             "kept",
				IntentDigest:        commit.IntentDigest,
			}
			switch {
			case metadata.OperatorOrdinal != nil:
				audit.Ordinal = "set"
				ord := *metadata.OperatorOrdinal
				audit.OperatorOrdinal = &ord
			case metadata.ClearOrdinal:
				audit.Ordinal = "cleared"
			}
			pinned, err := tx.ExecContext(ctx,
				"UPDATE media_file SET match_pinned = 1 WHERE media_id = ? AND content_fingerprint <> ''", id)
			if err != nil {
				return "", 0, err
			}
			if audit.PinnedFiles, err = pinned.RowsAffected(); err != nil {
				return "", 0, err
			}
			cleared, err := tx.ExecContext(ctx, "DELETE FROM unmatched_queue WHERE media_id = ?", id)
			if err != nil {
				return "", 0, err
			}
			n, err := cleared.RowsAffected()
			audit.UnmatchedCleared = n > 0
			if err != nil {
				return "", 0, err
			}
			detail, err := json.Marshal(audit)
			return string(detail), changes, err
		})
}

func clearFixMatchArtworkTx(ctx context.Context, tx *sql.Tx, plane catalogPlane, id MediaID, rawSlots []string, journals map[string]func() (string, error)) ([]string, error) {
	if len(rawSlots) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(rawSlots))
	slots := make([]string, 0, len(rawSlots))
	for _, slot := range rawSlots {
		slot = strings.TrimSpace(slot)
		if slot == "" || seen[slot] {
			continue
		}
		seen[slot] = true
		slots = append(slots, slot)
	}
	sort.Strings(slots)
	for _, slot := range slots {
		if _, err := tx.ExecContext(ctx, `
			UPDATE artwork_candidate SET applied = 0 WHERE media_id = ? AND slot = ?`, id, slot); err != nil {
			return nil, err
		}
		if journal := journals[slot]; journal != nil {
			if err := journalArtworkRevert(ctx, tx, tx, plane, id, slot, journal); err != nil {
				return nil, err
			}
		}
	}
	return slots, nil
}

func countUncoveredClearedArtworkSlots(slots, clearLocks, clearLocalLocks []string) int {
	covered := make(map[string]bool, len(clearLocks)+len(clearLocalLocks))
	for _, field := range clearLocks {
		covered[field] = true
	}
	for _, field := range clearLocalLocks {
		covered[field] = true
	}
	extra := 0
	for _, slot := range slots {
		if !covered[ArtworkLockField(slot)] {
			extra++
		}
	}
	return extra
}

func clearFixMatchRelationsTx(ctx context.Context, tx *sql.Tx, id MediaID, raw []MediaRelationLink, checkExists bool) ([]MediaRelationLink, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[MediaRelationLink]bool, len(raw))
	links := make([]MediaRelationLink, 0, len(raw))
	for _, link := range raw {
		if link.FromEntityID == "" || link.Name == "" || seen[link] {
			continue
		}
		seen[link] = true
		links = append(links, link)
	}
	slices.SortFunc(links, func(a, b MediaRelationLink) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(string(a.FromEntityID), string(b.FromEntityID))
	})
	for _, link := range links {
		res, err := tx.ExecContext(ctx, `
			DELETE FROM entity_relation
			WHERE to_media_id = ? AND relation = ? AND from_entity_id = ?
			  AND (operator_locked_at_ms IS NOT NULL OR writer = ?)`,
			id, link.Name, link.FromEntityID, LocalRelationWriter)
		if err != nil {
			return nil, err
		}
		if checkExists {
			n, err := res.RowsAffected()
			if err != nil {
				return nil, err
			}
			if n == 0 {
				return nil, ErrIdentificationStale
			}
		}
	}
	return links, nil
}

func (s *Store) commitIdentification(ctx context.Context, id MediaID, commit IdentificationCommit, kind string, filter *LibraryFilter, digestExtra any, finish func(context.Context, *sql.Tx, catalogPlane) (string, int, error)) (IdentificationReceipt, error) {
	if err := validateMediaMetadata(id, commit.Metadata); err != nil {
		return IdentificationReceipt{}, err
	}
	if err := validateMediaFields(commit.Fields); err != nil {
		return IdentificationReceipt{}, err
	}
	provenance, err := normalizeMediaMetadataProvenance(commit.Provenance)
	if err != nil {
		return IdentificationReceipt{}, err
	}
	commit.Provenance = provenance
	commit.Metadata.Source = MutationSourceOperator
	if commit.RequestID == "" {
		if commit.RequestID, err = newIdentificationRequestID(); err != nil {
			return IdentificationReceipt{}, err
		}
	}
	digest, err := identificationDigest(kind, commit, digestExtra)
	if err != nil {
		return IdentificationReceipt{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return IdentificationReceipt{}, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return IdentificationReceipt{}, err
	}
	if filter != nil {
		if _, err := s.visibleMediaSQLFrom(ctx, plane.reader, id, *filter); err != nil {
			return IdentificationReceipt{}, err
		}
	}
	owner := ExpectedArtworkOwner(ctx)
	if owner == "" && len(commit.Metadata.Artwork) != 0 {
		owner = plane.libraryID
	}
	release, err := s.holdArtworkLibraryLive(ctx, plane, owner)
	if err != nil {
		return IdentificationReceipt{}, err
	}
	defer release()
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return IdentificationReceipt{}, err
	}
	defer tx.Rollback()
	if owner != "" {
		if err := checkArtworkOwnerOnPlane(ctx, tx, plane, id, owner); err != nil {
			return IdentificationReceipt{}, err
		}
	}
	receipt, done, err := identificationReceiptTx(ctx, tx, id, commit.RequestID, digest)
	if err != nil || done {
		return receipt, err
	}
	if commit.ExpectState != "" {
		state, err := mediaIdentificationStateFrom(ctx, tx, id, plane.encrypted)
		if err != nil {
			return IdentificationReceipt{}, err
		}
		if state != commit.ExpectState {
			return IdentificationReceipt{}, ErrIdentificationStale
		}
	}
	now := s.serverNow().UTC()
	changes, err := applyIdentificationTx(ctx, tx, id, commit, now)
	if err != nil {
		return IdentificationReceipt{}, err
	}
	detail := "{}"
	if finish != nil {
		var extraChanges int
		if detail, extraChanges, err = finish(ctx, tx, plane); err != nil {
			return IdentificationReceipt{}, err
		}
		changes += extraChanges
	}
	if changes+len(commit.Metadata.Artwork)+commit.ExtraChangeCount > MaxIdentificationChanges {
		return IdentificationReceipt{}, ErrIdentificationTooManyChanges
	}
	revision, err := appendIdentificationRevisionTx(ctx, tx, id, commit, digest, kind, detail, now)
	if err != nil {
		return IdentificationReceipt{}, err
	}
	if err := enqueueArtworkActionsTx(ctx, tx, id, revision, commit, now); err != nil {
		return IdentificationReceipt{}, err
	}
	if commit.ClearUnmatched {
		if _, err := tx.ExecContext(ctx, "DELETE FROM unmatched_queue WHERE media_id = ?", id); err != nil {
			return IdentificationReceipt{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return IdentificationReceipt{}, err
	}
	if !plane.encrypted {
		s.emitMediaUpdated(ctx, id)
	}
	return IdentificationReceipt{RequestID: commit.RequestID, Revision: revision}, nil
}

// identificationReceiptTx reports an earlier commit of requestID: done with
// its revision when the content matches, the conflict error when it differs.
func identificationReceiptTx(ctx context.Context, tx *sql.Tx, id MediaID, requestID, digest string) (IdentificationReceipt, bool, error) {
	var revision int64
	var stored string
	err := tx.QueryRowContext(ctx, `
		SELECT revision, request_digest FROM media_identification_revision
		WHERE media_id = ? AND request_id = ?`, id, requestID).Scan(&revision, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return IdentificationReceipt{}, false, nil
	}
	if err != nil {
		return IdentificationReceipt{}, false, err
	}
	if stored != digest {
		return IdentificationReceipt{}, true, ErrIdentificationRequestConflict
	}
	return IdentificationReceipt{RequestID: requestID, Revision: revision, Replayed: true}, true, nil
}

func applyIdentificationTx(ctx context.Context, tx *sql.Tx, id MediaID, commit IdentificationCommit, now time.Time) (int, error) {
	changes := 0
	metadata := commit.Metadata
	clearedLocal := make(map[string]bool, len(commit.ClearLocalLocks))
	for _, field := range commit.ClearLocalLocks {
		if clearedLocal[field] {
			continue
		}
		if err := clearLocalFieldLockTx(ctx, tx, id, field); err != nil {
			return 0, err
		}
		clearedLocal[field] = true
		changes++
	}
	clearedManual := make(map[string]bool, len(metadata.ClearLocks))
	for _, field := range metadata.ClearLocks {
		clearedManual[field] = true
	}
	changes += len(clearedManual)
	if metadata.Title != nil {
		changes++
	}
	if metadata.Summary != nil {
		changes++
	}
	if metadata.Year != nil {
		changes++
	}
	if metadata.SortTitle != nil && *metadata.SortTitle != "" {
		changes++
	}
	if err := updateMediaMetadataTx(ctx, tx, id, metadata); err != nil {
		return 0, err
	}
	retracted, err := retractIdentificationFieldsTx(ctx, tx, id, commit)
	if err != nil {
		return 0, err
	}
	changes += retracted
	if candidateChanged, err := identificationCandidateChangedTx(ctx, tx, id, commit.Provenance); err != nil {
		return 0, err
	} else if candidateChanged {
		if err := purgeScraperArtworkCandidatesTx(ctx, tx, id); err != nil {
			return 0, err
		}
		// External IDs stay: every writer of media_external_id is the operator,
		// file tags or a subscription feed, never identification.
	}
	if err := upsertMediaMetadataProvenance(ctx, tx, id, commit.Provenance); err != nil {
		return 0, err
	}
	if metadata.OperatorOrdinal != nil {
		changes++
		_, err = tx.ExecContext(ctx, `
			INSERT INTO media_operator_ordinal(media_id, sequence, ordinal_index, parent_key, set_at_ms, actor_profile_id)
			VALUES (?, ?, ?, ?, ?, NULLIF(?, ''))
			ON CONFLICT(media_id) DO UPDATE SET sequence = excluded.sequence,
				ordinal_index = excluded.ordinal_index, parent_key = excluded.parent_key,
				set_at_ms = excluded.set_at_ms, actor_profile_id = excluded.actor_profile_id`,
			id, metadata.OperatorOrdinal.Sequence, metadata.OperatorOrdinal.Index,
			metadata.OperatorOrdinal.Parent, timeToMillis(now), metadata.OrdinalActor)
	} else if metadata.ClearOrdinal {
		var res sql.Result
		res, err = deleteMediaOrdinal(ctx, tx, id)
		if err == nil {
			if n, rErr := res.RowsAffected(); rErr == nil && n > 0 {
				changes++
			}
		}
	}
	if err != nil {
		return 0, err
	}
	if _, err = upsertMediaFieldsTx(ctx, tx, id, commit.Fields, MutationSourceOperator, false); err != nil {
		return 0, err
	}
	changes += len(commit.Fields)
	if metadata.OperatorOrdinal != nil {
		if err := syncTrackFromOrdinalTx(ctx, tx, id, *metadata.OperatorOrdinal); err != nil {
			return 0, err
		}
	}
	return changes, nil
}

func identificationCandidateChangedTx(ctx context.Context, tx *sql.Tx, id MediaID, next MediaMetadataProvenance) (bool, error) {
	var pluginID, scraperID, candidateID string
	err := tx.QueryRowContext(ctx,
		`SELECT plugin_id, scraper_id, candidate_id FROM media_metadata_provenance WHERE media_id = ?`, id).
		Scan(&pluginID, &scraperID, &candidateID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return pluginID != next.PluginID || scraperID != next.ScraperID || candidateID != next.CandidateID, nil
}

func purgeScraperArtworkCandidatesTx(ctx context.Context, tx *sql.Tx, id MediaID) error {
	_, err := tx.ExecContext(ctx,
		`DELETE FROM artwork_candidate WHERE media_id = ? AND (plugin_id <> '' OR scraper_id <> '')`, id)
	return err
}

func appendIdentificationRevisionTx(ctx context.Context, tx *sql.Tx, id MediaID, commit IdentificationCommit, digest, kind, detail string, now time.Time) (int64, error) {
	var revision int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(revision), 0) + 1 FROM media_identification_revision WHERE media_id = ?`, id).
		Scan(&revision); err != nil {
		return 0, err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO media_identification_revision(media_id, revision, request_id, request_digest, kind,
			plugin_id, scraper_id, candidate_id, actor_profile_id, detail_json, applied_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?)`,
		id, revision, commit.RequestID, digest, kind, commit.Provenance.PluginID, commit.Provenance.ScraperID,
		commit.Provenance.CandidateID, string(commit.Metadata.OrdinalActor), detail, timeToMillis(now))
	return revision, err
}

// MediaIdentificationRevisions lists a Media's identification revisions,
// oldest first, from the plane that owns it. Callers gate visibility.
func (s *Store) MediaIdentificationRevisions(ctx context.Context, id MediaID) ([]IdentificationRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT revision, request_id, kind, plugin_id, scraper_id, candidate_id,
			COALESCE(actor_profile_id, ''), detail_json, applied_at_ms
		FROM media_identification_revision WHERE media_id = ? ORDER BY revision`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var revisions []IdentificationRevision
	for rows.Next() {
		var r IdentificationRevision
		var applied int64
		if err := rows.Scan(&r.Revision, &r.RequestID, &r.Kind, &r.PluginID, &r.ScraperID, &r.CandidateID,
			&r.ActorID, &r.DetailJSON, &applied); err != nil {
			return nil, err
		}
		r.AppliedAt = millisToTime(applied)
		revisions = append(revisions, r)
	}
	return revisions, rows.Err()
}

// identificationDigest fingerprints the content a request commits, so a
// replayed request ID is told apart from a reused one.
func identificationDigest(kind string, commit IdentificationCommit, extra any) (string, error) {
	m := commit.Metadata
	payload, err := json.Marshal(struct {
		Kind                      string
		Title, Summary, SortTitle *string
		Year                      *int
		ClearLocks                []string
		ClearLocalLocks           []string `json:",omitempty"`
		Ordinal                   *MediaOrdinal
		ClearOrdinal              bool
		Actor                     ProfileID
		Provenance                MediaMetadataProvenance
		Fields                    []MediaField
		Artwork                   map[string]string
		Extra                     any `json:",omitempty"`
	}{kind, m.Title, m.Summary, m.SortTitle, m.Year, m.ClearLocks, commit.ClearLocalLocks,
		m.OperatorOrdinal, m.ClearOrdinal, m.OrdinalActor, commit.Provenance, commit.Fields, m.Artwork, extra})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

func newIdentificationRequestID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "identification-" + hex.EncodeToString(raw[:]), nil
}
