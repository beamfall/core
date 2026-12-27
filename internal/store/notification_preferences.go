package store

// Per-Profile notification preferences (CORE-4257): an inbox and a push
// choice for each kind in the closed notification vocabulary. A kind the
// Profile never changed has no row and is delivered to both, which is how
// every notification behaved before preferences existed. A push carries only
// the inbox notification ID, so push is effective only while the inbox is on.

import (
	"context"
	"database/sql"
	"errors"
	"slices"
)

// ErrUnknownNotificationKind refuses a preference for a kind outside the
// closed vocabulary.
const ErrUnknownNotificationKind = ValidationError("unknown notification kind")

// NotificationPreference is one row of a Profile's preference matrix.
type NotificationPreference struct {
	Kind  NotificationKind
	Inbox bool
	Push  bool
}

// notificationPreferenceKinds is the closed vocabulary a Profile can tune, in
// the order the settings page lists it.
var notificationPreferenceKinds = []NotificationKind{
	NotificationMessage, NotificationEvent,
	NotificationSubscriptionNew,
	NotificationWatchlistArrival,
	NotificationAccessRequest,
	NotificationExtensionRequest,
	NotificationWatchPartyInvite,
	NotificationWatchPartyRequest,
	NotificationItemReport,
	NotificationSystem,
}

// NotificationPreferenceKinds returns the kinds a Profile can tune.
func NotificationPreferenceKinds() []NotificationKind {
	return slices.Clone(notificationPreferenceKinds)
}

// readNotificationDelivery returns whether kind reaches profileID's inbox and
// whether it is pushed. Push is never true while the inbox is off.
func readNotificationDelivery(ctx context.Context, q queryRower, profileID ProfileID, kind NotificationKind) (inbox, push bool, err error) {
	err = q.QueryRowContext(ctx, `
		SELECT inbox, push FROM notification_preference WHERE profile_id = ? AND kind = ?
	`, profileID, kind).Scan(&inbox, &push)
	if errors.Is(err, sql.ErrNoRows) {
		return true, true, nil
	}
	if err != nil {
		return false, false, err
	}
	return inbox, inbox && push, nil
}

// NotificationPreferences returns profileID's full matrix, one entry per kind
// in the vocabulary, with defaults for kinds it never changed.
func (s *Store) NotificationPreferences(ctx context.Context, profileID ProfileID) ([]NotificationPreference, error) {
	if profileID == "" {
		return nil, ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT kind, inbox, push FROM notification_preference WHERE profile_id = ?
	`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stored := map[NotificationKind]NotificationPreference{}
	for rows.Next() {
		var p NotificationPreference
		if err := rows.Scan(&p.Kind, &p.Inbox, &p.Push); err != nil {
			return nil, err
		}
		p.Push = p.Inbox && p.Push
		stored[p.Kind] = p
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]NotificationPreference, 0, len(notificationPreferenceKinds))
	for _, kind := range notificationPreferenceKinds {
		p, ok := stored[kind]
		if !ok {
			p = NotificationPreference{Kind: kind, Inbox: true, Push: true}
		}
		out = append(out, p)
	}
	return out, nil
}

// SetNotificationPreference stores profileID's choice for one kind. Turning
// the inbox off also turns push off. Choosing the default removes the row.
func (s *Store) SetNotificationPreference(ctx context.Context, profileID ProfileID, pref NotificationPreference) error {
	if profileID == "" {
		return ValidationError("profile ID is required")
	}
	if !slices.Contains(notificationPreferenceKinds, pref.Kind) {
		return ErrUnknownNotificationKind
	}
	pref.Push = pref.Inbox && pref.Push
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if pref.Inbox && pref.Push {
		_, err := s.catalogW.ExecContext(ctx, `
			DELETE FROM notification_preference WHERE profile_id = ? AND kind = ?
		`, profileID, pref.Kind)
		return err
	}
	_, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO notification_preference(profile_id, kind, inbox, push) VALUES (?, ?, ?, ?)
		ON CONFLICT(profile_id, kind) DO UPDATE SET inbox = excluded.inbox, push = excluded.push
	`, profileID, pref.Kind, pref.Inbox, pref.Push)
	return err
}
