package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"
)

// MaxBackupPairingKeyBytes bounds a capture upload's pairing key. Clients send
// an asset identifier, which is far shorter.
const MaxBackupPairingKeyBytes = 256

// normalizeBackupPairing checks a capture upload's pairing fields (ADR-0045
// amendment A.2.2). The key is opaque and compared for equality within one
// Library; a motion part needs a key and is a video, which an empty class
// defaults to.
func normalizeBackupPairing(req *BackupIngestRequest) error {
	req.PairingKey = strings.TrimSpace(req.PairingKey)
	if len(req.PairingKey) > MaxBackupPairingKeyBytes || strings.ContainsFunc(req.PairingKey, unicode.IsControl) {
		return ValidationError("pairing key is invalid")
	}
	switch req.PartRole {
	case "":
	case PartRoleMotion:
		if req.PairingKey == "" {
			return ValidationError("a motion part requires a pairing key")
		}
		if req.Class == "" {
			req.Class = MediaClassVideo
		}
		if req.Class != MediaClassVideo {
			return ValidationError("a motion part must be video")
		}
	default:
		return ValidationError("part role must be empty or motion")
	}
	return nil
}

// backupIngestFingerprintFresh reports whether no file in library's catalog
// plane holds fingerprint yet, so the coming import mints a new Media.
func (s *Store) backupIngestFingerprintFresh(ctx context.Context, library LibraryID, fingerprint string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, library)
	if err != nil {
		return false, err
	}
	var exists bool
	err = plane.reader.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM media_file WHERE content_fingerprint = ?)`, fingerprint).Scan(&exists)
	return !exists, err
}

// backupPairingPartner is the waiting half a new upload pairs with.
type backupPairingPartner struct {
	media       MediaID
	fingerprint string
	version     string
}

// pairBackupPart pairs an uploaded Live Photo part with its other half
// (ADR-0045 amendment A.2.2). The upload just landed as media's single file;
// its pairing key is recorded on that Media so a later half can find it. When
// the upload minted the Media (fresh) and exactly one waiting Media in the
// Library carries the same key and the other role, the halves join on the
// waiting Media, which anchored first: a motion clip becomes its Part 1 with
// role motion; a still becomes its Part 0, pushes the waiting clip to the
// motion Part and lends the Media its image facts. The upload's own Media,
// now empty, is deleted, so each half's upload answers with the same Media.
//
// Content still dedups per file before this runs: a replayed part resolves to
// the Media already holding its bytes and changes nothing. A half whose
// partner never arrives stays an ordinary single-file Media, and an ambiguous
// key (two waiting candidates) pairs nothing.
func (s *Store) pairBackupPart(ctx context.Context, media Media, file MediaFile, req BackupIngestRequest, fresh bool) (Media, MediaFile, error) {
	paired, err := s.pairBackupPartLocked(ctx, media, &file, req, fresh)
	if errors.Is(err, errBackupPairingRaced) {
		// The upload stays its own valid Media rather than fail after import.
		return media, file, nil
	}
	if err != nil || paired == "" {
		return media, file, err
	}
	anchor, err := s.Media(ctx, paired, req.Filter)
	if err != nil {
		return Media{}, MediaFile{}, err
	}
	return anchor, file, nil
}

// pairBackupPartLocked does pairBackupPart's catalog write in one transaction
// and returns the anchor Media it joined, or "" when nothing paired. It
// updates file to the slot the upload ended in.
func (s *Store) pairBackupPartLocked(ctx context.Context, media Media, file *MediaFile, req BackupIngestRequest, fresh bool) (MediaID, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, media.LibraryID)
	if err != nil {
		return "", err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var single bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM media_file WHERE media_id = ? AND content_fingerprint = ?
		                 AND part_ordinal = 0 AND part_role = '' AND missing_at_ms IS NULL)
		   AND NOT EXISTS (SELECT 1 FROM media_file WHERE media_id = ? AND content_fingerprint <> ?)
	`, media.ID, file.ContentFingerprint, media.ID, file.ContentFingerprint).Scan(&single); err != nil {
		return "", err
	}
	if !single {
		// A replay of a part already paired, or bytes another Media holds.
		return "", nil
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO media_field_text(media_id, field, field_type, value) VALUES (?, ?, ?, ?)
		ON CONFLICT(media_id, field) DO NOTHING
	`, media.ID, PairingKeyField, EntityFieldText, req.PairingKey); err != nil {
		return "", err
	}
	partnerClass := MediaClassImage
	if req.PartRole == "" {
		partnerClass = MediaClassVideo
	}
	if !fresh || (req.PartRole == "" && media.Class != MediaClassImage) {
		return "", tx.Commit()
	}
	partner, ok, err := backupPairingPartnerTx(ctx, tx, media.LibraryID, media.ID, req.PairingKey, partnerClass)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", tx.Commit()
	}
	ordinal := 1
	if req.PartRole == "" {
		ordinal = 0
		if err := execBackupPairingOne(ctx, tx, `
			UPDATE media_file SET part_ordinal = 1, part_role = ?
			WHERE content_fingerprint = ? AND media_id = ? AND part_ordinal = 0 AND part_role = ''
		`, PartRoleMotion, partner.fingerprint, partner.media); err != nil {
			return "", err
		}
		if err := execBackupPairingOne(ctx, tx, `
			UPDATE media SET (title, duration_seconds, container, codec, video_width, video_height, media_class) =
			  (SELECT title, duration_seconds, container, codec, video_width, video_height, media_class FROM media WHERE id = ?)
			WHERE id = ?
		`, media.ID, partner.media); err != nil {
			return "", err
		}
	}
	if err := execBackupPairingOne(ctx, tx, `
		UPDATE media_file SET media_id = ?, version_label = ?, part_ordinal = ?, part_role = ?
		WHERE content_fingerprint = ? AND media_id = ?
	`, partner.media, partner.version, ordinal, req.PartRole, file.ContentFingerprint, media.ID); err != nil {
		return "", err
	}
	if err := execBackupPairingOne(ctx, tx, `
		DELETE FROM media WHERE id = ? AND NOT EXISTS (SELECT 1 FROM media_file WHERE media_id = ?)
	`, media.ID, media.ID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	file.MediaID, file.VersionLabel, file.PartOrdinal, file.PartRole = partner.media, partner.version, ordinal, req.PartRole
	return partner.media, nil
}

// backupPairingPartnerTx finds the one waiting Media in library, other than
// self, that carries key and is a single available file of class at Part 0
// with no role. Two or more candidates pair nothing (fail closed).
func backupPairingPartnerTx(ctx context.Context, tx *sql.Tx, library LibraryID, self MediaID, key string, class MediaClass) (backupPairingPartner, bool, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT m.id, f.content_fingerprint, f.version_label
		FROM media m
		JOIN media_field_text k ON k.media_id = m.id AND k.field = ? AND k.value = ?
		JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL AND f.part_ordinal = 0 AND f.part_role = ''
		WHERE m.library_id = ? AND m.id <> ? AND m.trashed_at_ms IS NULL AND m.media_class = ?
		  AND NOT EXISTS (SELECT 1 FROM media_file o WHERE o.media_id = m.id AND o.id <> f.id)
		LIMIT 2
	`, PairingKeyField, key, library, self, class)
	if err != nil {
		return backupPairingPartner{}, false, err
	}
	defer rows.Close()
	var found []backupPairingPartner
	for rows.Next() {
		var p backupPairingPartner
		if err := rows.Scan(&p.media, &p.fingerprint, &p.version); err != nil {
			return backupPairingPartner{}, false, err
		}
		found = append(found, p)
	}
	if err := rows.Err(); err != nil || len(found) != 1 {
		return backupPairingPartner{}, false, err
	}
	return found[0], true, nil
}

// errBackupPairingRaced reports a pairing write that matched no row because
// the catalog moved under it. The transaction rolls back and the upload is
// answered unpaired, as its own single Media.
var errBackupPairingRaced = errors.New("backup pairing target changed")

func execBackupPairingOne(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errBackupPairingRaced
	}
	return nil
}
