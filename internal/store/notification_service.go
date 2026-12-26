package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"

	"strings"
	"time"
	"unicode"
)

const (
	ErrNotificationGrant    = ValidationError("notification service not authorized")
	ErrNotificationRequest  = ValidationError("invalid notification service request")
	ErrNotificationCapacity = ValidationError("notification service application limit reached")
)

// NotificationService is a public request or grant, never a credential.
type NotificationService struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	ProfileID ProfileID `json:"profileID"`
	DeviceID  DeviceID  `json:"deviceID"`
	EventType string    `json:"eventType"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func validServiceField(value string, maxBytes int) bool {
	return len(value) > 0 && len(value) <= maxBytes && value == strings.TrimSpace(value) && strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// RequestNotificationService stores an unverified destination. A reply must
// never disclose whether this Profile or Device exists.
func (s *Store) RequestNotificationService(ctx context.Context, digest [32]byte, req NotificationService, now time.Time) (string, error) {
	if !validServiceField(req.Name, 80) || !validServiceField(string(req.ProfileID), 128) ||
		(req.DeviceID != "" && !validServiceField(string(req.DeviceID), 128)) || !notificationEventName.MatchString(req.EventType) {
		return "", ErrNotificationRequest
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	tx, release, err := beginCatalogPolicyTx(ctx, s.catalogW)
	if err != nil {
		return "", err
	}
	defer release()
	if _, err = tx.ExecContext(ctx, `DELETE FROM notification_service WHERE expires_ms <= ?`, now.Add(-24*time.Hour).UnixMilli()); err != nil {
		return "", err
	}
	id := rand.Text()
	result, err := tx.ExecContext(ctx, `INSERT INTO notification_service
 (id,credential_hash,name,profile_id,device_id,event_type,status,created_ms,expires_ms)
 SELECT ?,?,?,?,?,?,'pending',?,?
 WHERE (SELECT count(*) FROM notification_service WHERE status='pending' AND expires_ms>?) < 64
 ON CONFLICT(credential_hash) DO NOTHING`, id, digest[:], req.Name, req.ProfileID, req.DeviceID, req.EventType, now.UnixMilli(), now.Add(24*time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil {
		return "", err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if count == 0 {
		if err = tx.QueryRowContext(ctx, `SELECT id FROM notification_service WHERE credential_hash=? AND name=? AND profile_id=? AND device_id=? AND event_type=? AND status='pending' AND expires_ms>?`, digest[:], req.Name, req.ProfileID, req.DeviceID, req.EventType, now.UnixMilli()).Scan(&id); errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotificationCapacity
		}
		if err != nil {
			return "", err
		}
	}
	return id, tx.Commit()
}

func (s *Store) NotificationServices(ctx context.Context, now time.Time) ([]NotificationService, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `SELECT id,name,profile_id,device_id,event_type,status,created_ms,expires_ms
 FROM notification_service ORDER BY (expires_ms> ? AND status IN ('pending','approved')) DESC, created_ms DESC LIMIT 256`, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	services := []NotificationService{}
	for rows.Next() {
		var g NotificationService
		var created, expires int64
		if err := rows.Scan(&g.ID, &g.Name, &g.ProfileID, &g.DeviceID, &g.EventType, &g.Status, &created, &expires); err != nil {
			return nil, err
		}
		g.CreatedAt = time.UnixMilli(created).UTC()
		g.ExpiresAt = time.UnixMilli(expires).UTC()
		if !g.ExpiresAt.After(now) && (g.Status == "pending" || g.Status == "approved") {
			g.Status = "expired"
		}
		services = append(services, g)
	}
	return services, rows.Err()
}

func (s *Store) DecideNotificationService(ctx context.Context, actor ProfileID, session SessionID, id, action string) error {
	if actor == "" || session == "" {
		return ErrNotificationGrant
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	var result sql.Result
	filter := LibraryFilter{}.WithWriteScope(actor, session, LibraryWriteAdmin)
	tx, live, release, err := s.beginLiveLibraryWrite(ctx, filter)
	if err != nil {
		return notificationDecisionError(err)
	}
	defer release()
	// Unlike non-session writers, a Console grant always requires a live,
	// expiring session. A legacy NULL expiry is not an unlimited credential.
	if live.writeScope.expiresAt.IsZero() {
		return ErrNotificationGrant
	}
	now := s.serverNow()
	switch action {
	case "approve":
		var profile ProfileID
		var device DeviceID
		err = tx.QueryRowContext(ctx, `SELECT profile_id,device_id FROM notification_service WHERE id=? AND status='pending'`, id).Scan(&profile, &device)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotificationRequest
		}
		if err != nil {
			return err
		}
		if device != "" {
			var ok bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS ("+receivingDevices+" AND d.id = ?)", profile, now.UnixMilli(), device).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return ErrNotificationRequest
			}
		}
		result, err = tx.ExecContext(ctx, `UPDATE notification_service SET status='approved',granted_profile=profile_id,granted_device=NULLIF(device_id,''), expires_ms=?
  WHERE id=? AND status='pending' AND expires_ms>?
  AND EXISTS (SELECT 1 FROM profile WHERE id=notification_service.profile_id)
  AND (SELECT count(*) FROM notification_service WHERE status='approved' AND expires_ms>?) < 128`, now.Add(90*24*time.Hour).UnixMilli(), id, now.UnixMilli(), now.UnixMilli())
	case "deny", "revoke":
		from, to := "pending", "denied"
		if action == "revoke" {
			from, to = "approved", "revoked"
		}
		result, err = tx.ExecContext(ctx, `UPDATE notification_service SET status=?,expires_ms=? WHERE id=? AND status=? AND expires_ms>?`, to, now.UnixMilli(), id, from, now.UnixMilli())
	default:
		return ErrNotificationRequest
	}
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrNotificationRequest
	}
	if action == "revoke" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM notification_push_work WHERE notification_id IN (SELECT id FROM notification WHERE sender=?)`, "service:"+id); err != nil {
			return err
		}
	}
	return notificationDecisionError(s.commitLibraryWrite(tx, live))
}

func notificationDecisionError(err error) error {
	switch {
	case errors.Is(err, errPlaneMediaNotFound), errors.Is(err, ErrSessionExpired),
		errors.Is(err, ErrSessionNotFound), errors.Is(err, ErrSessionProfileMismatch),
		errors.Is(err, ErrDeviceRevoked), errors.Is(err, ErrDeviceNotFound), errors.Is(err, ErrProfileDisabled):
		return ErrNotificationGrant
	}
	return err
}

// ServiceNotificationSender resolves only an active service credential. Recheck
// in the inbox transaction so revocation cannot race an accepted write.
func (s *Store) ServiceNotificationSender(ctx context.Context, digest [32]byte) (SendNotificationRequest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return SendNotificationRequest{}, err
	}
	var g NotificationService
	var expires int64
	err := s.catalogR.QueryRowContext(ctx, `SELECT id,name,profile_id,device_id,event_type,expires_ms FROM notification_service
 WHERE credential_hash=? AND status='approved' AND expires_ms>?`, digest[:], time.Now().UnixMilli()).Scan(&g.ID, &g.Name, &g.ProfileID, &g.DeviceID, &g.EventType, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return SendNotificationRequest{}, ErrNotificationGrant
	}
	if err != nil {
		return SendNotificationRequest{}, err
	}
	return SendNotificationRequest{
		Source: "service:" + g.ID, SourceName: g.Name, ProfileID: g.ProfileID, DeviceID: g.DeviceID, EventType: g.EventType,
		AuthorizationExpiresAt: time.UnixMilli(expires),
		BeforeSend: func(ctx context.Context, tx *sql.Tx) error {
			var active bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM notification_service WHERE id=? AND status='approved' AND expires_ms>?)`, g.ID, time.Now().UnixMilli()).Scan(&active)
			if err != nil {
				return err
			}
			if !active {
				return ErrNotificationGrant
			}
			return nil
		},
	}, nil
}
