package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

var artworkCandidateMutationMu sync.Mutex

// ArtworkCandidateID derives the stable candidate identity:
// sha256(media_id|slot|source_url), with NUL separators to avoid ambiguous
// concatenations while preserving the ADR's logical tuple.
func ArtworkCandidateID(mediaID MediaID, slot, sourceURL string) string {
	sum := sha256.Sum256([]byte(string(mediaID) + "\x00" + slot + "\x00" + sourceURL))
	return hex.EncodeToString(sum[:])
}

// UpsertArtworkCandidate keeps one scraped source URL for a Media artwork
// slot. It is additive and idempotent: later scrapes never remove earlier
// candidates the user may have curated.
func (s *Store) UpsertArtworkCandidate(ctx context.Context, mediaID MediaID, slot, sourceURL, pluginID, scraperID string) error {
	if mediaID == "" {
		return ValidationError("media ID is required")
	}
	slot = strings.TrimSpace(slot)
	sourceURL = strings.TrimSpace(sourceURL)
	if slot == "" {
		return ValidationError("artwork slot is required")
	}
	if sourceURL == "" {
		return ValidationError("artwork source URL is required")
	}
	artworkCandidateMutationMu.Lock()
	defer artworkCandidateMutationMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	// A candidate's source URL names what the Media is, so it lives on the
	// Media's own plane; a sealed Encrypted Library's Media is not found.
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return err
	}
	_, err = plane.writer.ExecContext(ctx, `
		INSERT OR IGNORE INTO artwork_candidate(id, media_id, slot, source_url, plugin_id, scraper_id, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ArtworkCandidateID(mediaID, slot, sourceURL), mediaID, slot, sourceURL,
		strings.TrimSpace(pluginID), strings.TrimSpace(scraperID), timeToMillis(time.Now().UTC()))
	return err
}

// MarkArtworkCandidateApplied marks one candidate as the materialized image
// for its Media/slot pair and clears every sibling in the same transaction.
func (s *Store) MarkArtworkCandidateApplied(ctx context.Context, candidateID string) error {
	if strings.TrimSpace(candidateID) == "" {
		return ValidationError("artwork candidate ID is required")
	}
	artworkCandidateMutationMu.Lock()
	defer artworkCandidateMutationMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	_, plane, err := s.findArtworkCandidateLocked(ctx, candidateID)
	if err != nil {
		return err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := markArtworkCandidateAppliedSQL(ctx, tx, candidateID); err != nil {
		return err
	}
	return tx.Commit()
}

// findArtworkCandidateLocked locates a candidate on whichever readable plane
// holds it. Candidate IDs hash the Media ID, so only the owning plane should
// match; private planes are asked first so a stranded shared copy awaiting
// evacuation never shadows the private row.
func (s *Store) findArtworkCandidateLocked(ctx context.Context, candidateID string) (ArtworkCandidate, catalogPlane, error) {
	planes := append(s.registeredEncryptedPlanesLocked(), catalogPlane{writer: s.catalogW, reader: s.catalogR})
	for _, plane := range planes {
		candidate, err := scanArtworkCandidate(plane.reader.QueryRowContext(ctx, `
			SELECT id, media_id, slot, source_url, plugin_id, scraper_id, applied, created_at_ms
			FROM artwork_candidate
			WHERE id = ?`, candidateID))
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return ArtworkCandidate{}, catalogPlane{}, err
		}
		return candidate, plane, nil
	}
	return ArtworkCandidate{}, catalogPlane{}, ValidationError("artwork candidate not found")
}

// ArtworkCandidateApply carries the prepared file mutation and audit context
// for one uploaded candidate. The store owns execution so its catalog changes,
// the file callbacks, and the append-only activity row share one failure
// boundary.
type ArtworkCandidateApply struct {
	MediaID   MediaID
	Slot      string
	SourceURL string
	Activity  ActivityEntry
	// Filter is required for caller-scoped plaintext artwork writes. A nil
	// filter is reserved for trusted internal work on the owning plane.
	Filter       *LibraryFilter
	ExistingOnly bool
	// WithArtworkLock serializes publication and rollback with file writers.
	WithArtworkLock func(func() error) error
	// ArtworkCurrent checks whether an already-applied upload still has its
	// slot files. A cache eviction can leave the candidate without artwork.
	ArtworkCurrent func() bool
	// KeepOriginal preserves a content-addressed original before publication or on a repeat.
	KeepOriginal func()
	// ApplyArtwork prepares a durable undo before installing slot files.
	ApplyArtwork ArtworkFileApply
	// PrepareArtwork can normalize bytes before the artwork and catalog writers
	// are acquired. Only its staging callback runs under live write policy.
	PrepareArtwork func(stage func(func() error) error) (ArtworkFileApply, error)
}

// ApplyArtworkCandidate authorizes and settles a manual pick synchronously.
// Publication callbacks run under the catalog writer and must not call the Store.
func (s *Store) ApplyArtworkCandidate(ctx context.Context, apply ArtworkCandidateApply) error {
	if apply.Filter != nil && apply.WithArtworkLock == nil {
		return errors.New("incomplete artwork publication")
	}
	var preparedSequence int64
	if apply.PrepareArtwork != nil {
		publish, err := apply.PrepareArtwork(func(write func() error) error {
			var err error
			preparedSequence, err = s.stageManualArtwork(ctx, apply, write)
			return err
		})
		if err != nil {
			return err
		}
		apply.ApplyArtwork = publish
	}
	run := func() error { return s.applyArtworkCandidate(ctx, apply, preparedSequence, (*sql.Tx).Commit) }
	if apply.WithArtworkLock != nil {
		return apply.WithArtworkLock(run)
	}
	return run()
}

func (s *Store) applyArtworkCandidate(ctx context.Context, apply ArtworkCandidateApply, preparedSequence int64, commitCatalog func(*sql.Tx) error) error {
	mediaID := apply.MediaID
	if mediaID == "" {
		return ValidationError("media ID is required")
	}
	slot := strings.TrimSpace(apply.Slot)
	sourceURL := strings.TrimSpace(apply.SourceURL)
	if slot == "" {
		return ValidationError("artwork slot is required")
	}
	if sourceURL == "" {
		return ValidationError("artwork source URL is required")
	}
	if apply.ApplyArtwork == nil {
		return ValidationError("artwork apply is required")
	}
	candidateID := ArtworkCandidateID(mediaID, slot, sourceURL)
	activity := apply.Activity
	activity.Action = ActivityArtworkPin
	activity.TargetType = "media"
	activity.TargetID = string(mediaID)
	if activity.OccurredAt.IsZero() {
		activity.OccurredAt = s.now().UTC()
	}
	if err := validateActivityEntry(&activity); err != nil {
		return err
	}

	artworkCandidateMutationMu.Lock()
	defer artworkCandidateMutationMu.Unlock()
	// Keep competing provenance writes out through audit and compensation.
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return err
	}
	if plane.encrypted {
		// The shared activity index keeps only the opaque operation and
		// Library identifiers; the Media ID stays on the private plane.
		activity.TargetID = ""
	}
	settleCtx := context.WithoutCancel(ctx)
	catalog, tx, closeWrite, err := s.beginCatalogPlaneWrite(settleCtx, plane)
	if err != nil {
		return err
	}
	defer closeWrite()
	if apply.Filter != nil {
		filter, err := s.liveLibraryWriteFilter(ctx, catalog, *apply.Filter)
		if err != nil {
			return err
		}
		media, err := visibleSharedMediaForWriteTx(ctx, catalog, mediaID, filter)
		if err != nil {
			return err
		}
		if plane.encrypted {
			return errPlaneMediaNotFound
		}
		activity.LibraryID = media.LibraryID
	}
	operation := ArtworkFileOperation{}
	if !plane.encrypted {
		err := tx.QueryRowContext(ctx, `SELECT i.seq FROM media_insert_seq i JOIN media m ON i.media_id = m.id
			JOIN library l ON l.id = m.library_id WHERE i.media_id = ? AND l.encrypted = 0`, mediaID).Scan(&operation.MediaSequence)
		if errors.Is(err, sql.ErrNoRows) {
			return errPlaneMediaNotFound
		}
		if err != nil {
			return err
		}
		if preparedSequence != 0 && operation.MediaSequence != preparedSequence {
			return errPlaneMediaNotFound
		}
	}
	prior, err := loadArtworkCandidateApplyState(ctx, tx, mediaID, slot, candidateID)
	if err != nil {
		return err
	}
	if apply.ExistingOnly && !prior.candidateExisted {
		return ValidationError("artwork candidate not found")
	}
	if err := recordFieldProvenanceTx(ctx, tx, mediaID, ArtworkLockField(slot), MutationSourceManual); err != nil {
		return err
	}
	if prior.candidateApplied && !apply.ExistingOnly && (apply.ArtworkCurrent == nil || apply.ArtworkCurrent()) {
		if err := tx.Commit(); err != nil {
			return err
		}
		if apply.KeepOriginal != nil {
			apply.KeepOriginal()
		}
		return nil
	}
	operationID, err := newArtworkCandidateApplyOperationID()
	if err != nil {
		return err
	}
	activity.OperationID = operationID
	operation.ID = operationID
	operation.Slot = slot
	operation.CandidateID = candidateID
	operation.PriorAppliedIDs = prior.appliedIDs
	var auditKey string
	if !plane.encrypted {
		auditKey = artworkPinAuditPrefix + operationID
		if err := saveArtworkPinAudit(ctx, tx, auditKey, activity); err != nil {
			return err
		}
	}
	if !prior.candidateExisted {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO artwork_candidate(id, media_id, slot, source_url, plugin_id, scraper_id, created_at_ms)
			VALUES (?, ?, ?, ?, '', '', ?)`,
			candidateID, mediaID, slot, sourceURL, timeToMillis(s.now().UTC())); err != nil {
			return err
		}
	}
	if err := markArtworkCandidateAppliedSQL(ctx, tx, candidateID); err != nil {
		return err
	}
	// Check the audit insert before touching any files. The activity stays
	// uncommitted until the slot and its catalog selection have settled.
	events, err := s.eventsW.BeginTx(settleCtx, nil)
	if err != nil {
		return err
	}
	defer events.Rollback()
	if err := appendActivitySQL(ctx, events, activity); err != nil {
		return err
	}
	if apply.KeepOriginal != nil {
		apply.KeepOriginal()
	}
	settle, err := apply.ApplyArtwork(operation)
	if err != nil {
		return errors.Join(err, settleArtworkCandidate(settle, false))
	}
	if settle == nil {
		return ValidationError("artwork rollback is required")
	}
	compensate := func() error {
		err := restoreArtworkCandidateApplyState(settleCtx, plane.writer, mediaID, slot, candidateID, auditKey, prior)
		if err != nil {
			// Leave the durable record to decide the outcome at startup.
			return err
		}
		return settle(false)
	}
	if err := commitCatalog(tx); err != nil {
		if rollbackErr := rollbackArtworkCandidateTransaction(tx); rollbackErr != nil {
			return errors.Join(err, rollbackErr)
		}
		return errors.Join(err, compensate())
	}
	if err := events.Commit(); err != nil {
		// SQLite can report an I/O error with an uncertain commit outcome.
		// Never revert a pin whose activity is already durable.
		var audited bool
		readErr := s.eventsR.QueryRowContext(settleCtx, `SELECT EXISTS(
			SELECT 1 FROM activity_entry WHERE operation_id = ?)`, operationID).Scan(&audited)
		if readErr != nil {
			return errors.Join(err, readErr)
		}
		if !audited {
			return errors.Join(err, compensate())
		}
	}
	if err := settle(true); err != nil {
		return err
	}
	if auditKey != "" {
		if _, err := plane.writer.ExecContext(settleCtx, `DELETE FROM server_config WHERE key = ?`, auditKey); err != nil {
			return err
		}
	}
	return nil
}

func newArtworkCandidateApplyOperationID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "artwork-apply-" + hex.EncodeToString(raw[:]), nil
}

func settleArtworkCandidate(settle ArtworkFileSettle, committed bool) error {
	if settle == nil {
		return nil
	}
	return settle(committed)
}

func rollbackArtworkCandidateTransaction(tx *sql.Tx) error {
	err := tx.Rollback()
	if errors.Is(err, sql.ErrTxDone) {
		return nil
	}
	return err
}

type artworkCandidateApplyState struct {
	candidateExisted bool
	candidateApplied bool
	appliedIDs       []string
	// lockSource is the slot's recorded provenance source before the apply,
	// or "" when it had none.
	lockSource  string
	parserOwned int
}

func loadArtworkCandidateApplyState(
	ctx context.Context,
	tx *sql.Tx,
	mediaID MediaID,
	slot, candidateID string,
) (artworkCandidateApplyState, error) {
	var state artworkCandidateApplyState
	var applied int
	err := tx.QueryRowContext(ctx, `SELECT applied FROM artwork_candidate WHERE id = ?`, candidateID).Scan(&applied)
	switch {
	case err == nil:
		state.candidateExisted = true
		state.candidateApplied = applied != 0
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return artworkCandidateApplyState{}, err
	}
	err = tx.QueryRowContext(ctx,
		`SELECT source, parser_owned FROM media_field_provenance WHERE media_id = ? AND field = ?`,
		mediaID, ArtworkLockField(slot)).Scan(&state.lockSource, &state.parserOwned)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return artworkCandidateApplyState{}, err
	}
	state.appliedIDs, err = appliedArtworkCandidateIDs(ctx, tx, mediaID, slot)
	return state, err
}

func appliedArtworkCandidateIDs(ctx context.Context, db rowsQueryer, mediaID MediaID, slot string) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT id FROM artwork_candidate
		WHERE media_id = ? AND slot = ? AND applied = 1 ORDER BY id`, mediaID, slot)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func markArtworkCandidateAppliedSQL(ctx context.Context, tx *sql.Tx, candidateID string) error {
	var mediaID MediaID
	var slot string
	if err := tx.QueryRowContext(ctx,
		`SELECT media_id, slot FROM artwork_candidate WHERE id = ?`, candidateID,
	).Scan(&mediaID, &slot); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ValidationError("artwork candidate not found")
		}
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE artwork_candidate SET applied = 0 WHERE media_id = ? AND slot = ?`, mediaID, slot,
	); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE artwork_candidate SET applied = 1 WHERE id = ?`, candidateID)
	return err
}

func restoreArtworkCandidateApplyState(
	ctx context.Context,
	writer *sql.DB,
	mediaID MediaID,
	slot, candidateID, auditKey string,
	state artworkCandidateApplyState,
) error {
	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`UPDATE artwork_candidate SET applied = 0 WHERE media_id = ? AND slot = ?`, mediaID, slot,
	); err != nil {
		return err
	}
	for _, appliedID := range state.appliedIDs {
		if _, err := tx.ExecContext(ctx,
			`UPDATE artwork_candidate SET applied = 1 WHERE id = ?`, appliedID,
		); err != nil {
			return err
		}
	}
	if !state.candidateExisted {
		if _, err := tx.ExecContext(ctx, `DELETE FROM artwork_candidate WHERE id = ?`, candidateID); err != nil {
			return err
		}
	}
	lockField := ArtworkLockField(slot)
	if state.lockSource == "" {
		_, err = tx.ExecContext(ctx,
			`DELETE FROM media_field_provenance WHERE media_id = ? AND field = ?`, mediaID, lockField)
	} else {
		_, err = tx.ExecContext(ctx,
			`UPDATE media_field_provenance SET source = ?, parser_owned = ? WHERE media_id = ? AND field = ?`,
			state.lockSource, state.parserOwned, mediaID, lockField)
	}
	if err != nil {
		return err
	}
	if auditKey != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM server_config WHERE key = ?`, auditKey); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ArtworkCandidates lists the candidate set for a visible Media/slot pair.
// Hidden and unknown Media both return an empty list so the picker is never an
// existence oracle.
func (s *Store) ArtworkCandidates(ctx context.Context, mediaID MediaID, slot string, filter LibraryFilter) ([]ArtworkCandidate, error) {
	if mediaID == "" || strings.TrimSpace(slot) == "" {
		return []ArtworkCandidate{}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return []ArtworkCandidate{}, nil
	}
	if _, err := s.visibleMediaSQLFrom(ctx, plane.reader, mediaID, filter); err != nil {
		return []ArtworkCandidate{}, nil
	}
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT id, media_id, slot, source_url, plugin_id, scraper_id, applied, created_at_ms
		FROM artwork_candidate
		WHERE media_id = ? AND slot = ?
		ORDER BY created_at_ms, id`, mediaID, strings.TrimSpace(slot))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	candidates := []ArtworkCandidate{}
	for rows.Next() {
		candidate, err := scanArtworkCandidate(rows)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, candidate)
	}
	return candidates, rows.Err()
}

// ArtworkCandidate returns one candidate only when its owning Media is visible
// to the caller. Hidden and absent candidates fail with the same stable error.
func (s *Store) ArtworkCandidate(ctx context.Context, candidateID string, filter LibraryFilter) (ArtworkCandidate, error) {
	if strings.TrimSpace(candidateID) == "" {
		return ArtworkCandidate{}, ValidationError("artwork candidate not found")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ArtworkCandidate{}, err
	}
	candidate, plane, err := s.findArtworkCandidateLocked(ctx, strings.TrimSpace(candidateID))
	if err != nil {
		return ArtworkCandidate{}, err
	}
	if _, err := s.visibleMediaSQLFrom(ctx, plane.reader, candidate.MediaID, filter); err != nil {
		return ArtworkCandidate{}, ValidationError("artwork candidate not found")
	}
	return candidate, nil
}

// AllArtworkCandidateIDs returns every live candidate ID, unfiltered. The
// retention purge uses this set to reconcile the candidate-preview cache on
// disk against the table — caching keys previews by candidate ID, so an ID
// that survives here is a file that must stay (server-internal callers only).
func (s *Store) AllArtworkCandidateIDs(ctx context.Context) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	// Open Encrypted Libraries contribute their own candidates. A sealed one's
	// IDs are unreadable, so its cached previews are not protected here.
	var ids []string
	for _, plane := range s.allCatalogPlanesLocked() {
		found, err := artworkCandidateIDsFrom(ctx, plane.reader)
		if err != nil {
			return nil, err
		}
		ids = append(ids, found...)
	}
	return ids, nil
}

func artworkCandidateIDsFrom(ctx context.Context, reader *sql.DB) ([]string, error) {
	rows, err := reader.QueryContext(ctx, `SELECT id FROM artwork_candidate`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

type artworkCandidateScanner interface {
	Scan(dest ...any) error
}

func scanArtworkCandidate(scanner artworkCandidateScanner) (ArtworkCandidate, error) {
	var candidate ArtworkCandidate
	var applied int
	var createdAt int64
	if err := scanner.Scan(&candidate.ID, &candidate.MediaID, &candidate.Slot, &candidate.SourceURL,
		&candidate.PluginID, &candidate.ScraperID, &applied, &createdAt); err != nil {
		return ArtworkCandidate{}, err
	}
	candidate.Applied = applied != 0
	candidate.CreatedAt = millisToTime(createdAt)
	return candidate, nil
}

// ArtworkSlotManual reports whether an operator owns a Media artwork slot:
// its lock field carries manual provenance, set by a pick or an upload. A
// curated sidecar must not replace such a slot.
func (s *Store) ArtworkSlotManual(ctx context.Context, mediaID MediaID, slot string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if errors.Is(err, errPlaneMediaNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var source string
	err = plane.writer.QueryRowContext(ctx,
		`SELECT source FROM media_field_provenance WHERE media_id = ? AND field = ?`,
		mediaID, ArtworkLockField(slot)).Scan(&source)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && MutationSource(source) == MutationSourceManual, err
}

// ClearArtworkSlotApplied clears the applied mark of every candidate in one
// Media slot, so a reverted operator upload stops owning it. The candidates
// stay and can be chosen again.
func (s *Store) ClearArtworkSlotApplied(ctx context.Context, mediaID MediaID, slot string) error {
	artworkCandidateMutationMu.Lock()
	defer artworkCandidateMutationMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if errors.Is(err, errPlaneMediaNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = plane.writer.ExecContext(ctx,
		`UPDATE artwork_candidate SET applied = 0 WHERE media_id = ? AND slot = ?`, mediaID, slot)
	return err
}
