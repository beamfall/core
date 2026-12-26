package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// NotificationDelivery contains an opaque wake-up only. Token must not be logged.
type NotificationDelivery struct {
	ID              string
	Kind            NotificationKind
	DeviceID        DeviceID
	Platform, Token string
	Ref             string
	Recipient       ProfileID
	attempt         int
}

const maxNotificationAttempts = 6

func queueNotification(ctx context.Context, tx *sql.Tx, id string, profile ProfileID, device DeviceID, ms int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO notification_push_work(notification_id,device_id,due_ms)
          SELECT ?,t.device_id,? FROM device_push_token t JOIN (`+receivingDevices+`) target ON t.device_id=target.id
          WHERE t.profile_id=? AND (?='' OR t.device_id=?)`, id, ms, profile, ms, profile, device, device)
	return err
}

// NextNotificationDelivery leases one pending delivery. A process crash after
// provider acceptance can repeat a wake-up. The stable inbox ID supplies dedup.
func (s *Store) NextNotificationDelivery(ctx context.Context, now time.Time) (NotificationDelivery, bool, error) {
	// Drain a bounded run of stale registrations without starving a valid
	// recipient behind them. An empty ID signals that no work was due.
	for range 16 {
		d, ok, err := s.claimNotificationDelivery(ctx, now)
		if err != nil || ok || d.ID == "" {
			return d, ok, err
		}
	}
	return NotificationDelivery{}, false, nil
}
func (s *Store) claimNotificationDelivery(ctx context.Context, now time.Time) (NotificationDelivery, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var d NotificationDelivery
	if err := s.guardLocked(); err != nil {
		return d, false, err
	}
	// Keep idle polling off the single writer.
	err := s.catalogR.QueryRowContext(ctx, `SELECT notification_id,device_id FROM notification_push_work
        WHERE due_ms<=? ORDER BY due_ms LIMIT 1`, now.UnixMilli()).Scan(&d.ID, &d.DeviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return d, false, nil
	}
	if err != nil {
		return d, false, err
	}
	tx, release, err := beginCatalogPolicyTx(ctx, s.catalogW)
	if err != nil {
		return d, false, err
	}
	defer release()
	// A new session, token refresh, grant revocation, read or preference change
	// may have overtaken the original write. Recheck inside the lease.
	err = tx.QueryRowContext(ctx, `SELECT n.kind,n.ref,n.recipient_profile_id,t.platform,t.token,w.attempt
        FROM notification_push_work w
        JOIN notification n ON n.id=w.notification_id
        JOIN device_push_token t ON t.device_id=w.device_id AND t.profile_id=n.recipient_profile_id
        JOIN profile p ON p.id=n.recipient_profile_id AND p.disabled=0
        JOIN device d ON d.id=w.device_id AND d.revoked=0 AND d.player_profile_id IS NULL
        WHERE w.notification_id=? AND w.device_id=? AND w.due_ms<=? AND w.attempt<?
          AND n.read_at_ms IS NULL AND (n.expires_at_ms IS NULL OR n.expires_at_ms>?)
          AND (n.target_device_id='' OR n.target_device_id=w.device_id)
          AND EXISTS (SELECT 1 FROM auth_session a WHERE a.device_id=w.device_id AND a.profile_id=n.recipient_profile_id
                 AND COALESCE(a.kind,'enrolled')='enrolled' AND a.expires_at_ms>?)
          AND NOT EXISTS (SELECT 1 FROM notification_preference p WHERE p.profile_id=n.recipient_profile_id
              AND p.kind=n.kind AND (p.inbox=0 OR p.push=0))`,
		d.ID, d.DeviceID, now.UnixMilli(), maxNotificationAttempts, now.UnixMilli(), now.UnixMilli()).Scan(&d.Kind, &d.Ref, &d.Recipient, &d.Platform, &d.Token, &d.attempt)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM notification_push_work WHERE notification_id=? AND device_id=? AND due_ms<=?`, d.ID, d.DeviceID, now.UnixMilli()); err != nil {
			return d, false, err
		}
		return d, false, tx.Commit()
	}
	if err != nil {
		return d, false, err
	}
	d.attempt++
	if _, err := tx.ExecContext(ctx, `UPDATE notification_push_work SET due_ms=?,attempt=? WHERE notification_id=? AND device_id=?`,
		now.Add(2*time.Minute).UnixMilli(), d.attempt, d.ID, d.DeviceID); err != nil {
		return d, false, err
	}
	return d, true, tx.Commit()
}

// FinishNotificationDelivery never deletes a lease another attempt acquired.
func (s *Store) FinishNotificationDelivery(ctx context.Context, d NotificationDelivery, accepted bool, now time.Time) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if accepted || d.attempt >= maxNotificationAttempts {
		_, err := s.catalogW.ExecContext(ctx, `DELETE FROM notification_push_work WHERE notification_id=? AND device_id=? AND attempt=?`, d.ID, d.DeviceID, d.attempt)
		return err
	}
	due := now.Add((5 * time.Second) << uint(d.attempt))
	_, err := s.catalogW.ExecContext(ctx, `UPDATE notification_push_work SET due_ms=? WHERE notification_id=? AND device_id=? AND attempt=?`, due.UnixMilli(), d.ID, d.DeviceID, d.attempt)
	return err
}

// ExpireNotifications uses one fixed cutoff per pass, retaining the full
// rate-limit window. Release the writer between batches so other work can
// progress while draining a backlog accumulated during downtime.
func (s *Store) ExpireNotifications(ctx context.Context, now time.Time) error {
	const batch = 1000
	cutoff := now.Add(-time.Minute).UnixMilli()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := s.expireNotificationBatch(ctx, cutoff, batch)
		if err != nil || n < batch {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (s *Store) expireNotificationBatch(ctx context.Context, cutoff, limit int64) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	result, err := s.catalogW.ExecContext(ctx, `DELETE FROM notification WHERE id IN (
        SELECT id FROM notification WHERE expires_at_ms <= ? ORDER BY expires_at_ms LIMIT ?)`, cutoff, limit)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
