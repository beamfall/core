package store

import (
	"context"
	"database/sql"
	"strings"
)

// QueuePreviewKeeper retains server-only stream locations outside both databases.
// Calls run under the catalog writer reservation and must not reenter Store.
type QueuePreviewKeeper interface {
	RetainPreview(ProfileID, MediaID) error
	ReleasePreview(MediaID)
	PrunePreviews(map[MediaID]bool) error
}

// SetQueuePreviewKeeper also reconciles leftovers from a crash between a
// queue commit and private file cleanup, including startup privacy replays.
func (s *Store) SetQueuePreviewKeeper(ctx context.Context, k QueuePreviewKeeper) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queuePreviews = k
	return s.pruneQueuePreviewsLocked(ctx)
}

func (s *Store) PreviewQueued(ctx context.Context, profile ProfileID, id MediaID) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.guardLocked() != nil || profile == "" {
		return false
	}
	var found bool
	err := s.eventsR.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM play_queue WHERE profile_id=? AND media_id=?)", profile, id).Scan(&found)
	return err == nil && found
}

func (s *Store) queuedProvisional(ctx context.Context) (map[MediaID]bool, error) {
	rows, err := s.eventsR.QueryContext(ctx, "SELECT DISTINCT media_id FROM play_queue WHERE media_id LIKE 'media-prov-%'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[MediaID]bool{}
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// The writer reservation serializes this with queue changes and expiry. On
// restart a fresh registration can also repair a queue from an older server.
func (s *Store) RefreshQueuedPreview(ctx context.Context, profile ProfileID, id MediaID) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if s.queuePreviews == nil {
		return nil
	}
	_, release, err := beginCatalogPolicyTx(ctx, s.catalogW)
	if err != nil {
		return err
	}
	defer release()
	var queued bool
	if err := s.eventsR.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM play_queue WHERE profile_id=? AND media_id=?)", profile, id).Scan(&queued); err != nil {
		return err
	}
	if queued {
		return s.queuePreviews.RetainPreview(profile, id)
	}
	return nil
}

// Retain before committing a new reference. Release only after the last
// reference is gone, including duplicates and queues on other profiles.
func (s *Store) commitPreviewQueue(ctx context.Context, catalog, events *sql.Tx, profile ProfileID, before, after []queueEntry) error {
	if s.queuePreviews == nil {
		return events.Commit()
	}
	changes := map[MediaID]int{}
	previous := map[MediaID]bool{}
	for _, entry := range before {
		if strings.HasPrefix(string(entry.mediaID), "media-prov-") {
			previous[entry.mediaID] = true
			changes[entry.mediaID]--
		}
	}
	for _, entry := range after {
		if strings.HasPrefix(string(entry.mediaID), "media-prov-") {
			changes[entry.mediaID]++
		}
	}
	var added, removed []MediaID
	committed := false
	defer func() {
		cleanup := added
		if committed {
			cleanup = removed
		}
		for _, id := range cleanup {
			s.queuePreviews.ReleasePreview(id)
		}
	}()
	for id, delta := range changes {
		if delta == 0 {
			continue
		}
		var preview bool
		if err := catalog.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM media_external_id WHERE media_id=? AND scheme=? AND value LIKE 'preview:%')`, id, ProvisionalExternalIDScheme).Scan(&preview); err != nil {
			return err
		}
		if !preview {
			continue
		}
		var count int
		if err := events.QueryRowContext(ctx, "SELECT COUNT(*) FROM play_queue WHERE media_id=?", id).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			removed = append(removed, id)
		}
		if delta > 0 && !previous[id] {
			if err := s.queuePreviews.RetainPreview(profile, id); err != nil {
				return err
			}
			if count == delta {
				added = append(added, id)
			}
		}
	}
	err := events.Commit()
	committed = err == nil
	return err
}

// Privacy and orphan cleanup can remove entries outside writeQueue. Take
// the same reservation after their events transaction has completed, then
// use a fresh snapshot so an overlapping add cannot lose its source.
func (s *Store) pruneQueuePreviewsLocked(ctx context.Context) error {
	if s.queuePreviews == nil {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	_, release, err := beginCatalogPolicyTx(ctx, s.catalogW)
	if err != nil {
		return err
	}
	defer release()
	queued, err := s.queuedProvisional(ctx)
	if err != nil {
		return err
	}
	return s.queuePreviews.PrunePreviews(queued)
}
