package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"slices"
	"time"

	_ "time/tzdata" // Profile time zones also work in minimal server images.
)

const NotificationSubscriptionNew NotificationKind = "subscription-new"

const ErrInvalidQuietHours = ValidationError("invalid notification quiet hours")

type SubscriptionNotificationSettings struct {
	Enabled    bool
	QuietStart string
	QuietEnd   string
	TimeZone   string
}

func (p SubscriptionNotificationSettings) quietTimes() (time.Time, time.Time, *time.Location, error) {
	if p.QuietStart == "" && p.QuietEnd == "" && p.TimeZone == "" {
		return time.Time{}, time.Time{}, nil, nil
	}
	start, startErr := time.Parse("15:04", p.QuietStart)
	end, endErr := time.Parse("15:04", p.QuietEnd)
	zone, zoneErr := time.LoadLocation(p.TimeZone)
	if startErr != nil || endErr != nil || zoneErr != nil || p.TimeZone == "" || p.TimeZone == "Local" ||
		start.Equal(end) || start.Format("15:04") != p.QuietStart || end.Format("15:04") != p.QuietEnd {
		return time.Time{}, time.Time{}, nil, ErrInvalidQuietHours
	}
	return start, end, zone, nil
}

func (p SubscriptionNotificationSettings) quietAt(now time.Time) bool {
	start, end, zone, err := p.quietTimes()
	if err != nil {
		return true // Fail closed on an unreadable persisted schedule.
	}
	if zone == nil {
		return false
	}
	local := now.In(zone)
	minute := local.Hour()*60 + local.Minute()
	first := start.Hour()*60 + start.Minute()
	last := end.Hour()*60 + end.Minute()
	if first < last {
		return first <= minute && minute < last
	}
	return minute >= first || minute < last
}

func readSubscriptionNotificationSettings(ctx context.Context, q queryRower, profileID ProfileID) (SubscriptionNotificationSettings, error) {
	var p SubscriptionNotificationSettings
	err := q.QueryRowContext(ctx, `
		SELECT enabled, quiet_start, quiet_end, time_zone FROM subscription_notification_settings WHERE profile_id = ?
	`, profileID).Scan(&p.Enabled, &p.QuietStart, &p.QuietEnd, &p.TimeZone)
	if errors.Is(err, sql.ErrNoRows) {
		return SubscriptionNotificationSettings{}, nil
	}
	return p, err
}

func (s *Store) SubscriptionNotificationSettings(ctx context.Context, profileID ProfileID) (SubscriptionNotificationSettings, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return SubscriptionNotificationSettings{}, err
	}
	return readSubscriptionNotificationSettings(ctx, s.catalogR, profileID)
}

func (s *Store) SetSubscriptionNotificationSettings(ctx context.Context, profileID ProfileID, settings SubscriptionNotificationSettings) error {
	if _, _, _, err := settings.quietTimes(); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	_, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO subscription_notification_settings(profile_id, enabled, quiet_start, quiet_end, time_zone)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(profile_id) DO UPDATE SET enabled = excluded.enabled, quiet_start = excluded.quiet_start,
			quiet_end = excluded.quiet_end, time_zone = excluded.time_zone
	`, profileID, settings.Enabled, settings.QuietStart, settings.QuietEnd, settings.TimeZone)
	return err
}

func (s *Store) FollowNotifications(ctx context.Context, profileID ProfileID, id SubscriptionID) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var on bool
	err := s.eventsR.QueryRowContext(ctx, `SELECT new_entry_notifications FROM follow WHERE profile_id = ? AND subscription_id = ?`,
		profileID, id).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return on, err
}

func (s *Store) SetFollowNotifications(ctx context.Context, profileID ProfileID, id SubscriptionID, on bool) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	result, err := s.eventsW.ExecContext(ctx, `UPDATE follow SET new_entry_notifications = ? WHERE profile_id = ? AND subscription_id = ?`,
		on, profileID, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFollowing
	}
	return err
}

// recordSubscriptionNotifications runs in the catalogue transaction. Only
// newly minted Media qualify, so poll replay, metadata refresh and binding a
// pre-catalogue download cannot create a second event. It returns the push-
// eligible notifications and the distinct recipient Profiles that received an
// inbox row (including quiet-hours recipients).
func (s *Store) recordSubscriptionNotifications(ctx context.Context, tx *sql.Tx, subscription Subscription, created []SubscriptionEntry, minted []MediaID, now time.Time, resolveCertification func([]ProfileCertificationCeiling) []CertificationConstraint) ([]Notification, []ProfileID, error) {
	newMedia := make(map[MediaID]bool, len(minted))
	for _, id := range minted {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO subscription_notification_seen (subscription_id, media_id)
			VALUES (?, ?) ON CONFLICT DO NOTHING
		`, subscription.ID, id)
		if err != nil {
			return nil, nil, err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return nil, nil, err
		}
		if count > 0 {
			newMedia[id] = true
		}
	}
	if len(newMedia) == 0 || subscription.LastPolledAt.IsZero() {
		return nil, nil, nil
	}
	var restricted, encrypted bool
	if err := tx.QueryRowContext(ctx, `SELECT is_restricted, encrypted FROM library WHERE id = ?`, subscription.LibraryID).
		Scan(&restricted, &encrypted); err != nil {
		return nil, nil, err
	}
	if restricted || encrypted {
		return nil, nil, nil
	}
	rows, err := s.eventsR.QueryContext(ctx, `
		SELECT profile_id, followed_at_ms FROM follow WHERE subscription_id = ? AND new_entry_notifications = 1
	`, subscription.ID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var pushes []Notification
	var notified []ProfileID
	seen := map[ProfileID]bool{}
	for rows.Next() {
		var profileID ProfileID
		var followedMS int64
		if err := rows.Scan(&profileID, &followedMS); err != nil {
			return nil, nil, err
		}
		prefs, err := readSubscriptionNotificationSettings(ctx, tx, profileID)
		if err != nil {
			return nil, nil, err
		}
		if !prefs.Enabled {
			continue
		}
		inbox, push, err := readNotificationDelivery(ctx, tx, profileID, NotificationSubscriptionNew)
		if err != nil {
			return nil, nil, err
		}
		if !inbox {
			continue
		}
		profile, err := readProfile(ctx, tx, profileID)
		if err != nil {
			return nil, nil, err
		}
		if profile.Disabled || profile.Kind == ProfileManaged || !slices.Contains(profile.Library, subscription.LibraryID) {
			continue
		}
		var constraints []CertificationConstraint
		if len(profile.CertificationCeilings) != 0 {
			if resolveCertification == nil {
				continue
			}
			constraints = resolveCertification(profile.CertificationCeilings)
		}
		clause, args := certificationFilterSQL(constraints, true, nil)
		var ref MediaID
		var newest time.Time
		count := 0
		for _, entry := range created {
			at := entry.PublishedAt
			if at.IsZero() {
				at = entry.FirstSeenAt
			}
			if !newMedia[entry.MediaID] || at.UnixMilli() <= followedMS {
				continue
			}
			if clause != "" {
				var allowed int
				// #nosec G202 -- the certification SQL binds all filter values.
				err := tx.QueryRowContext(ctx, `SELECT 1 FROM media m WHERE m.id = ?`+clause,
					append([]any{entry.MediaID}, args...)...).Scan(&allowed)
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				if err != nil {
					return nil, nil, err
				}
			}
			count++
			if ref == "" || at.After(newest) {
				ref, newest = entry.MediaID, at
			}
		}
		if ref == "" {
			continue
		}
		n := Notification{
			ID: rand.Text(), RecipientProfileID: profileID, Kind: NotificationSubscriptionNew,
			LibraryID: subscription.LibraryID, Ref: string(ref), MediaCount: count, CreatedAt: now,
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO notification (id, recipient_profile_id, kind, title, library_id, ref, media_count, created_at_ms)
			VALUES (?, ?, ?, '', ?, ?, ?, ?)
		`, n.ID, n.RecipientProfileID, n.Kind, n.LibraryID, n.Ref, n.MediaCount, now.UnixMilli()); err != nil {
			return nil, nil, err
		}
		if !seen[profileID] {
			seen[profileID] = true
			notified = append(notified, profileID)
		}
		if push && !prefs.quietAt(now) {
			pushes = append(pushes, n)
		}
	}
	return pushes, notified, rows.Err()
}
