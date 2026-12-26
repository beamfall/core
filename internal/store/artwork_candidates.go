package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"
)

var artworkCandidateMutationMu sync.Mutex

// UploadedArtworkSourcePrefix identifies candidate URLs for user-uploaded artwork.
const UploadedArtworkSourcePrefix = "beamfall-upload://sha256/"

type artworkOwnerKey struct{}

// WithArtworkOwner binds artwork work to the Library its caller authorized.
func WithArtworkOwner(ctx context.Context, libraryID LibraryID) context.Context {
	return context.WithValue(ctx, artworkOwnerKey{}, libraryID)
}

func ExpectedArtworkOwner(ctx context.Context) LibraryID {
	libraryID, _ := ctx.Value(artworkOwnerKey{}).(LibraryID)
	return libraryID
}

type artworkWriteFilterKey struct{}

// WithArtworkWriteFilter binds artwork file writes on ctx to the caller's
// write scope. Every owner guard re-resolves that scope live, with its
// deadline, on the reservation that holds the file write, so a caller revoked
// at any point before the write never leaves durable bytes behind.
func WithArtworkWriteFilter(ctx context.Context, filter LibraryFilter) context.Context {
	return context.WithValue(ctx, artworkWriteFilterKey{}, &filter)
}

// WithoutArtworkWriteFilter drops that binding for work that completes a
// catalog decision which already committed under the scope.
func WithoutArtworkWriteFilter(ctx context.Context) context.Context {
	return context.WithValue(ctx, artworkWriteFilterKey{}, (*LibraryFilter)(nil))
}

// checkArtworkWriteLive resolves a bound write scope on the guard's catalog
// transaction. Only the shared plane carries a bound artwork write.
func (s *Store) checkArtworkWriteLive(ctx context.Context, tx *sql.Tx, mediaID MediaID, encrypted bool) error {
	filter, _ := ctx.Value(artworkWriteFilterKey{}).(*LibraryFilter)
	if filter == nil {
		return nil
	}
	if encrypted {
		return ErrArtworkProtected
	}
	live, err := s.liveLibraryWriteFilter(ctx, tx, *filter)
	if err != nil {
		return err
	}
	visible, err := visibleLibraryWriteMedia(ctx, catalogPlane{}.writeMediaReaders(tx, tx), []MediaID{mediaID}, *filter, live)
	if err != nil {
		return err
	}
	if _, ok := visible[mediaID]; !ok {
		return errPlaneMediaNotFound
	}
	if live.writeScope.session != "" {
		return live.writeScope.checkDeadline(s.serverNow())
	}
	return nil
}

type unrevealedArtworkKey struct{}

// WithUnrevealedArtwork marks artwork read for a reader with no Reveal, such
// as a webhook attachment leaving the server. The owner guard then refuses a
// restricted Library under the same reservation that opens the file.
func WithUnrevealedArtwork(ctx context.Context) context.Context {
	return context.WithValue(ctx, unrevealedArtworkKey{}, true)
}

// ErrArtworkProtected is returned when plaintext artwork is disabled for the
// current owner, including a Library that is flagged before it is provisioned.
var ErrArtworkProtected = errors.New("library is protected")

// WithPlaintextMediaArtwork verifies ownership and protection on the shared
// catalog writer. The immediate transaction keeps either from changing while
// use reads or publishes files. use must not call back into the Store.
func (s *Store) WithPlaintextMediaArtwork(ctx context.Context, mediaID MediaID, libraryID LibraryID, use func() error) error {
	return s.WithMediaArtwork(ctx, mediaID, libraryID, false, use)
}

// WithMediaArtwork keeps the authorized Library and backing fixed until use
// has finished publishing or acquired the file it needs. use must not call
// back into the Store or write to the network.
func (s *Store) WithMediaArtwork(ctx context.Context, mediaID MediaID, libraryID LibraryID, encrypted bool, use func() error) error {
	return s.withMediaArtwork(ctx, mediaID, libraryID, encrypted, false, nil, use)
}

// WithMediaArtworkSource also checks that the selected source still belongs
// to the Media. Any live Part of any Version can supply a derivative.
func (s *Store) WithMediaArtworkSource(ctx context.Context, mediaID MediaID, libraryID LibraryID, path, fingerprint string, use func() error) error {
	return s.withMediaArtwork(ctx, mediaID, libraryID, false, false, func(tx *sql.Tx) error {
		var exists int
		err := tx.QueryRowContext(ctx, `
			SELECT 1 FROM media_file
			WHERE media_id = ? AND path = ? AND content_fingerprint = ? AND missing_at_ms IS NULL
			UNION ALL
			SELECT 1 FROM media_file_copy c
			JOIN media_file f ON f.content_fingerprint = c.content_fingerprint
			WHERE f.media_id = ? AND c.path = ? AND c.content_fingerprint = ? AND f.missing_at_ms IS NULL
			LIMIT 1
		`, mediaID, path, fingerprint, mediaID, path, fingerprint).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return errPlaneMediaNotFound
		}
		return err
	}, use)
}

func (s *Store) withMediaArtwork(ctx context.Context, mediaID MediaID, libraryID LibraryID, encrypted, includeTrashed bool, check func(*sql.Tx) error, use func() error) error {
	if owner := ExpectedArtworkOwner(ctx); owner != "" && owner != libraryID {
		return errPlaneMediaNotFound
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Request cancellation must not release the writer while a filesystem
	// callback is still running.
	tx, err := s.catalogW.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var protected, restricted int
	err = tx.QueryRowContext(ctx, "SELECT encrypted, is_restricted FROM library WHERE id = ? AND trashed_at_ms IS NULL", libraryID).Scan(&protected, &restricted)
	if errors.Is(err, sql.ErrNoRows) {
		return errPlaneMediaNotFound
	}
	if err != nil {
		return err
	}
	if unrevealed, _ := ctx.Value(unrevealedArtworkKey{}).(bool); unrevealed && restricted != 0 {
		return errPlaneMediaNotFound
	}
	if (protected != 0) != encrypted {
		return ErrArtworkProtected
	}
	err = checkArtworkMediaRow(ctx, tx, mediaID, libraryID, includeTrashed)
	if encrypted && errors.Is(err, errPlaneMediaNotFound) {
		db := s.encryptedDBs[libraryID]
		if db == nil || db.state != "unsealed-registered" || db.writer == nil {
			return err
		}
		privateTx, beginErr := db.writer.BeginTx(context.WithoutCancel(ctx), nil)
		if beginErr != nil {
			return beginErr
		}
		defer privateTx.Rollback()
		err = checkArtworkMediaRow(ctx, privateTx, mediaID, libraryID, false)
	}
	if err != nil {
		return err
	}
	if err := s.checkArtworkWriteLive(ctx, tx, mediaID, encrypted); err != nil {
		return err
	}
	if check != nil {
		if err := check(tx); err != nil {
			return err
		}
	}
	if use != nil {
		return use()
	}
	return nil
}

// WithPlaintextArtworkSlot reads the catalog lock and uses the slot under
// the same owner guard used for publication.
func (s *Store) WithPlaintextArtworkSlot(ctx context.Context, id MediaID, owner LibraryID, slot string, use func(manual bool) error) error {
	var manual bool
	return s.withMediaArtwork(ctx, id, owner, false, false, func(tx *sql.Tx) error {
		source, err := fieldProvenanceTx(ctx, tx, id, ArtworkLockField(slot))
		manual = source == MutationSourceManual
		return err
	}, func() error { return use(manual) })
}

// WithArtworkSelection reads the durable slot decision under the owner guard.
// The applied candidate can be absent independently of the manual lock.
// Backing changes drain selections for trashed Media too.
func (s *Store) WithArtworkSelection(ctx context.Context, id MediaID, owner LibraryID, slot string, use func(sel ArtworkSlotSelection) error) error {
	var sel ArtworkSlotSelection
	return s.withMediaArtwork(ctx, id, owner, false, true, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `
			SELECT id, source_url, publication_id FROM artwork_candidate
			WHERE media_id = ? AND slot = ? AND applied = 1
		`, id, slot).Scan(&sel.CandidateID, &sel.SourceURL, &sel.Publication)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		err = tx.QueryRowContext(ctx, `
			SELECT revert_id FROM artwork_revert WHERE media_id = ? AND slot = ?
		`, id, slot).Scan(&sel.Revert)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return tx.QueryRowContext(ctx, `
			SELECT EXISTS (SELECT 1 FROM media_field_provenance WHERE media_id = ? AND field = ? AND source = ?)
		`, id, ArtworkLockField(slot), MutationSourceManual).Scan(&sel.Manual)
	}, func() error { return use(sel) })
}

// ArtworkSlotSelection is a slot's committed artwork decision.
type ArtworkSlotSelection struct {
	CandidateID, SourceURL string
	// Publication is the identity the committing publication recorded, or ""
	// when the applied candidate was selected without a journaled file.
	Publication string
	// Revert is the identity of the last committed revert of the slot.
	Revert string
	Manual bool
}

// HoldArtworkPublication keeps a journaled mutation ahead of any backing
// change that would make its plaintext journal inaccessible.
func (s *Store) HoldArtworkPublication() func() {
	s.artworkBackingMu.RLock()
	return s.artworkBackingMu.RUnlock
}

// finishArtworkPublications runs with the publication barrier held and the
// store lock released so recovery can take the normal artwork and owner locks.
func (s *Store) finishArtworkPublications(ctx context.Context, libraryID LibraryID) error {
	s.mu.RLock()
	if err := s.guardLocked(); err != nil {
		s.mu.RUnlock()
		return err
	}
	reconciler, ok := s.encDerivativeReconciler.(interface {
		FinishLibraryArtworkPublications(context.Context, LibraryID, []MediaID) error
	})
	if !ok {
		s.mu.RUnlock()
		return nil
	}
	ids, err := queryIDs[MediaID](ctx, s.catalogR, `
		SELECT m.id FROM media m JOIN library l ON l.id = m.library_id
		WHERE l.id = ? AND l.encrypted = 0
	`, libraryID)
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	return reconciler.FinishLibraryArtworkPublications(ctx, libraryID, ids)
}

// ReconcileArtworkCandidatePreviews clears old plaintext previews, including
// caches from before the encryption gate and from interrupted backing changes.
func (s *Store) ReconcileArtworkCandidatePreviews(ctx context.Context) error {
	s.artworkBackingMu.Lock()
	defer s.artworkBackingMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	return s.reconcileArtworkCandidatePreviewsLocked(ctx)
}

func (s *Store) reconcileArtworkCandidatePreviewsLocked(ctx context.Context) error {
	if err := s.reconcileEncryptedEntityArtworkLocked(ctx); err != nil {
		return err
	}
	if reconciler, ok := s.encDerivativeReconciler.(interface {
		DiscardArtworkPublications([]MediaID) error
	}); ok {
		ids, err := queryIDs[MediaID](ctx, s.catalogR, `
			SELECT m.id FROM media m JOIN library l ON l.id = m.library_id WHERE l.encrypted != 0
		`)
		if err != nil {
			return err
		}
		for _, plane := range s.registeredEncryptedPlanesLocked() {
			private, err := queryIDs[MediaID](ctx, plane.reader, "SELECT id FROM media")
			if err != nil {
				return err
			}
			ids = append(ids, private...)
		}
		if err := reconciler.DiscardArtworkPublications(ids); err != nil {
			return err
		}
	}
	reconciler, ok := s.encDerivativeReconciler.(interface {
		ReconcileArtworkCandidatePreviews([]string) error
	})
	if !ok {
		return nil
	}
	// Only a candidate on a shared, unencrypted Library can own a plaintext
	// preview. Candidates in sealed catalogs need never be enumerated.
	ids, err := queryIDs[string](ctx, s.catalogR, `
		SELECT c.id
		FROM artwork_candidate c JOIN media m ON m.id = c.media_id
		JOIN library l ON l.id = m.library_id
		WHERE l.encrypted = 0
	`)
	if err != nil {
		return err
	}
	return reconciler.ReconcileArtworkCandidatePreviews(ids)
}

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
	var exec sqlExecer = plane.writer
	owner := ExpectedArtworkOwner(ctx)
	var tx *sql.Tx
	if owner != "" {
		release, err := s.holdArtworkLibraryLive(ctx, plane, owner)
		if err != nil {
			return err
		}
		defer release()
		tx, err = plane.writer.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := checkArtworkOwnerOnPlane(ctx, tx, plane, mediaID, owner); err != nil {
			return err
		}
		exec = tx
	}
	_, err = exec.ExecContext(ctx, `
		INSERT OR IGNORE INTO artwork_candidate(id, media_id, slot, source_url, plugin_id, scraper_id, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ArtworkCandidateID(mediaID, slot, sourceURL), mediaID, slot, sourceURL,
		strings.TrimSpace(pluginID), strings.TrimSpace(scraperID), timeToMillis(time.Now().UTC()))
	if err == nil && tx != nil {
		return tx.Commit()
	}
	return err
}

// MarkArtworkCandidateApplied marks one candidate as the materialized image
// for its Media/slot pair and clears every sibling in the same transaction.
func (s *Store) MarkArtworkCandidateApplied(ctx context.Context, candidateID string) error {
	return s.markArtworkCandidateApplied(ctx, candidateID, ExpectedArtworkOwner(ctx))
}

func (s *Store) markArtworkCandidateApplied(ctx context.Context, candidateID string, libraryID LibraryID) error {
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
	candidate, plane, err := s.findArtworkCandidateLocked(ctx, candidateID)
	if err != nil {
		return err
	}
	release, err := s.holdArtworkLibraryLive(ctx, plane, libraryID)
	if err != nil {
		return err
	}
	defer release()
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if libraryID != "" {
		if err := checkArtworkOwnerOnPlane(ctx, tx, plane, candidate.MediaID, libraryID); err != nil {
			return err
		}
	}
	if err := markArtworkCandidateAppliedSQL(ctx, tx, candidateID, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func checkArtworkMediaOwner(ctx context.Context, tx *sql.Tx, mediaID MediaID, libraryID LibraryID) error {
	var exists int
	err := tx.QueryRowContext(ctx, `
		SELECT 1 FROM media m JOIN library l ON l.id = m.library_id
		WHERE m.id = ? AND m.library_id = ?
		  AND m.trashed_at_ms IS NULL AND l.trashed_at_ms IS NULL
	`, mediaID, libraryID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return errPlaneMediaNotFound
	}
	return err
}

func checkArtworkMediaRow(ctx context.Context, tx *sql.Tx, mediaID MediaID, libraryID LibraryID, includeTrashed bool) error {
	var exists int
	err := tx.QueryRowContext(ctx, `
		SELECT 1 FROM media WHERE id = ? AND library_id = ? AND (? OR trashed_at_ms IS NULL)
	`, mediaID, libraryID, includeTrashed).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return errPlaneMediaNotFound
	}
	return err
}

func checkPlaintextArtworkLibrary(ctx context.Context, tx *sql.Tx, plane catalogPlane, owner LibraryID) error {
	if plane.encrypted {
		return ErrArtworkProtected
	}
	var encrypted bool
	if err := tx.QueryRowContext(ctx, "SELECT encrypted FROM library WHERE id = ?", owner).Scan(&encrypted); err != nil {
		return err
	}
	if encrypted {
		return ErrArtworkProtected
	}
	return nil
}

// holdArtworkLibraryLive keeps the authoritative shared Library row live
// throughout a private catalog mutation. Shared catalog writes check it in
// their own transaction. Call with s.mu held, before opening a private writer.
func (s *Store) holdArtworkLibraryLive(ctx context.Context, plane catalogPlane, owner LibraryID) (func(), error) {
	if !plane.encrypted || owner == "" {
		return func() {}, nil
	}
	tx, err := s.catalogW.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return nil, err
	}
	var live int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM library WHERE id = ? AND trashed_at_ms IS NULL", owner).Scan(&live)
	if err != nil {
		_ = tx.Rollback()
		if errors.Is(err, sql.ErrNoRows) {
			err = errPlaneMediaNotFound
		}
		return nil, err
	}
	return func() { _ = tx.Rollback() }, nil
}

func checkArtworkOwnerOnPlane(ctx context.Context, tx *sql.Tx, plane catalogPlane, mediaID MediaID, owner LibraryID) error {
	if plane.encrypted {
		return checkArtworkMediaRow(ctx, tx, mediaID, owner, false)
	}
	return checkArtworkMediaOwner(ctx, tx, mediaID, owner)
}

// checkArtworkOwnerLive is checkArtworkOwnerOnPlane for a mutation that
// already reserved the catalog writer: a private plane's shared Library row
// is checked on that reservation rather than a second catalog transaction.
func checkArtworkOwnerLive(ctx context.Context, catalog, tx *sql.Tx, plane catalogPlane, mediaID MediaID, owner LibraryID) error {
	if plane.encrypted {
		var live int
		err := catalog.QueryRowContext(ctx, "SELECT 1 FROM library WHERE id = ? AND trashed_at_ms IS NULL", owner).Scan(&live)
		if errors.Is(err, sql.ErrNoRows) {
			return errPlaneMediaNotFound
		}
		if err != nil {
			return err
		}
	}
	return checkArtworkOwnerOnPlane(ctx, tx, plane, mediaID, owner)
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

// ArtworkFilePublication stages a replacement before the catalog commits and
// materializes it after the commit. Abort discards only this publication.
type ArtworkFilePublication struct {
	Stage      func() (abort func() error, err error)
	Finish     func() error
	NeedsWrite bool
	// ID is unique to this publication. The catalog commit records it, so
	// recovery completes only a staged file whose selection committed.
	ID string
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
	// WithPublication is mandatory. It serializes durable file staging,
	// catalog commit, and final publication with the slot's other writers and
	// readers, and every guard that writes a file under it re-resolves
	// WriteFilter live. Its Stage captures the current file state, publishes
	// the replacement, and returns a rollback that must be usable even when
	// publication returns an error after changing files.
	WithPublication func(context.Context, func(ArtworkFilePublication) error) error
	// WriteFilter is the caller's Library write policy, resolved live under
	// the catalog writer that commits the pin. It is mandatory: the zero
	// value grants no Library, so an apply built without one is refused.
	WriteFilter LibraryFilter
}

// ApplyArtworkCandidate is the failure-atomic boundary for an uploaded image.
// The file callback runs before catalog publication and returns its exact
// rollback. If any catalog or append-only activity write fails, both catalog
// and files are restored. The deterministic candidate ID makes an immediate
// retry after a lost response converge without re-importing; each real
// applied-state transition receives its own activity operation ID.
//
// The pick is reserved before WithPublication normalizes the image with no
// lock held: the reservation resolves the caller's write scope live and
// records the Media's insert sequence and the slot's revision. The publish
// rechecks scope, plaintext Library, MediaSeq and slot revision under the
// catalog writer and refuses with ErrArtworkSlotChanged when either moved.
func (s *Store) ApplyArtworkCandidate(ctx context.Context, apply ArtworkCandidateApply) error {
	if apply.WithPublication == nil {
		return ValidationError("artwork publication is required")
	}
	if apply.MediaID == "" {
		return ValidationError("media ID is required")
	}
	reservation, err := s.reserveArtworkSlot(ctx, apply.MediaID, strings.TrimSpace(apply.Slot), apply.Activity.LibraryID, apply.WriteFilter)
	if err != nil {
		return err
	}
	return apply.WithPublication(WithArtworkWriteFilter(ctx, apply.WriteFilter), func(publication ArtworkFilePublication) error {
		return s.applyArtworkCandidate(ctx, apply, publication, reservation)
	})
}

// ErrArtworkSlotChanged refuses a pick whose Media was recreated or whose
// slot was picked, reverted or relocked after the pick was reserved.
var ErrArtworkSlotChanged = errors.New("artwork changed while the pick was prepared")

// artworkSlotReservation is the catalog state a pick was reserved against.
type artworkSlotReservation struct {
	mediaSeq int64
	revision string
}

// reserveArtworkSlot refuses a caller whose write scope cannot reach the
// Media before any image work starts, and records what the publish rechecks.
func (s *Store) reserveArtworkSlot(ctx context.Context, mediaID MediaID, slot string, owner LibraryID, filter LibraryFilter) (artworkSlotReservation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return artworkSlotReservation{}, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return artworkSlotReservation{}, err
	}
	if owner != "" && plane.libraryID != owner {
		return artworkSlotReservation{}, errPlaneMediaNotFound
	}
	tx, _, release, err := s.beginArtworkOwnerWrite(ctx, plane, mediaID, plane.libraryID, filter)
	if err != nil {
		return artworkSlotReservation{}, err
	}
	defer release()
	return readArtworkSlotReservation(ctx, tx, plane, mediaID, slot)
}

// readArtworkSlotReservation reads the Media's insert sequence, which a
// deleted and recreated Media never reuses, and the slot's committed
// decision: applied candidate and publication, lock source and last revert.
func readArtworkSlotReservation(ctx context.Context, tx *sql.Tx, plane catalogPlane, mediaID MediaID, slot string) (artworkSlotReservation, error) {
	var r artworkSlotReservation
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE((SELECT seq FROM media_insert_seq WHERE media_id = ?), 0)`, mediaID,
	).Scan(&r.mediaSeq); err != nil {
		return artworkSlotReservation{}, err
	}
	revert := `''`
	if !plane.encrypted {
		// Revert journals exist only for plaintext Libraries.
		revert = `COALESCE((SELECT revert_id FROM artwork_revert WHERE media_id = ?1 AND slot = ?2), '')`
	}
	err := tx.QueryRowContext(ctx, `
		SELECT COALESCE((SELECT group_concat(id || '@' || publication_id, ',') FROM (
		         SELECT id, publication_id FROM artwork_candidate
		         WHERE media_id = ?1 AND slot = ?2 AND applied = 1 ORDER BY id)), '')
		    || '|' || COALESCE((SELECT source FROM media_field_provenance WHERE media_id = ?1 AND field = ?3), '')
		    || '|' || `+revert,
		mediaID, slot, ArtworkLockField(slot)).Scan(&r.revision)
	if err != nil {
		return artworkSlotReservation{}, err
	}
	return r, nil
}

// ArtworkFence is the catalog state an artwork file operation started against:
// the Media's insert sequence, which a deleted and recreated Media never
// reuses, and one revision per slot. An undo journal records it so recovery
// can tell that the Media or a slot moved on (CORE-3751).
type ArtworkFence struct {
	MediaSeq      int64             `json:"mediaSeq"`
	SlotRevisions map[string]string `json:"slotRevisions"`
}

// ReadArtworkFence reads the fence for a Media across slots. found is false
// when the Media is in no open catalog (deleted, or in a Sealed Library).
func (s *Store) ReadArtworkFence(ctx context.Context, mediaID MediaID, slots []string) (fence ArtworkFence, found bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ArtworkFence{}, false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return ArtworkFence{}, false, nil
	}
	tx, err := plane.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ArtworkFence{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	fence.SlotRevisions = make(map[string]string, len(slots))
	for _, slot := range slots {
		r, err := readArtworkSlotReservation(ctx, tx, plane, mediaID, slot)
		if err != nil {
			return ArtworkFence{}, false, err
		}
		fence.MediaSeq = r.mediaSeq
		fence.SlotRevisions[slot] = r.revision
	}
	return fence, fence.MediaSeq != 0, nil
}

func (s *Store) applyArtworkCandidate(ctx context.Context, apply ArtworkCandidateApply, publication ArtworkFilePublication, reservation artworkSlotReservation) error {
	finish, repairFile, publicationID := publication.Finish, publication.NeedsWrite, publication.ID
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
	if publication.Stage == nil {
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
	applied, owner, err := s.artworkCandidateApplied(ctx, mediaID, candidateID, activity.LibraryID)
	if err != nil {
		return err
	}
	activity.LibraryID = owner
	if applied && finish != nil {
		manual, err := s.ArtworkSlotManual(ctx, mediaID, slot)
		if err != nil {
			return err
		}
		applied = manual && !repairFile
	}
	if applied {
		// A retry, or a re-upload after "revert to provider" unlocked the
		// slot: the upload is still a manual pick, so keep the slot locked.
		return s.lockArtworkSlot(ctx, mediaID, slot, activity.LibraryID, finish != nil, apply.WriteFilter)
	}
	operationID, err := newArtworkCandidateApplyOperationID()
	if err != nil {
		return err
	}
	activity.OperationID = operationID
	rollbackArtwork, err := publication.Stage()
	if err != nil {
		return errors.Join(err, rollbackArtworkCandidate(rollbackArtwork))
	}
	if rollbackArtwork == nil {
		return ValidationError("artwork rollback is required")
	}

	// File rollback can recheck ownership through the Store. Release the
	// catalog lease first, including on a failed publish or closed Store.
	published, err := s.publishArtworkCandidate(ctx, mediaID, slot, sourceURL, candidateID, publicationID, activity, finish != nil, repairFile, apply.WriteFilter, reservation)
	if !published {
		return errors.Join(err, rollbackArtworkCandidate(rollbackArtwork))
	}
	if err == nil && finish != nil {
		return finish()
	}
	return err
}

func (s *Store) publishArtworkCandidate(ctx context.Context, mediaID MediaID, slot, sourceURL, candidateID, publicationID string, activity ActivityEntry, plaintext, repairFile bool, filter LibraryFilter, reservation artworkSlotReservation) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return false, err
	}
	if plane.encrypted {
		// The shared activity index keeps only the opaque operation and
		// Library identifiers; the Media ID stays on the private plane.
		activity.TargetID = ""
	}
	tx, live, release, err := s.beginArtworkOwnerWrite(ctx, plane, mediaID, activity.LibraryID, filter)
	if err != nil {
		return false, err
	}
	defer release()
	if plaintext {
		if err := checkPlaintextArtworkLibrary(ctx, tx, plane, activity.LibraryID); err != nil {
			return false, err
		}
	}
	current, err := readArtworkSlotReservation(ctx, tx, plane, mediaID, slot)
	if err != nil {
		return false, err
	}
	if current != reservation {
		return false, ErrArtworkSlotChanged
	}
	prior, err := loadArtworkCandidateApplyState(ctx, tx, mediaID, slot, candidateID)
	if err != nil {
		return false, err
	}
	if prior.candidateApplied && (!plaintext || (prior.lockSource == string(MutationSourceManual) && !repairFile)) {
		return false, nil
	}
	// An upload is a manual pick: lock the slot in the same transaction so an
	// identification, refresh or rescan does not replace it.
	if err := recordFieldProvenanceTx(ctx, tx, mediaID, ArtworkLockField(slot), MutationSourceManual); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO artwork_candidate(id, media_id, slot, source_url, plugin_id, scraper_id, created_at_ms)
		VALUES (?, ?, ?, ?, '', '', ?)`,
		candidateID, mediaID, slot, sourceURL, timeToMillis(s.now().UTC())); err != nil {
		return false, err
	}
	if err := markArtworkCandidateAppliedSQL(ctx, tx, candidateID, publicationID); err != nil {
		return false, err
	}
	// The audit row commits with the pick; the activity log is appended from
	// it, never compensated for.
	outboxKey := artworkPinAuditOutboxPrefix + activity.OperationID
	if err := recordActivityOutboxTx(ctx, tx, outboxKey, activity); err != nil {
		return false, err
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return false, errors.Join(err, rollbackArtworkCandidateTransaction(tx))
	}
	if err := s.publishActivityOutboxLocked(context.WithoutCancel(ctx), plane.writer, outboxKey, activity); err != nil {
		// The pick committed; the next activity read appends the audit row.
		slog.Warn("artwork pin activity append deferred to the outbox", "operation", activity.OperationID, "error", err)
	}
	return true, nil
}

func newArtworkCandidateApplyOperationID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "artwork-apply-" + hex.EncodeToString(raw[:]), nil
}

func (s *Store) artworkCandidateApplied(ctx context.Context, mediaID MediaID, candidateID string, libraryID LibraryID) (bool, LibraryID, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, "", err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return false, "", err
	}
	if libraryID != "" && plane.libraryID != libraryID {
		return false, "", errPlaneMediaNotFound
	}
	var applied int
	err = plane.reader.QueryRowContext(ctx, `SELECT applied FROM artwork_candidate WHERE id = ?`, candidateID).Scan(&applied)
	if errors.Is(err, sql.ErrNoRows) {
		return false, plane.libraryID, nil
	}
	return applied != 0, plane.libraryID, err
}

func rollbackArtworkCandidate(rollback func() error) error {
	if rollback == nil {
		return nil
	}
	return rollback()
}

func rollbackArtworkCandidateTransaction(tx *sql.Tx) error {
	err := tx.Rollback()
	if errors.Is(err, sql.ErrTxDone) {
		return nil
	}
	return err
}

type artworkCandidateApplyState struct {
	candidateApplied bool
	// lockSource is the slot's recorded provenance source before the apply,
	// or "" when it had none.
	lockSource string
}

func loadArtworkCandidateApplyState(
	ctx context.Context,
	tx *sql.Tx,
	mediaID MediaID,
	slot, candidateID string,
) (artworkCandidateApplyState, error) {
	var state artworkCandidateApplyState
	err := tx.QueryRowContext(ctx,
		`SELECT applied FROM artwork_candidate WHERE id = ?`, candidateID,
	).Scan(&state.candidateApplied)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return artworkCandidateApplyState{}, err
	}
	err = tx.QueryRowContext(ctx,
		`SELECT source FROM media_field_provenance WHERE media_id = ? AND field = ?`,
		mediaID, ArtworkLockField(slot)).Scan(&state.lockSource)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return artworkCandidateApplyState{}, err
	}
	return state, nil
}

// markArtworkCandidateAppliedSQL replaces the publication identity too: an
// apply without a journaled file leaves nothing for recovery to complete.
func markArtworkCandidateAppliedSQL(ctx context.Context, tx *sql.Tx, candidateID, publicationID string) error {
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
	_, err := tx.ExecContext(ctx,
		`UPDATE artwork_candidate SET applied = 1, publication_id = ? WHERE id = ?`, publicationID, candidateID)
	return err
}

// lockArtworkSlot records a manual source for one Media artwork slot.
func (s *Store) lockArtworkSlot(ctx context.Context, mediaID MediaID, slot string, libraryID LibraryID, plaintext bool, filter LibraryFilter) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return err
	}
	tx, live, release, err := s.beginArtworkOwnerWrite(ctx, plane, mediaID, libraryID, filter)
	if err != nil {
		return err
	}
	defer release()
	if plaintext {
		if err := checkPlaintextArtworkLibrary(ctx, tx, plane, libraryID); err != nil {
			return err
		}
	}
	if err := recordFieldProvenanceTx(ctx, tx, mediaID, ArtworkLockField(slot), MutationSourceManual); err != nil {
		return err
	}
	return s.commitLibraryWrite(tx, live)
}

// beginArtworkOwnerWrite reserves the catalog writer ahead of the Media's
// plane writer, resolves the caller's write policy live on that
// reservation, and checks that the Media still belongs to owner. The policy
// stays fixed until the returned transaction commits through
// commitLibraryWrite.
func (s *Store) beginArtworkOwnerWrite(ctx context.Context, plane catalogPlane, mediaID MediaID, owner LibraryID, filter LibraryFilter) (*sql.Tx, LibraryFilter, func(), error) {
	catalog, tx, release, err := s.beginCatalogPlaneWrite(ctx, plane)
	if err != nil {
		return nil, LibraryFilter{}, nil, err
	}
	live, err := s.liveLibraryWriteFilter(ctx, catalog, filter)
	if err == nil {
		var visible map[MediaID]Media
		visible, err = visibleLibraryWriteMedia(ctx, plane.writeMediaReaders(catalog, tx), []MediaID{mediaID}, filter, live)
		if _, ok := visible[mediaID]; err == nil && !ok {
			err = errPlaneMediaNotFound
		}
	}
	if err == nil {
		err = checkArtworkOwnerLive(ctx, catalog, tx, plane, mediaID, owner)
	}
	if err != nil {
		release()
		return nil, LibraryFilter{}, nil, err
	}
	return tx, live, release, nil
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
	candidate, _, err := s.ArtworkCandidateWithOwner(ctx, candidateID, filter)
	return candidate, err
}

// ArtworkCandidateWithOwner returns the Library used to authorize reading the
// candidate so a later file operation can require the same owner.
func (s *Store) ArtworkCandidateWithOwner(ctx context.Context, candidateID string, filter LibraryFilter) (ArtworkCandidate, LibraryID, error) {
	if strings.TrimSpace(candidateID) == "" {
		return ArtworkCandidate{}, "", ValidationError("artwork candidate not found")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ArtworkCandidate{}, "", err
	}
	candidate, plane, err := s.findArtworkCandidateLocked(ctx, strings.TrimSpace(candidateID))
	if err != nil {
		return ArtworkCandidate{}, "", err
	}
	media, err := s.visibleMediaSQLFrom(ctx, plane.reader, candidate.MediaID, filter)
	if err != nil {
		return ArtworkCandidate{}, "", ValidationError("artwork candidate not found")
	}
	return candidate, media.LibraryID, nil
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

// ArtworkUploadRef names an uploaded artwork candidate by its Media and source.
type ArtworkUploadRef struct {
	MediaID   MediaID
	SourceURL string
}

// AllArtworkUploadRefs lists every uploaded candidate row, so the artwork
// service can tell kept upload originals that no row names from live ones
// (server-internal callers only; sealed Libraries' rows are unreadable here).
func (s *Store) AllArtworkUploadRefs(ctx context.Context) ([]ArtworkUploadRef, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	var refs []ArtworkUploadRef
	for _, plane := range s.allCatalogPlanesLocked() {
		// The prefix holds no LIKE wildcard.
		rows, err := plane.reader.QueryContext(ctx,
			`SELECT media_id, source_url FROM artwork_candidate WHERE source_url LIKE ?`,
			UploadedArtworkSourcePrefix+"%")
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var ref ArtworkUploadRef
			if err := rows.Scan(&ref.MediaID, &ref.SourceURL); err != nil {
				_ = rows.Close()
				return nil, err
			}
			refs = append(refs, ref)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return refs, nil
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
