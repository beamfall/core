package store

// Watchlist arrivals (CORE-4257): when new ordered Media lands under a
// container Entity a Profile watchlisted, that Profile gets one inbox
// notification per container per pass. Ingest and identification link Media
// to containers at different times, so the pass compares each watchlisted
// container's ordered children with what it saw last time instead of hooking
// one ingest step.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"slices"
	"time"
)

type watchlistWatcher struct {
	profileID ProfileID
	addedMS   int64
}

// RecordWatchlistArrivals runs one arrival pass and returns the new
// notifications the recipients want pushed. The seen set and the
// notifications commit in one catalog transaction, so a restart never
// notifies an arrival twice. A container's first pass only records its
// children, and a Profile is notified only for children that appeared after
// it watchlisted the container. containers supplies the plugin-declared
// container rules; resolveCertification maps a Profile's ceilings to filter
// constraints, and a Profile with ceilings is skipped when it is nil.
func (s *Store) RecordWatchlistArrivals(ctx context.Context, now time.Time, containers map[EngagementContainerKey]EngagementContainerRelations, resolveCertification func([]ProfileCertificationCeiling) []CertificationConstraint) ([]Notification, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	watchers, err := s.watchlistedContainers(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(watchers))
	for id := range watchers {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	// Unrevealed, every Library: a restricted container or child never
	// reaches the seen set as a candidate for anyone.
	children, err := s.orderedChildrenLocked(ctx, ids, LibraryFilter{AllLibraries: true}, containers)
	if err != nil {
		return nil, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	scanned, seen, err := readWatchlistArrivalState(ctx, tx)
	if err != nil {
		return nil, err
	}
	for id := range scanned {
		if _, ok := watchers[id]; !ok {
			// Unwatchlisted by everyone: forget it, so watchlisting it again
			// starts from a fresh baseline.
			if _, err := tx.ExecContext(ctx, `DELETE FROM watchlist_arrival_container WHERE container_id = ?`, id); err != nil {
				return nil, err
			}
		}
	}
	var pushes []Notification
	for _, id := range ids {
		var fresh []MediaID
		for _, mediaID := range children[cardMemberKey{entityID: id}] {
			if seen[id][mediaID] || slices.Contains(fresh, mediaID) {
				continue
			}
			fresh = append(fresh, mediaID)
		}
		prevMS, baselined := scanned[id]
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO watchlist_arrival_container(container_id, scanned_at_ms) VALUES (?, ?)
			ON CONFLICT(container_id) DO UPDATE SET scanned_at_ms = excluded.scanned_at_ms
		`, id, now.UnixMilli()); err != nil {
			return nil, err
		}
		for _, mediaID := range fresh {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO watchlist_arrival_seen(container_id, media_id) VALUES (?, ?) ON CONFLICT DO NOTHING
			`, id, mediaID); err != nil {
				return nil, err
			}
		}
		if !baselined || len(fresh) == 0 {
			continue
		}
		for _, w := range watchers[id] {
			if w.addedMS > prevMS {
				continue
			}
			n, push, ok, err := recordWatchlistArrival(ctx, tx, w.profileID, id, fresh, now, resolveCertification)
			if err != nil {
				return nil, err
			}
			if ok && push {
				pushes = append(pushes, n)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return pushes, nil
}

// watchlistedContainers maps each watchlisted Entity to the Profiles that
// watchlisted it, in Profile order. Watchlisted Media has no children.
func (s *Store) watchlistedContainers(ctx context.Context) (map[string][]watchlistWatcher, error) {
	rows, err := s.eventsR.QueryContext(ctx, `
		SELECT target_id, profile_id, added_at_ms FROM watchlist_item
		WHERE target_kind = 'entity' ORDER BY target_id, profile_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]watchlistWatcher{}
	for rows.Next() {
		var id string
		var w watchlistWatcher
		if err := rows.Scan(&id, &w.profileID, &w.addedMS); err != nil {
			return nil, err
		}
		out[id] = append(out[id], w)
	}
	return out, rows.Err()
}

func readWatchlistArrivalState(ctx context.Context, tx *sql.Tx) (map[string]int64, map[string]map[MediaID]bool, error) {
	scanned := map[string]int64{}
	rows, err := tx.QueryContext(ctx, `SELECT container_id, scanned_at_ms FROM watchlist_arrival_container`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var ms int64
		if err := rows.Scan(&id, &ms); err != nil {
			return nil, nil, err
		}
		scanned[id] = ms
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	seen := map[string]map[MediaID]bool{}
	seenRows, err := tx.QueryContext(ctx, `SELECT container_id, media_id FROM watchlist_arrival_seen`)
	if err != nil {
		return nil, nil, err
	}
	defer seenRows.Close()
	for seenRows.Next() {
		var id string
		var mediaID MediaID
		if err := seenRows.Scan(&id, &mediaID); err != nil {
			return nil, nil, err
		}
		if seen[id] == nil {
			seen[id] = map[MediaID]bool{}
		}
		seen[id][mediaID] = true
	}
	return scanned, seen, seenRows.Err()
}

// recordWatchlistArrival writes one Profile's notification for the fresh
// children of one container it may see without revealing. ok is false when
// none qualifies or the Profile keeps the kind out of its inbox.
func recordWatchlistArrival(ctx context.Context, tx *sql.Tx, profileID ProfileID, containerID string, fresh []MediaID, now time.Time, resolveCertification func([]ProfileCertificationCeiling) []CertificationConstraint) (Notification, bool, bool, error) {
	inbox, push, err := readNotificationDelivery(ctx, tx, profileID, NotificationWatchlistArrival)
	if err != nil || !inbox {
		return Notification{}, false, false, err
	}
	profile, err := readProfile(ctx, tx, profileID)
	if errors.Is(err, ValidationError("profile not found")) {
		return Notification{}, false, false, nil
	}
	if err != nil {
		return Notification{}, false, false, err
	}
	if profile.Disabled {
		return Notification{}, false, false, nil
	}
	var constraints []CertificationConstraint
	if len(profile.CertificationCeilings) != 0 {
		if resolveCertification == nil {
			return Notification{}, false, false, nil
		}
		constraints = resolveCertification(profile.CertificationCeilings)
	}
	// The container's title is the body, so its own Library must be one the
	// Profile may see too.
	var title string
	var containerLibrary LibraryID
	err = tx.QueryRowContext(ctx, `SELECT title, library_id FROM entity WHERE id = ?`, containerID).Scan(&title, &containerLibrary)
	if errors.Is(err, sql.ErrNoRows) {
		return Notification{}, false, false, nil
	}
	if err != nil {
		return Notification{}, false, false, err
	}
	if !slices.Contains(profile.Library, containerLibrary) {
		return Notification{}, false, false, nil
	}
	clause, args := certificationFilterSQL(constraints, true, nil)
	var ref MediaID
	var library LibraryID
	var newest int64
	count := 0
	for _, mediaID := range fresh {
		var mediaLibrary LibraryID
		var seq int64
		// #nosec G202 -- the certification SQL binds all filter values.
		err := tx.QueryRowContext(ctx, `
			SELECT m.library_id, COALESCE(s.seq, 0) FROM media m
			JOIN library l ON l.id = m.library_id AND l.is_restricted = 0 AND l.encrypted = 0
			LEFT JOIN media_insert_seq s ON s.media_id = m.id
			WHERE m.id = ? AND m.trashed_at_ms IS NULL AND m.extra = 0`+clause,
			append([]any{mediaID}, args...)...).Scan(&mediaLibrary, &seq)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return Notification{}, false, false, err
		}
		if !slices.Contains(profile.Library, mediaLibrary) {
			continue
		}
		count++
		if ref == "" || seq > newest {
			ref, library, newest = mediaID, mediaLibrary, seq
		}
	}
	if count == 0 {
		return Notification{}, false, false, nil
	}
	n := Notification{
		ID: rand.Text(), RecipientProfileID: profileID, Kind: NotificationWatchlistArrival,
		Body: title, LibraryID: library, Ref: string(ref), MediaCount: count, CreatedAt: now,
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO notification (id, recipient_profile_id, kind, title, body, library_id, ref, media_count, created_at_ms)
		VALUES (?, ?, ?, '', ?, ?, ?, ?, ?)
	`, n.ID, n.RecipientProfileID, n.Kind, n.Body, n.LibraryID, n.Ref, n.MediaCount, now.UnixMilli()); err != nil {
		return Notification{}, false, false, err
	}
	return n, push, true, nil
}
