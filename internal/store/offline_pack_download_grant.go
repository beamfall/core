package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"
)

const offlinePackDownloadGrantSchemaVersion = 143

// OfflinePackDownloadBinding ties the grant to the live Session, Profile and
// Device behind the attested pack.
type OfflinePackDownloadBinding struct {
	PackID    OfflinePackID
	SessionID SessionID
	ProfileID ProfileID
	DeviceID  DeviceID
	Revealed  bool
}

const liveOfflinePackDownloadBinding = `
	SELECT 1
	FROM offline_pack AS pack
	JOIN auth_session AS session ON session.id = ? AND session.profile_id = pack.profile_id
		AND session.device_id = pack.device_enrollment_id
	JOIN profile ON profile.id = session.profile_id
	JOIN device ON device.id = session.device_id
	WHERE pack.id = ? AND pack.profile_id = ? AND pack.device_enrollment_id = ?
		AND pack.state = 'ready' AND pack.device_attested = 1 AND pack.manifest_revision > 0
		AND (pack.expires_at_ms IS NULL OR pack.expires_at_ms > ?)
		AND session.kind = 'enrolled' AND (session.expires_at_ms IS NULL OR session.expires_at_ms > ?)
		AND profile.disabled = 0 AND device.revoked = 0
		AND (device.player_profile_id IS NULL OR device.player_profile_id = '' OR device.player_profile_id = profile.id)
		AND (? = 0 OR (session.revealed = 1 AND profile.kind = 'adult'))
`

func (b OfflinePackDownloadBinding) liveArgs(now time.Time) []any {
	return []any{b.SessionID, b.PackID, b.ProfileID, b.DeviceID, now.UnixMilli(), now.UnixMilli(), b.Revealed}
}

// CreateOfflinePackDownloadGrant inserts only the hash of the secret after
// checking the current binding on the writer.
func (s *Store) CreateOfflinePackDownloadGrant(ctx context.Context, hash [sha256.Size]byte, binding OfflinePackDownloadBinding, now, expires time.Time) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	if _, err := s.catalogW.ExecContext(ctx, `DELETE FROM offline_pack_download_grant WHERE expires_at_ms <= ?`, now.UnixMilli()); err != nil {
		return false, err
	}
	args := append([]any{hash[:], binding.PackID, binding.SessionID, expires.UnixMilli()}, binding.liveArgs(now)...)
	result, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO offline_pack_download_grant (secret_hash, pack_id, session_id, expires_at_ms)
		SELECT ?, ?, ?, ? WHERE EXISTS (`+liveOfflinePackDownloadBinding+`)`, args...)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// OfflinePackDownloadGrantSession reads the binding for live authorization.
// Consumption must still succeed on the writer before any bytes can be sent.
func (s *Store) OfflinePackDownloadGrantSession(ctx context.Context, hash [sha256.Size]byte, packID OfflinePackID, now time.Time) (SessionID, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	var sessionID SessionID
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT session_id FROM offline_pack_download_grant
		WHERE secret_hash = ? AND pack_id = ? AND expires_at_ms > ?
	`, hash[:], packID, now.UnixMilli()).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return sessionID, err
}

// ConsumeOfflinePackDownloadGrant rechecks the live binding and deletes the
// matching row in one committed statement. Exactly one request can win.
func (s *Store) ConsumeOfflinePackDownloadGrant(ctx context.Context, hash [sha256.Size]byte, binding OfflinePackDownloadBinding, now time.Time) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	args := append([]any{hash[:], binding.PackID, binding.SessionID, now.UnixMilli()}, binding.liveArgs(now)...)
	result, err := s.catalogW.ExecContext(ctx, `
		DELETE FROM offline_pack_download_grant
		WHERE secret_hash = ? AND pack_id = ? AND session_id = ? AND expires_at_ms > ?
		  AND EXISTS (`+liveOfflinePackDownloadBinding+`)`, args...)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}
