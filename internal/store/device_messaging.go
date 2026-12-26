package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	NotificationMessage NotificationKind = "message"
	NotificationEvent   NotificationKind = "event"
)

// SendNotificationRequest is internal. Only the authenticated handler sets
// Source and SessionID or supplies a service grant check. Never decode it from HTTP.
type SendNotificationRequest struct {
	Source, SourceName                     string
	SessionID                              SessionID
	ProfileID                              ProfileID
	DeviceID                               DeviceID
	Title, Body, EventType, IdempotencyKey string
	TTLSeconds                             int
	AuthorizationExpiresAt                 time.Time
	BeforeSend                             func(context.Context, *sql.Tx) error
}

type NotificationTarget struct {
	ID   DeviceID `json:"id"`
	Name string   `json:"name"`
}

const receivingDevices = `
    SELECT DISTINCT d.id, d.name FROM device d JOIN auth_session a ON d.id = a.device_id
    WHERE a.profile_id = ? AND d.revoked = 0 AND d.player_profile_id IS NULL
      AND COALESCE(a.kind, 'enrolled') = 'enrolled'
      AND (a.expires_at_ms IS NULL OR a.expires_at_ms > ?)`

func (s *Store) NotificationTargets(ctx context.Context, profile ProfileID) ([]NotificationTarget, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, receivingDevices+" ORDER BY d.name, d.id", profile, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NotificationTarget{}
	for rows.Next() {
		var t NotificationTarget
		if err := rows.Scan(&t.ID, &t.Name); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

var notificationEventName = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

func unsafeNotificationChar(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
}

func (r SendNotificationRequest) sender(ctx context.Context, tx *sql.Tx, now int64) (string, error) {
	if device, ok := strings.CutPrefix(r.Source, "device:"); ok && device != "" && r.SessionID != "" {
		var id, name string
		err := tx.QueryRowContext(ctx, receivingDevices+" AND d.id = ? AND a.id = ?", r.ProfileID, now, device, r.SessionID).Scan(&id, &name)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ValidationError("sender unavailable")
		}
		return "Device · " + name, err
	}
	if grant, ok := strings.CutPrefix(r.Source, "service:"); !ok || grant == "" || r.BeforeSend == nil || strings.TrimSpace(r.SourceName) == "" {
		return "", ValidationError("invalid sender")
	}
	return "Service · " + r.SourceName, r.BeforeSend(ctx, tx)
}

// SendNotification commits one inbox entry and its per-device work together.
// A live signal is only a refresh hint. Readers can always recover from the inbox.
func (s *Store) SendNotification(ctx context.Context, r SendNotificationRequest) (string, error) {
	r.Title = strings.TrimSpace(r.Title)
	if r.TTLSeconds == 0 {
		r.TTLSeconds = 7 * 86400
	}
	if r.ProfileID == "" || r.Title == "" || len(r.Title) > 160 || strings.IndexFunc(r.Title, unsafeNotificationChar) >= 0 ||
		len(r.Body) > 2048 || strings.TrimSpace(r.IdempotencyKey) == "" || len(r.IdempotencyKey) > 128 ||
		r.TTLSeconds < 1 || r.TTLSeconds > 30*86400 || (r.EventType != "" && !notificationEventName.MatchString(r.EventType)) {
		return "", ValidationError("invalid notification")
	}
	kind := NotificationMessage
	if r.EventType != "" {
		kind = NotificationEvent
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
	now := time.Now()
	ms := now.UnixMilli()
	expires := ms + int64(r.TTLSeconds)*1000
	if strings.HasPrefix(r.Source, "service:") {
		if !r.AuthorizationExpiresAt.After(now) {
			return "", ValidationError("sender unavailable")
		}
		expires = min(expires, r.AuthorizationExpiresAt.UnixMilli())
	}
	name, err := r.sender(ctx, tx, ms)
	if err != nil {
		return "", err
	}
	if r.DeviceID != "" {
		var eligible bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS ("+receivingDevices+" AND d.id = ?)", r.ProfileID, ms, r.DeviceID).Scan(&eligible); err != nil {
			return "", err
		}
		if !eligible {
			return "", ValidationError("destination unavailable")
		}
	}
	raw, err := json.Marshal([]any{r.DeviceID, r.Title, r.Body, r.EventType, r.TTLSeconds})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	var id string
	var previous []byte
	err = tx.QueryRowContext(ctx, `SELECT id,send_digest FROM notification
        WHERE sender <> '' AND sender=? AND recipient_profile_id=? AND send_key=?`, r.Source, r.ProfileID, r.IdempotencyKey).Scan(&id, &previous)
	if err == nil {
		if !bytes.Equal(previous, digest[:]) {
			return "", ValidationError("idempotency key already used")
		}
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	var recent int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM notification WHERE sender <> '' AND sender=? AND created_at_ms>?`, r.Source, ms-60000).Scan(&recent); err != nil {
		return "", err
	}
	if recent >= 60 {
		return "", ErrNotificationRateLimit
	}
	inbox, push, err := readNotificationDelivery(ctx, tx, r.ProfileID, kind)
	if err != nil {
		return "", err
	}
	if !inbox {
		return "", ValidationError("destination unavailable")
	}
	id = rand.Text()
	name = strings.Map(func(c rune) rune {
		if unsafeNotificationChar(c) {
			return -1
		}
		return c
	}, name)
	_, err = tx.ExecContext(ctx, `INSERT INTO notification(id,recipient_profile_id,target_device_id,kind,title,body,ref,
        created_at_ms,expires_at_ms,sender,send_key,send_digest) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, r.ProfileID, r.DeviceID, kind, name+" · "+r.Title, r.Body, r.EventType, ms, expires, r.Source, r.IdempotencyKey, digest[:])
	if err != nil {
		return "", err
	}
	if push {
		_, err = tx.ExecContext(ctx, `INSERT INTO notification_push_work(notification_id,device_id,due_ms)
          SELECT ?,t.device_id,? FROM device_push_token t JOIN (`+receivingDevices+`) target ON t.device_id=target.id
          WHERE t.profile_id=? AND (?='' OR t.device_id=?)`, id, ms, r.ProfileID, ms, r.ProfileID, r.DeviceID, r.DeviceID)
		if err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if err := s.appendInboxHintLocked(ctx, NotificationEventPayload{ProfileID: r.ProfileID, DeviceID: r.DeviceID, ExpiresAtMS: expires}, now); err != nil {
		slog.Warn("message inbox invalidation unavailable")
	}
	return id, nil
}

const ErrNotificationRateLimit = ValidationError("notification rate limit exceeded")
