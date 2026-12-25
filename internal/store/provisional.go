package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

// ProvisionalExternalIDScheme is the External ID scheme under which the
// proxy-tee keys a provisional Media to its origin feed entry's GUID
// (ADR-0052 §2.2: "a Media row keyed by GUID External ID"). It is a generic
// file-provenance scheme (invariant #1 — no podcast vocabulary); the GUID is
// already an External ID, and the value never holds a secret URL.
const ProvisionalExternalIDScheme = "provisional-guid"

func provisionalGUIDExternalID(key string) string {
	if id, guid, ok := strings.Cut(key, "\x00"); ok {
		return id + "\x00" + feedGUIDExternalID(guid)
	}
	return feedGUIDExternalID(key)
}

// provisionalMediaID derives a stable, durable Media ID from the (libraryID,
// GUID) of a provisional play. Unlike a scanned file's ID,
// which is content-fingerprint-derived (mediaIDForFingerprint), a provisional
// Media has no fingerprint yet — so its ID is keyed by the feed entry's GUID
// External ID, and is PRESERVED unchanged across promotion to archived (only
// the file's fingerprint + provisional flag flip). Do not change this derivation
// or existing provisional Media IDs would silently fork.
func provisionalMediaID(libraryID LibraryID, guid string) MediaID {
	sum := sha256.Sum256([]byte(string(libraryID) + "\x00" + guid))
	return MediaID("media-prov-" + hex.EncodeToString(sum[:])[:20])
}

// ProvisionalMediaID returns the stable identity used by the proxy lifecycle
// coordinator before it mutates durable provisional state.
//
// The GUID is the feed's exact key (CORE-0706): it is never trimmed, so the
// proxy, the feed catalogue and RegisterProvisionalMedia all derive the same
// Media ID from the same bytes and concurrent paths converge on one Media.
func ProvisionalMediaID(libraryID LibraryID, guid string) MediaID {
	return provisionalMediaID(libraryID, guid)
}

// ErrEncryptedLibraryProvisionalMedia refuses a provisional feed Media in an
// Encrypted Library (CORE-0706): its title, tee path and GUID External ID
// would otherwise be written to the shared catalog in plaintext.
var ErrEncryptedLibraryProvisionalMedia = ValidationError("provisional feed Media are not available in an Encrypted Library yet")

// provisionalLibraryTx admits a provisional Media only into an existing
// plaintext Library.
func provisionalLibraryTx(ctx context.Context, tx *sql.Tx, libraryID LibraryID) error {
	var encrypted int
	err := tx.QueryRowContext(ctx, "SELECT encrypted FROM library WHERE id = ?", libraryID).Scan(&encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("library not found")
	}
	if err != nil {
		return err
	}
	if encrypted != 0 {
		return ErrEncryptedLibraryProvisionalMedia
	}
	return nil
}

// ErrProvisionalRegistrationConflict means a registration attempted to revive
// an already-promoted or otherwise non-provisional Media.
var ErrProvisionalRegistrationConflict = errors.New("provisional media is no longer refreshable")

// provisionalFingerprint is the placeholder content_fingerprint a provisional
// media_file carries until tee completion computes the real one. content_
// fingerprint is the media_file PRIMARY KEY, so the placeholder must be unique
// per provisional row; deriving it from the Media ID guarantees that and keeps
// it collision-free against any real "sha256:" fingerprint.
func provisionalFingerprint(mediaID MediaID) string {
	return "provisional:" + string(mediaID)
}

// ProvisionalMedia describes a first-play provisional Media to materialize.
// The origin enclosure URL is deliberately NOT a field: it is
// a server-only secret (invariant #5/#7) held by the proxy-tee out of the DB,
// never persisted in plaintext and never reachable by a client.
type ProvisionalMedia struct {
	LibraryID LibraryID
	// MediaID, when non-empty, binds the provisional file to an existing
	// catalogued Media (for example an adopted download whose file later went
	// missing) that already carries the matching ProvisionalExternalIDScheme
	// key. When empty, the Media ID is derived from (LibraryID, GUID).
	MediaID MediaID
	// GUID is the feed entry's identity External ID; it keys the
	// durable Media ID so resume/queue refs survive promotion.
	GUID  string
	Title string
	// Container/Codec seed the playback decision before the real probe lands;
	// the audio class is the common case (podcast enclosures), but the caller
	// supplies both so this stays domain-agnostic.
	Container string
	Codec     string
	Class     MediaClass
	// TeePath is where the proxy-tee writes the growing copy. It is the
	// provisional media_file's path until promotion moves the file into place.
	TeePath string
}

// CreateProvisionalMedia materializes a provisional Media on first play:
// a Media row keyed by GUID External ID with a media_file
// attached at the tee target path, provisional = 1 and fingerprint pending. It
// is idempotent on the (LibraryID, GUID)-derived Media ID — a second first-play
// of the same entry returns the existing provisional Media rather than forking
// it. The returned Media ID is preserved unchanged through PromoteProvisionalMedia.
// Server-internal like ImportMediaFile: the calling surface resolves visibility.
func (s *Store) CreateProvisionalMedia(ctx context.Context, p ProvisionalMedia) (MediaID, error) {
	// Authority face: a provisional Media is a catalog-identity row
	// (`INSERT INTO media`); authoring it is main-only.
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return "", err
	}
	if p.LibraryID == "" {
		return "", ValidationError("library ID is required")
	}
	if strings.TrimSpace(p.GUID) == "" {
		return "", ValidationError("provisional GUID is required")
	}
	if p.Title == "" {
		return "", ValidationError("media title is required")
	}
	if p.TeePath == "" {
		return "", ValidationError("tee path is required")
	}
	if p.Container == "" {
		p.Container = "mp3"
	}
	if p.Codec == "" {
		p.Codec = "mp3"
	}
	if p.Class == "" {
		p.Class = MediaClassAudio
	}
	mediaID := provisionalMediaID(p.LibraryID, p.GUID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	now := time.Now().UTC()
	if err := s.createProvisionalMediaSQL(ctx, mediaID, p, now); err != nil {
		return "", err
	}
	if eventErr := s.appendMediaEventLocked(ctx, MediaEventCreated, mediaID, nil, now); eventErr != nil {
		// The Media is already persisted; a failed outbox append must not fail
		// the create (same posture as ImportMediaFile). Log it so the resulting
		// catalog/outbox divergence is visible to the operator.
		slog.Warn("media outbox event append failed", "kind", MediaEventCreated, "media", mediaID, "error", eventErr)
	}
	return mediaID, nil
}

// RegisterProvisionalMedia transactionally creates a provisional Media or
// refreshes the tee path of the still-live provisional row. It never revives an
// archived row. The previous path is returned so the caller can remove stale
// partial residue after publishing the new in-memory generation.
func (s *Store) RegisterProvisionalMedia(ctx context.Context, p ProvisionalMedia) (mediaID MediaID, previousPath string, err error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return "", "", err
	}
	if p.LibraryID == "" || strings.TrimSpace(p.GUID) == "" || p.Title == "" || p.TeePath == "" {
		return "", "", ValidationError("complete provisional registration is required")
	}
	if p.Container == "" {
		p.Container = "mp3"
	}
	if p.Codec == "" {
		p.Codec = "mp3"
	}
	if p.Class == "" {
		p.Class = MediaClassAudio
	}
	mediaID = p.MediaID
	if mediaID == "" {
		mediaID = provisionalMediaID(p.LibraryID, p.GUID)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", "", err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	if err := provisionalLibraryTx(ctx, tx, p.LibraryID); err != nil {
		return "", "", err
	}
	var one int
	var provisional int
	// Only a live file counts: a kept download a scan marked missing no longer
	// plays, so the entry streams through the proxy again (CORE-3044). A live
	// kept file sorts first and refuses the registration.
	err = tx.QueryRowContext(ctx, `
		SELECT path, provisional FROM media_file
		WHERE media_id = ? AND missing_at_ms IS NULL
		ORDER BY provisional LIMIT 1
	`, mediaID).Scan(&previousPath, &provisional)
	if err == nil {
		if provisional == 0 {
			return "", "", ErrProvisionalRegistrationConflict
		}
		if previousPath != p.TeePath {
			res, updateErr := tx.ExecContext(ctx, `
				UPDATE media_file SET path = ?, last_seen_at_ms = ?
				WHERE media_id = ? AND path = ? AND provisional = 1
			`, p.TeePath, timeToMillis(time.Now().UTC()), mediaID, previousPath)
			if updateErr != nil {
				return "", "", updateErr
			}
			if rows, _ := res.RowsAffected(); rows != 1 {
				return "", "", ErrProvisionalRegistrationConflict
			}
		}
		if isPreviewKey(p.GUID) {
			// A preview played again is live again: it leaves the trash and its
			// expiry clock restarts.
			if _, err := tx.ExecContext(ctx, `UPDATE media SET trashed_at_ms = NULL WHERE id = ? AND extra = 1`, mediaID); err != nil {
				return "", "", err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE media_file SET last_seen_at_ms = ? WHERE media_id = ? AND provisional = 1`, timeToMillis(time.Now().UTC()), mediaID); err != nil {
				return "", "", err
			}
		}
		if err := tx.Commit(); err != nil {
			return "", "", err
		}
		return mediaID, previousPath, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM media WHERE id = ?`, mediaID).Scan(&one); err == nil {
		// A file-less Media keyed by this registration's GUID External ID (a
		// catalogued entry not yet fetched) gains the provisional file in place;
		// its title and metadata stay. Any other existing row is not ours.
		// The exact GUID forms match; the trimmed forms match rows written
		// before GUIDs stopped being trimmed.
		trimmed := strings.TrimSpace(p.GUID)
		if err := tx.QueryRowContext(ctx, `
			SELECT 1 FROM media_external_id WHERE media_id = ? AND scheme = ? AND value IN (?, ?, ?, ?)
		`, mediaID, ProvisionalExternalIDScheme, provisionalGUIDExternalID(p.GUID), p.GUID,
			provisionalGUIDExternalID(trimmed), trimmed).Scan(&one); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", "", ErrProvisionalRegistrationConflict
			}
			return "", "", err
		}
		if err := insertProvisionalMediaFile(ctx, tx, mediaID, p.TeePath); err != nil {
			return "", "", err
		}
		if err := tx.Commit(); err != nil {
			return "", "", err
		}
		return mediaID, "", nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	if p.MediaID != "" {
		return "", "", ErrProvisionalRegistrationConflict
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class, mutated_by, extra)
		VALUES (?, ?, ?, 0, ?, ?, ?, 'scan', ?)
		ON CONFLICT(id) DO NOTHING
	`, mediaID, p.LibraryID, p.Title, p.Container, p.Codec, p.Class, isPreviewKey(p.GUID)); err != nil {
		return "", "", err
	}
	if err := insertProvisionalMediaFile(ctx, tx, mediaID, p.TeePath); err != nil {
		return "", "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO media_external_id(media_id, scheme, value) VALUES (?, ?, ?)`, mediaID, ProvisionalExternalIDScheme, provisionalGUIDExternalID(p.GUID)); err != nil {
		return "", "", err
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return mediaID, "", nil
}

func insertProvisionalMediaFile(ctx context.Context, tx *sql.Tx, mediaID MediaID, teePath string) error {
	// A promotion keeps the provisional row ID, so a file a scan marked
	// missing can hold it: that row turns provisional again at the new tee path
	// (CORE-3044). Callers have already refused any live file.
	res, err := tx.ExecContext(ctx, `
		INSERT INTO media_file(id, content_fingerprint, media_id, path, provisional, last_seen_at_ms)
		VALUES (?, ?, ?, ?, 1, ?)
		ON CONFLICT(id) DO UPDATE SET content_fingerprint = excluded.content_fingerprint,
		  path = excluded.path, provisional = 1, missing_at_ms = NULL,
		  last_seen_at_ms = excluded.last_seen_at_ms
		WHERE media_file.media_id = excluded.media_id AND media_file.missing_at_ms IS NOT NULL
	`, provisionalFingerprint(mediaID), provisionalFingerprint(mediaID), mediaID, teePath, timeToMillis(time.Now().UTC()))
	if err != nil {
		return err
	}
	if rows, _ := res.RowsAffected(); rows != 1 {
		return ErrProvisionalRegistrationConflict
	}
	return nil
}

// IsProvisionalMediaFile reports whether a file is a provisional placeholder:
// its bytes are an in-progress proxy-tee copy, never a direct-play source.
func IsProvisionalMediaFile(file MediaFile) bool {
	return strings.HasPrefix(file.ContentFingerprint, "provisional:")
}

// CompensateProvisionalMediaRegistration reverses only the exact provisional
// path written by a registration that could not publish its in-memory stream.
// A refresh restores its previous path; a new registration removes its file,
// and also its Media row unless a catalogued subscription entry binds that row
// or keepMedia says the Media predates the registration (a removal may already
// have cascaded the entry binding; the registration attached a file to a Media
// it did not create).
func (s *Store) CompensateProvisionalMediaRegistration(ctx context.Context, mediaID MediaID, registeredPath, previousPath string, keepMedia bool) (bool, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return false, err
	}
	if mediaID == "" || registeredPath == "" {
		return false, ValidationError("complete provisional registration compensation is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	if previousPath == "" {
		return s.compensateNewProvisionalRegistration(ctx, mediaID, registeredPath, keepMedia)
	}
	res, err := s.catalogW.ExecContext(ctx, `
		UPDATE media_file SET path = ?
		WHERE media_id = ? AND content_fingerprint = ? AND path = ? AND provisional = 1
	`, previousPath, mediaID, provisionalFingerprint(mediaID), registeredPath)
	if err != nil {
		return false, err
	}
	rows, err := res.RowsAffected()
	return rows == 1, err
}

func (s *Store) compensateNewProvisionalRegistration(ctx context.Context, mediaID MediaID, registeredPath string, keepMedia bool) (bool, error) {
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
		DELETE FROM media_file
		WHERE media_id = ? AND content_fingerprint = ? AND path = ? AND provisional = 1
		  AND (SELECT COUNT(*) FROM media_file WHERE media_id = ?) = 1
	`, mediaID, provisionalFingerprint(mediaID), registeredPath, mediaID)
	if err != nil {
		return false, err
	}
	if rows, err := res.RowsAffected(); err != nil || rows != 1 {
		return false, err
	}
	if !keepMedia {
		if _, err := tx.ExecContext(ctx, `
		DELETE FROM media
		WHERE id = ?
		  AND NOT EXISTS (SELECT 1 FROM media_file WHERE media_id = ?)
		  AND NOT EXISTS (SELECT 1 FROM subscription_entry WHERE media_id = ?)
	`, mediaID, mediaID, mediaID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) createProvisionalMediaSQL(ctx context.Context, mediaID MediaID, p ProvisionalMedia, now time.Time) error {
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := provisionalLibraryTx(ctx, tx, p.LibraryID); err != nil {
		return err
	}
	// Idempotent on the GUID-derived ID: a re-play of the same entry must not
	// fork the Media or overwrite a title an importer/identification set. The
	// ON CONFLICT is a no-op (id stays, provisional flag untouched) so a
	// provisional already mid-promotion is never reset.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class, mutated_by)
		VALUES (?, ?, ?, 0, ?, ?, ?, 'scan')
		ON CONFLICT(id) DO NOTHING
	`, mediaID, p.LibraryID, p.Title, p.Container, p.Codec, p.Class); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO media_file(id, content_fingerprint, media_id, path, provisional, last_seen_at_ms)
		VALUES (?, ?, ?, ?, 1, ?)
		ON CONFLICT(content_fingerprint) DO NOTHING
	`, provisionalFingerprint(mediaID), provisionalFingerprint(mediaID), mediaID, p.TeePath, timeToMillis(now)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO media_external_id(media_id, scheme, value)
		VALUES (?, ?, ?)
	`, mediaID, ProvisionalExternalIDScheme, provisionalGUIDExternalID(p.GUID)); err != nil {
		return err
	}
	return tx.Commit()
}

// PromoteProvisionalMedia promotes a provisional Media to archived in place on
// tee completion: the media_file's placeholder fingerprint is
// replaced with the real content_fingerprint, its path is updated to the final
// in-place location, and provisional flips 1 → 0 — all WITHOUT re-keying the
// Media, so every queue/resume/Snapshot reference made while streaming survives.
// It is a no-op-safe upsert keyed by Media ID; a Media with no provisional file
// (already promoted, or never provisional) is left untouched and reports no error.
// An abandoned partial is NEVER promoted: the proxy-tee only calls this on a full,
// verified body.
func (s *Store) PromoteProvisionalMedia(ctx context.Context, mediaID MediaID, contentFingerprint, finalPath string) error {
	_, err := s.PromoteProvisionalMediaGeneration(ctx, mediaID, "", contentFingerprint, "", finalPath)
	return err
}

// ProvisionalPromotionDuplicateError means another live Media owns the content
// identity. KeepArchive protects the file when that Media already uses finalPath.
type ProvisionalPromotionDuplicateError struct {
	KeepArchive bool
}

func (*ProvisionalPromotionDuplicateError) Error() string {
	return "provisional promotion duplicates cataloged content"
}

// PromoteProvisionalMediaGeneration promotes only the live provisional path
// observed by the caller. A supplied legacy fingerprint enables duplicate checks
// against both fingerprint schemes in the publication transaction.
func (s *Store) PromoteProvisionalMediaGeneration(ctx context.Context, mediaID MediaID, expectedTeePath, contentFingerprint, legacyFingerprint, finalPath string) (bool, error) {
	if mediaID == "" {
		return false, ValidationError("media ID is required")
	}
	if strings.TrimSpace(contentFingerprint) == "" {
		return false, ValidationError("content fingerprint is required")
	}
	if finalPath == "" {
		return false, ValidationError("final path is required")
	}
	var archivePath string
	if legacyFingerprint != "" {
		// The archive can be cataloged under its canonical path.
		archivePath, _ = filepath.EvalSymlinks(finalPath)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	// BEGIN IMMEDIATE serializes the decision and UPDATE with scan and managed
	// import admissions, even when they use a different fingerprint key.
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if legacyFingerprint != "" {
		_, duplicate, err := liveMediaFileByFingerprint(ctx, tx, contentFingerprint, legacyFingerprint)
		if err != nil {
			return false, err
		}
		if duplicate {
			// A concurrent admission can own the archive path even when the
			// duplicate was found at a different path. Read the committed catalog
			// independently of the transaction, which cancellation can roll back.
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			var keep bool
			err := s.catalogR.QueryRowContext(cleanupCtx, `
				SELECT EXISTS (SELECT 1 FROM media_file
					WHERE path IN (?, ?) AND missing_at_ms IS NULL)
			`, finalPath, archivePath).Scan(&keep)
			if err != nil {
				return false, err
			}
			return false, &ProvisionalPromotionDuplicateError{KeepArchive: keep}
		}
	}
	// The same bytes refetched after a scan marked this Media's kept file
	// missing (CORE-3044) replace that file's row, whose fingerprint is unique.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM media_file
		WHERE media_id = ? AND content_fingerprint = ? AND missing_at_ms IS NOT NULL AND provisional = 0
	`, mediaID, contentFingerprint); err != nil {
		return false, err
	}
	query := `
		UPDATE media_file
		SET content_fingerprint = ?, path = ?, provisional = 0
		WHERE media_id = ? AND content_fingerprint = ? AND provisional = 1
	`
	args := []any{contentFingerprint, finalPath, mediaID, provisionalFingerprint(mediaID)}
	if expectedTeePath != "" {
		query += " AND path = ?"
		args = append(args, expectedTeePath)
	}
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		// No provisional file for this Media (already promoted, or never
		// provisional): nothing to do, not an error.
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if eventErr := s.appendMediaEventLocked(ctx, MediaEventUpdated, mediaID, nil, time.Now().UTC()); eventErr != nil {
		// The promotion is already committed; the append must not fail it, but the
		// divergence has to be visible.
		slog.Warn("media outbox event append failed", "kind", MediaEventUpdated, "media", mediaID, "error", eventErr)
	}
	return true, nil
}

// CompensateProvisionalMediaPromotion restores exactly one just-promoted
// generation when its filesystem publication validation fails. The tuple
// predicate prevents a stale compensator from reverting a later promotion or
// any concurrent file mutation.
func (s *Store) CompensateProvisionalMediaPromotion(ctx context.Context, mediaID MediaID, contentFingerprint, finalPath, teePath string) (bool, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return false, err
	}
	if mediaID == "" || strings.TrimSpace(contentFingerprint) == "" || finalPath == "" || teePath == "" {
		return false, ValidationError("complete provisional promotion compensation is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
		UPDATE media_file
		SET content_fingerprint = ?, path = ?, provisional = 1
		WHERE media_id = ? AND content_fingerprint = ? AND path = ? AND provisional = 0
	`, provisionalFingerprint(mediaID), teePath, mediaID, contentFingerprint, finalPath)
	if err != nil {
		return false, err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if rows != 1 {
		return false, tx.Commit()
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if eventErr := s.appendMediaEventLocked(ctx, MediaEventUpdated, mediaID, nil, time.Now().UTC()); eventErr != nil {
		slog.Warn("media promotion compensation outbox event append failed", "kind", MediaEventUpdated, "media", mediaID, "error", eventErr)
	}
	return true, nil
}

// SetMediaFileProvisional marks a Media's backing file as a provisional copy
// (true) or an archived, keep-all copy (false) — ADR-0052 §2.2-2.3. The
// streaming proxy-tee sets it true when it materializes a streamed item on play, and
// clears it on promotion to a kept copy (the MediaID is preserved across
// promotion — only this flag flips). A no-op if the Media has no file yet.
func (s *Store) SetMediaFileProvisional(ctx context.Context, mediaID MediaID, provisional bool) error {
	if mediaID == "" {
		return ValidationError("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	_, err := s.catalogW.ExecContext(ctx, `
		UPDATE media_file SET provisional = ? WHERE media_id = ?
	`, boolToInt(provisional), mediaID)
	return err
}

// MediaFileProvisional reports whether the Media's backing file is a provisional
// copy. A Media with no file reports false (it is "not-downloaded", a distinct
// availability state the predicate handles by file absence, not this flag).
func (s *Store) MediaFileProvisional(ctx context.Context, mediaID MediaID) (bool, error) {
	if mediaID == "" {
		return false, ValidationError("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var provisional int
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT provisional FROM media_file WHERE media_id = ?
	`, mediaID).Scan(&provisional)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return provisional != 0, err
}

// availabilitySQL backs the "availability" Source predicate:
// the per-Media file-provenance axis over the frozen media_file.provisional
// flag. The three bands, each a generic file-provenance state (invariant #1 —
// no podcast vocabulary):
//
//   - archived             — the Media has at least one kept (provisional = 0) file.
//   - streamed-provisional — the Media has file(s) but every one is provisional
//     (a proxy-tee'd, reapable copy not yet promoted in place to archived).
//   - not-downloaded       — the Media has no file at all.
//
// It rides the exact reveal/cert/extras/Library funnel allItemsSQL uses — the
// candidate set is the same set the catalog feeds expose — so a restricted
// Library's Media never surfaces to an unrevealed scope. Called under the
// SourceItems read lock, like the other catalog feeds, so it does not lock.
func (s *Store) availabilitySQL(ctx context.Context, value string, filter LibraryFilter, limit, offset int) ([]SourceItem, error) {
	// EXISTS predicate selecting the band; an unrecognized value yields an empty
	// feed (never an error), like a missing entity.
	var bandClause string
	switch value {
	case "archived":
		bandClause = ` AND EXISTS (SELECT 1 FROM media_file f WHERE f.media_id = m.id AND f.provisional = 0)`
	case "streamed-provisional":
		bandClause = ` AND EXISTS (SELECT 1 FROM media_file f WHERE f.media_id = m.id)` +
			` AND NOT EXISTS (SELECT 1 FROM media_file f WHERE f.media_id = m.id AND f.provisional = 0)`
	case "not-downloaded":
		bandClause = ` AND NOT EXISTS (SELECT 1 FROM media_file f WHERE f.media_id = m.id)`
	default:
		return []SourceItem{}, nil
	}

	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	var visible []LibraryID
	for _, library := range libraries {
		if libraryVisible(library, filter) {
			visible = append(visible, library.ID)
		}
	}
	if len(visible) == 0 {
		return []SourceItem{}, nil
	}
	placeholders := make([]string, len(visible))
	args := make([]any, 0, len(visible)+2)
	for i, id := range visible {
		placeholders[i] = "?"
		args = append(args, id)
	}
	certClause, certArgs := certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	args = append(args, certArgs...)
	args = append(args, limit, offset)
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT m.id, m.title, m.library_id, m.duration_seconds
		FROM media m
		WHERE m.library_id IN (`+strings.Join(placeholders, ", ")+`)
		  AND m.trashed_at_ms IS NULL`+mediaExcludeExtrasClause+certClause+bandClause+`
		ORDER BY m.title COLLATE NOCASE, m.id
		LIMIT ? OFFSET ?
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []SourceItem{}
	for rows.Next() {
		var id MediaID
		var title string
		var libraryID LibraryID
		var durationSeconds int
		if err := rows.Scan(&id, &title, &libraryID, &durationSeconds); err != nil {
			return nil, err
		}
		items = append(items, SourceItem{
			ID:        id,
			Kind:      "media",
			Title:     title,
			LibraryID: libraryID,
			Summary:   mediaDurationSummary(durationSeconds),
		})
	}
	return items, rows.Err()
}
