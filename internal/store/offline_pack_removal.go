package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// offlinePackRemovalPendingPrefix keys a server_config row per Offline Pack
// whose on-disk directory is still owed removal after its catalog row was
// erased with a Profile (CORE-5052). The row is written in the same
// transaction that deletes the pack rows, so a crash between the commit and
// the file sweep never strands bytes: the offline pack service finishes the
// sweep on its next run and then clears the row.
const offlinePackRemovalPendingPrefix = "offline-pack.removal-pending."

// queueOfflinePackRemovalsTx records every pack and pending build the Profile
// owns as owed a directory removal. Call it before the rows are deleted.
func queueOfflinePackRemovalsTx(ctx context.Context, tx *sql.Tx, profileID ProfileID) error {
	_, err := tx.ExecContext(ctx, `
		INSERT OR REPLACE INTO server_config (key, value, updated_at_ms)
		SELECT ? || pack_id, ?, CAST(strftime('%s', 'now') AS INTEGER) * 1000
		FROM (
			SELECT id AS pack_id FROM offline_pack WHERE profile_id = ?
			UNION
			SELECT pack_id FROM offline_pack_build WHERE profile_id = ?
		)`,
		offlinePackRemovalPendingPrefix, string(profileID), string(profileID), string(profileID))
	return err
}

// PendingOfflinePackRemovals lists the pack IDs whose directories are owed
// removal because their Profile was erased.
func (s *Store) PendingOfflinePackRemovals(ctx context.Context) ([]OfflinePackID, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	keys, err := queryIDs[string](ctx, s.catalogR,
		`SELECT key FROM server_config WHERE key LIKE ? ORDER BY key`, offlinePackRemovalPendingPrefix+"%")
	if err != nil {
		return nil, err
	}
	ids := make([]OfflinePackID, 0, len(keys))
	for _, key := range keys {
		if id, ok := strings.CutPrefix(key, offlinePackRemovalPendingPrefix); ok && id != "" {
			ids = append(ids, OfflinePackID(id))
		}
	}
	return ids, nil
}

// ClearOfflinePackRemovals drops the pending-removal rows once the
// directories are gone.
func (s *Store) ClearOfflinePackRemovals(ctx context.Context, ids []OfflinePackID) error {
	if len(ids) == 0 {
		return nil
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = offlinePackRemovalPendingPrefix + string(id)
	}
	encoded, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	_, err = s.catalogW.ExecContext(ctx,
		`DELETE FROM server_config WHERE key IN (SELECT value FROM json_each(?))`, string(encoded))
	return err
}

// UncatalogedOfflinePackIDs selects the requested IDs that no offline_pack
// row and no pending offline_pack_build row names. Such a directory is either
// an in-flight build's (the caller must still check live jobs) or an orphan.
func (s *Store) UncatalogedOfflinePackIDs(ctx context.Context, ids []OfflinePackID) ([]OfflinePackID, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	return queryIDs[OfflinePackID](ctx, s.catalogR, `
		SELECT value FROM json_each(?)
		WHERE value NOT IN (SELECT id FROM offline_pack)
		  AND value NOT IN (SELECT pack_id FROM offline_pack_build)`, string(encoded))
}

// OfflinePackStorageUsage is the plaintext bytes the live (pending, building
// or ready) Offline Packs hold, in total, for one Profile and for one Device.
type OfflinePackStorageUsage struct {
	Global  int64
	Profile int64
	Device  int64
}

// OfflinePackStorageUsage sums bytes_total over the live packs so a build can
// be admitted against the storage quotas (CORE-5052).
func (s *Store) OfflinePackStorageUsage(ctx context.Context, profileID ProfileID, deviceID DeviceID) (OfflinePackStorageUsage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return OfflinePackStorageUsage{}, err
	}
	var usage OfflinePackStorageUsage
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(bytes_total), 0),
		       COALESCE(SUM(CASE WHEN profile_id = ? THEN bytes_total END), 0),
		       COALESCE(SUM(CASE WHEN profile_id = ? AND device_id = ? THEN bytes_total END), 0)
		FROM offline_pack
		WHERE state IN (?, ?, ?)
		  AND rev_grant <= 1 AND rev_enrollment <= 1 AND rev_profile <= 1
		  AND rev_library_policy <= 1 AND rev_backup <= 1`,
		profileID, profileID, deviceID, OfflinePackPending, OfflinePackBuilding, OfflinePackReady,
	).Scan(&usage.Global, &usage.Profile, &usage.Device)
	return usage, err
}

// OfflinePackInvalidation names one live pack whose owner can no longer hold
// it and the revocation generation that retires it.
type OfflinePackInvalidation struct {
	ID         OfflinePackID
	Generation OfflinePackGeneration
}

// OfflinePacksOwedInvalidation lists the live packs sealed to a revoked
// Device or owned by a disabled Profile whose matching generation has not
// been bumped yet (CORE-5052). It is the backstop for every path that revokes
// a Device or disables a Profile, so none of them has to reach into packs.
func (s *Store) OfflinePacksOwedInvalidation(ctx context.Context) ([]OfflinePackInvalidation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	var owed []OfflinePackInvalidation
	for _, query := range []struct {
		generation OfflinePackGeneration
		sql        string
	}{
		{OfflinePackGenerationEnrollment, `
			SELECT p.id FROM offline_pack p
			JOIN device d ON d.id = p.device_enrollment_id
			WHERE d.revoked = 1 AND p.rev_enrollment <= 1 AND p.state IN (?, ?, ?)`},
		{OfflinePackGenerationProfile, `
			SELECT p.id FROM offline_pack p
			JOIN profile pr ON pr.id = p.profile_id
			WHERE pr.disabled = 1 AND p.rev_profile <= 1 AND p.state IN (?, ?, ?)`},
	} {
		ids, err := queryIDs[OfflinePackID](ctx, s.catalogR, query.sql,
			OfflinePackPending, OfflinePackBuilding, OfflinePackReady)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			owed = append(owed, OfflinePackInvalidation{ID: id, Generation: query.generation})
		}
	}
	return owed, nil
}

// bumpOfflinePacksForDevice advances the enrollment generation of every live
// pack sealed to the Device, so a status read reports destroy at once. The
// caller has already committed the revoke; the sweep retries what this misses.
func (s *Store) bumpOfflinePacksForDevice(ctx context.Context, id DeviceID) error {
	_, err := s.catalogW.ExecContext(ctx, `
		UPDATE offline_pack
		SET rev_enrollment = rev_enrollment + 1, updated_at_ms = ?
		WHERE device_enrollment_id = ? AND rev_enrollment <= 1 AND state IN (?, ?, ?)`,
		s.serverNow().UTC().UnixMilli(), id, OfflinePackPending, OfflinePackBuilding, OfflinePackReady)
	return err
}

// BumpOfflinePackGenerationForDevice advances rev_enrollment for every live
// pack sealed to deviceID and returns the affected pack IDs (including any
// already bumped by Store.RevokeDevice) so the caller can reclaim their files
// on disk immediately (CORE-5052).
func (s *Store) BumpOfflinePackGenerationForDevice(ctx context.Context, id DeviceID, now time.Time) ([]OfflinePackID, error) {
	if id == "" {
		return nil, ValidationError("device ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if _, err := s.catalogW.ExecContext(ctx, `
		UPDATE offline_pack
		SET rev_enrollment = rev_enrollment + 1, updated_at_ms = ?
		WHERE device_enrollment_id = ? AND rev_enrollment <= 1 AND state IN (?, ?, ?)`,
		now.UTC().UnixMilli(), id, OfflinePackPending, OfflinePackBuilding, OfflinePackReady); err != nil {
		return nil, err
	}
	return queryIDs[OfflinePackID](ctx, s.catalogR, `
		SELECT id FROM offline_pack
		WHERE device_enrollment_id = ? AND rev_enrollment > 1`, id)
}

// BumpOfflinePackGenerationForProfile advances rev_profile for every live
// pack owned by profileID and returns the affected pack IDs so the caller can
// reclaim their files on disk immediately (CORE-5052).
func (s *Store) BumpOfflinePackGenerationForProfile(ctx context.Context, id ProfileID, now time.Time) ([]OfflinePackID, error) {
	if id == "" {
		return nil, ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if _, err := s.catalogW.ExecContext(ctx, `
		UPDATE offline_pack
		SET rev_profile = rev_profile + 1, updated_at_ms = ?
		WHERE profile_id = ? AND rev_profile <= 1 AND state IN (?, ?, ?)`,
		now.UTC().UnixMilli(), id, OfflinePackPending, OfflinePackBuilding, OfflinePackReady); err != nil {
		return nil, err
	}
	return queryIDs[OfflinePackID](ctx, s.catalogR, `
		SELECT id FROM offline_pack
		WHERE profile_id = ? AND rev_profile > 1`, id)
}

// BumpOfflinePackGenerationAllBackup advances rev_backup for every live pack
// across the server (e.g. after a backup restore or backup revocation) and
// returns every invalidated pack ID so disk files can be reclaimed (CORE-5052).
func (s *Store) BumpOfflinePackGenerationAllBackup(ctx context.Context, now time.Time) ([]OfflinePackID, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if _, err := s.catalogW.ExecContext(ctx, `
		UPDATE offline_pack
		SET rev_backup = rev_backup + 1, updated_at_ms = ?
		WHERE state IN (?, ?, ?)`,
		now.UTC().UnixMilli(), OfflinePackPending, OfflinePackBuilding, OfflinePackReady); err != nil {
		return nil, err
	}
	return queryIDs[OfflinePackID](ctx, s.catalogR, `
		SELECT id FROM offline_pack
		WHERE rev_backup > 1`)
}

// bumpRestoredOfflinePackBackupGeneration advances rev_backup on every live
// offline_pack row inside a staged backup's catalog.db before publish, so
// clients holding packs from before a restore receive destroy=true on their
// next status check and any residual pack directories are swept on startup.
func bumpRestoredOfflinePackBackupGeneration(ctx context.Context, catalogPath string) error {
	db, err := openSQLiteWriter(catalogPath)
	if err != nil {
		return err
	}
	defer db.Close()
	// Pre-0103 snapshots can contain packs but predate the grant protocol.
	var columnName string
	err = db.QueryRowContext(ctx, `SELECT name FROM pragma_table_info('offline_pack') WHERE name = 'rev_backup'`).Scan(&columnName)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
		UPDATE offline_pack
		SET rev_backup = rev_backup + 1, updated_at_ms = ?
		WHERE state IN (?, ?, ?)`,
		time.Now().UTC().UnixMilli(), OfflinePackPending, OfflinePackBuilding, OfflinePackReady)
	return err
}
