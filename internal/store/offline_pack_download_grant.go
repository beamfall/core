package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"time"
)

const offlinePackDownloadGrantLimit = 32

var ErrOfflinePackDownloadThrottled = errors.New("offline pack downloads throttled")

// OfflinePackDownloadTarget identifies a Part of the Version frozen by the pack.
type OfflinePackDownloadTarget struct {
	PackID      OfflinePackID
	MediaID     MediaID
	PartOrdinal int
}

// OfflinePackDownloadBinding ties a frozen Part to its issuing Session,
// Profile and Device and the pack revision that was authorized.
type OfflinePackDownloadBinding struct {
	OfflinePackDownloadTarget
	SessionID        SessionID
	ProfileID        ProfileID
	DeviceID         DeviceID
	ManifestRevision uint64
	RequiresReveal   bool // Live visibility check supplied at redemption.
}

const liveOfflinePackDownloadBinding = `
	SELECT 1
	FROM offline_pack AS pack
	JOIN offline_pack_item AS item ON item.pack_id = pack.id AND item.media_id = ? AND item.part_ordinal = ?
	JOIN auth_session AS session ON session.id = ? AND session.profile_id = pack.profile_id
		AND session.device_id = pack.device_enrollment_id
	JOIN profile ON profile.id = session.profile_id
	JOIN device ON device.id = session.device_id
	WHERE pack.id = ? AND pack.profile_id = ? AND pack.device_enrollment_id = ?
		AND pack.state = 'ready' AND pack.device_attested = 1 AND pack.manifest_revision = ?
		AND (pack.expires_at_ms IS NULL OR pack.expires_at_ms > ?)
		AND session.kind = 'enrolled' AND (session.expires_at_ms IS NULL OR session.expires_at_ms > ?)
		AND profile.disabled = 0 AND device.revoked = 0
		AND (device.player_profile_id IS NULL OR device.player_profile_id = '' OR device.player_profile_id = profile.id)
		AND (NOT (`

const offlinePackDownloadRevealAllowed = `) OR (session.revealed = 1 AND profile.kind = 'adult'))
`

// Taking the store read lock through the write makes this list an atomic seal
// check. Seal and unseal hold the write lock through grant deletion and plane
// registration changes.
func (s *Store) registeredDownloadLibrariesLocked() string {
	ids := make([]LibraryID, 0, len(s.encryptedDBs))
	for id, db := range s.encryptedDBs {
		if db.state == "unsealed-registered" && db.writer != nil && db.reader != nil {
			ids = append(ids, id)
		}
	}
	encoded, _ := json.Marshal(ids) // Library IDs are strings.
	return string(encoded)
}

func (b OfflinePackDownloadBinding) liveArgs(now time.Time) []any {
	return []any{b.MediaID, b.PartOrdinal, b.SessionID, b.PackID, b.ProfileID, b.DeviceID,
		b.ManifestRevision, now.UnixMilli(), now.UnixMilli()}
}

const offlinePackDownloadLibrariesUnavailable = `) AS member
	LEFT JOIN library ON library.id = member.value
	WHERE library.id IS NULL OR (library.encrypted = 1 AND
		library.id NOT IN (SELECT value FROM json_each(?)))
`

// CreateOfflinePackDownloadGrant inserts only the hash of the secret. The cap,
// member restriction check and insert share the catalog writer transaction.
func (s *Store) CreateOfflinePackDownloadGrant(ctx context.Context, hash [sha256.Size]byte, binding OfflinePackDownloadBinding, libraries []LibraryID, now, expires time.Time) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	libraryJSON, err := json.Marshal(libraries)
	if err != nil {
		return false, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM offline_pack_download_grant WHERE expires_at_ms <= ?`, now.UnixMilli()); err != nil {
		return false, err
	}
	var outstanding int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM offline_pack_download_grant WHERE session_id = ?`, binding.SessionID).Scan(&outstanding); err != nil {
		return false, err
	}
	if outstanding >= offlinePackDownloadGrantLimit {
		return false, ErrOfflinePackDownloadThrottled
	}

	var requiresReveal bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM json_each(?) AS member
			JOIN library ON library.id = member.value
			WHERE library.is_restricted = 1
		)`, string(libraryJSON)).Scan(&requiresReveal); err != nil {
		return false, err
	}
	args := []any{hash[:], binding.PackID, binding.SessionID, expires.UnixMilli(),
		binding.MediaID, binding.PartOrdinal, requiresReveal, string(libraryJSON)}
	args = append(args, binding.liveArgs(now)...)
	args = append(args, requiresReveal, string(libraryJSON), s.registeredDownloadLibrariesLocked())
	result, err := tx.ExecContext(ctx, `
		INSERT INTO offline_pack_download_grant
			(secret_hash, pack_id, session_id, expires_at_ms, media_id, part_ordinal, requires_reveal, member_libraries_json)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?
		WHERE EXISTS (`+liveOfflinePackDownloadBinding+`?`+offlinePackDownloadRevealAllowed+`)
		  AND NOT EXISTS (SELECT 1 FROM json_each(?`+offlinePackDownloadLibrariesUnavailable+`)`, args...)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return count == 1, tx.Commit()
}

// OfflinePackDownloadGrantBinding reads the actor bound to the exact Part.
// Consumption must still succeed on the writer before any bytes can be sent.
func (s *Store) OfflinePackDownloadGrantBinding(ctx context.Context, hash [sha256.Size]byte, target OfflinePackDownloadTarget, now time.Time) (OfflinePackDownloadBinding, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return OfflinePackDownloadBinding{}, err
	}
	binding := OfflinePackDownloadBinding{OfflinePackDownloadTarget: target}
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT grant.session_id, pack.profile_id, pack.device_enrollment_id, pack.manifest_revision
		FROM offline_pack_download_grant AS grant
		JOIN offline_pack AS pack ON pack.id = grant.pack_id
		WHERE grant.secret_hash = ? AND grant.pack_id = ? AND grant.media_id = ?
		  AND grant.part_ordinal = ? AND grant.expires_at_ms > ? AND grant.completed = 0
	`, hash[:], target.PackID, target.MediaID, target.PartOrdinal, now.UnixMilli()).
		Scan(&binding.SessionID, &binding.ProfileID, &binding.DeviceID, &binding.ManifestRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return OfflinePackDownloadBinding{}, nil
	}
	return binding, err
}

// ReserveOfflinePackDownload charges the response before any ciphertext leaves
// the server. A crash may overcharge an interrupted response, never erase it.
func (s *Store) ReserveOfflinePackDownload(ctx context.Context, hash [sha256.Size]byte, binding OfflinePackDownloadBinding, now time.Time, length, limit int64) (bool, error) {
	if length <= 0 || length > limit {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	args := []any{length, hash[:], binding.PackID, binding.MediaID, binding.PartOrdinal, binding.SessionID, now.UnixMilli(), limit - length}
	args = append(args, binding.liveArgs(now)...)
	args = append(args, binding.RequiresReveal, s.registeredDownloadLibrariesLocked())
	result, err := s.catalogW.ExecContext(ctx, `
		UPDATE offline_pack_download_grant AS grant SET charged_bytes = charged_bytes + ?
		WHERE secret_hash = ? AND pack_id = ? AND media_id = ? AND part_ordinal = ?
		  AND session_id = ? AND expires_at_ms > ? AND completed = 0 AND charged_bytes <= ?
		  AND EXISTS (`+liveOfflinePackDownloadBinding+`? OR grant.requires_reveal`+offlinePackDownloadRevealAllowed+`)
		  AND NOT EXISTS (SELECT 1 FROM json_each(grant.member_libraries_json`+offlinePackDownloadLibrariesUnavailable+`)`, args...)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// FinishOfflinePackDownload merges delivered half-open intervals. A complete
// row becomes unusable in this transaction even if subsequent deletion fails.
func (s *Store) FinishOfflinePackDownload(ctx context.Context, hash [sha256.Size]byte, first, end, size, refund int64) (bool, error) {
	if first < 0 || end < first || end > size || size <= 0 || refund < 0 {
		return false, errors.New("invalid offline pack delivery")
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
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT delivered_ranges FROM offline_pack_download_grant
		WHERE secret_hash = ? AND completed = 0`, hash[:]).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var spans [][2]int64
	if err := json.Unmarshal([]byte(raw), &spans); err != nil {
		return false, err
	}
	if end > first {
		spans = append(spans, [2]int64{first, end})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	merged := spans[:0]
	for _, span := range spans {
		if n := len(merged); n > 0 && span[0] <= merged[n-1][1] {
			merged[n-1][1] = max(merged[n-1][1], span[1])
		} else {
			merged = append(merged, span)
		}
	}
	// Bound deliberately fragmented requests. Forgetting coverage cannot
	// restore any budget, and never turns a gap into a completed download.
	if len(merged) > 1024 {
		merged = merged[:1024]
	}
	complete := len(merged) == 1 && merged[0] == [2]int64{0, size}
	encoded, err := json.Marshal(merged)
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE offline_pack_download_grant
		SET delivered_ranges = ?, completed = ?, charged_bytes = charged_bytes - ?
		WHERE secret_hash = ?`, string(encoded), complete, refund, hash[:]); err != nil {
		return false, err
	}
	return complete, tx.Commit()
}

// ConsumeOfflinePackDownloadGrant rechecks the live binding and deletes the
// matching row in one committed statement. Exactly one request can win.
func (s *Store) ConsumeOfflinePackDownloadGrant(ctx context.Context, hash [sha256.Size]byte, binding OfflinePackDownloadBinding, now time.Time) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	args := []any{hash[:], binding.PackID, binding.MediaID, binding.PartOrdinal, binding.SessionID, now.UnixMilli()}
	args = append(args, binding.liveArgs(now)...)
	args = append(args, binding.RequiresReveal, s.registeredDownloadLibrariesLocked())
	result, err := s.catalogW.ExecContext(ctx, `
		DELETE FROM offline_pack_download_grant AS grant
		WHERE secret_hash = ? AND pack_id = ? AND media_id = ? AND part_ordinal = ?
		  AND session_id = ? AND expires_at_ms > ?
		  AND EXISTS (`+liveOfflinePackDownloadBinding+`? OR grant.requires_reveal`+offlinePackDownloadRevealAllowed+`)
		  AND NOT EXISTS (SELECT 1 FROM json_each(grant.member_libraries_json`+offlinePackDownloadLibrariesUnavailable+`)`, args...)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (s *Store) invalidateOfflinePackDownloadGrantsForLibraryLocked(ctx context.Context, id LibraryID) error {
	_, err := s.catalogW.ExecContext(ctx, `
		DELETE FROM offline_pack_download_grant
		WHERE ? IN (SELECT value FROM json_each(member_libraries_json))
	`, id)
	return err
}
