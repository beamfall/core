package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"
)

const expiryKey = "devices.expiry_days"

func validExpiry(n int) bool { return n == 0 || n == 30 || n == 90 || n == 180 }

// DeviceConnection runs only after successful authentication. Avoid writer
// contention on repeat requests and leave the default policy read-only.
func (s *Store) DeviceConnection(ctx context.Context, id DeviceID, now time.Time) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	var refresh int
	if err := s.catalogR.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM server_config c JOIN device d ON d.id=? WHERE c.key=? AND c.value!='0' AND d.last_seen_at_ms<=?)`, id, expiryKey, now.Add(-time.Minute).UnixMilli()).Scan(&refresh); err != nil || refresh == 0 {
		return err
	}
	return s.checkExpiry(ctx, id, now, true)
}

// CheckDeviceExpiry enforces the deadline for internal session lookups.
// A party host polling another screen cannot renew that screen's credentials.
func (s *Store) CheckDeviceExpiry(ctx context.Context, id DeviceID, now time.Time) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	var due bool
	err := s.catalogR.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM device d JOIN server_config c ON c.key=?
 WHERE d.id=? AND d.last_seen_at_ms>0 AND c.value IN ('30','90','180')
 AND max(d.last_seen_at_ms,c.updated_at_ms)+86400000*CAST(c.value AS INTEGER)<=?)`,
		expiryKey, id, now.UnixMilli()).Scan(&due)
	if err != nil || !due {
		return err
	}
	return s.checkExpiry(ctx, id, now, false)
}

// ExpireIdleDevices does not depend on any Console being open. Check each
// candidate again under the catalog writer before revoking it.
func (s *Store) ExpireIdleDevices(ctx context.Context, now time.Time) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	// A failed audit retry must not prevent revocation of unrelated devices.
	retryErr := s.retryExpiryEvents(ctx)
	rows, err := s.catalogR.QueryContext(ctx, `SELECT d.id FROM server_config c JOIN device d ON d.revoked=0
 WHERE c.key=? AND c.value IN ('30','90','180') AND
 (d.last_seen_at_ms=0 OR max(d.last_seen_at_ms,c.updated_at_ms)+86400000*CAST(c.value AS INTEGER)<=?)`, expiryKey, now.UnixMilli())
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []DeviceID
	for rows.Next() {
		var id DeviceID
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	errs := []error{retryErr}
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Only the bare sentinel means all cleanup succeeded. A joined audit error must reach the operator.
		if err := s.checkExpiry(ctx, id, now, false); err != nil && err != ErrDeviceRevoked {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Store) checkExpiry(ctx context.Context, id DeviceID, now time.Time, connected bool) error {
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = s.refreshDeviceTx(ctx, tx, id, now, connected)
	if !errors.Is(err, ErrDeviceRevoked) {
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	return s.revokeExpiredTx(ctx, tx, id, now)
}

// Check before any session changes. Expiry commits only the revocation.
// A valid activity update commits with the new session, so a failed PIN or
// session replacement rolls back the update as well.
func (s *Store) checkSessionExpiryTx(ctx context.Context, tx *sql.Tx, id DeviceID) error {
	now := s.serverNow()
	err := s.refreshDeviceTx(ctx, tx, id, now, true)
	if errors.Is(err, ErrDeviceRevoked) {
		return s.revokeExpiredTx(ctx, tx, id, now)
	}
	return err
}

// Persist a retry marker with revocation because the audit log lives in events.db.
func (s *Store) revokeExpiredTx(ctx context.Context, tx *sql.Tx, id DeviceID, now time.Time) error {
	result, err := tx.ExecContext(ctx, `UPDATE device SET revoked=1 WHERE id=? AND revoked=0`, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrDeviceRevoked
	}
	key := "device.expiry.pending." + string(id)
	if _, err := tx.ExecContext(ctx, `INSERT INTO server_config(key,value,updated_at_ms) VALUES(?,?,?)`, key, id, now.UnixMilli()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.finishExpiry(finish, key, id, now.UnixMilli()); err != nil {
		return errors.Join(ErrDeviceRevoked, err)
	}
	return ErrDeviceRevoked
}

func (s *Store) finishExpiry(ctx context.Context, key string, id DeviceID, stamp int64) error {
	if _, err := s.eventsW.ExecContext(ctx, `UPDATE party_screen SET dropped_at_ms=? WHERE device_id=? AND dropped_at_ms IS NULL`, stamp, id); err != nil {
		return err
	}
	if err := appendActivitySQL(ctx, s.eventsW, ActivityEntry{OperationID: key + "." + strconv.FormatInt(stamp, 10), OccurredAt: millisToTime(stamp), Action: ActivityDeviceRevoke, TargetType: "device", TargetID: string(id)}); err != nil {
		return err
	}
	_, err := s.catalogW.ExecContext(ctx, `DELETE FROM server_config WHERE key=? AND updated_at_ms=?`, key, stamp)
	return err
}

func (s *Store) retryExpiryEvents(ctx context.Context) error {
	rows, err := s.catalogR.QueryContext(ctx, `SELECT key,value,updated_at_ms FROM server_config WHERE key GLOB 'device.expiry.pending.*'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type event struct {
		key   string
		id    DeviceID
		stamp int64
	}
	var pending []event
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.key, &e.id, &e.stamp); err != nil {
			return err
		}
		pending = append(pending, e)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var failures []error
	for _, e := range pending {
		if err := s.finishExpiry(ctx, e.key, e.id, e.stamp); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (s *Store) refreshDeviceTx(ctx context.Context, tx *sql.Tx, id DeviceID, now time.Time, connected bool) error {
	var seen, start int64
	var days, revoked int
	err := tx.QueryRowContext(ctx, `SELECT d.last_seen_at_ms,d.revoked,c.value,c.updated_at_ms FROM device d JOIN server_config c ON c.key=? WHERE d.id=?`, expiryKey, id).Scan(&seen, &revoked, &days, &start)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if revoked != 0 {
		return ErrDeviceRevoked
	}
	if days == 0 || !validExpiry(days) {
		return nil
	}
	// Add the write-coalescing interval so a final connection never expires early.
	// Unknown history and newly enrolled devices receive a whole interval.
	if seen > 0 && max(start, seen) <= now.Add(-time.Duration(days)*24*time.Hour-time.Minute).UnixMilli() {
		var playing bool
		if err := s.eventsR.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM stream_token_ledger WHERE device_id=? AND last_active_ms>0 AND last_active_ms>=? AND target IN ('media-direct','media-hls'))`, id, now.Add(-LiveSessionActivityWindow).UnixMilli()).Scan(&playing); err != nil {
			return err
		}
		if !playing {
			return ErrDeviceRevoked
		}
		if !connected {
			return nil
		}
	}
	if seen != 0 && !connected {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE device SET last_seen_at_ms=MAX(last_seen_at_ms,?) WHERE id=? AND revoked=0`, now.UnixMilli(), id)
	return err
}
