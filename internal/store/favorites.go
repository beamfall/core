package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// SetMediaFavorite records or clears a Profile's favorite bit for one
// visible Media item. The visible-media check runs before both insert and
// delete so hidden and absent targets are indistinguishable and hidden rows
// cannot be deleted by a relocked caller.
//
// The check and the write run inside a catalog write transaction. SQLite's
// single catalog writer serialises them against Subscription retention, which
// decides and trashes in one such transaction: a Favorite either lands before
// the decision and protects the Media, or finds it already in Trash.
func (s *Store) SetMediaFavorite(ctx context.Context, profileID ProfileID, mediaID MediaID, favorite bool, filter LibraryFilter) error {
	if profileID == "" || mediaID == "" {
		return ValidationError("profile ID and media ID are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if err := s.ensureNotPlayerProfileLocked(ctx, profileID); err != nil {
		return err
	}
	catalog, live, release, err := s.beginLiveLibraryWrite(ctx, filter)
	if err != nil {
		return err
	}
	defer release()
	visible, err := visibleProfileStateWriteMedia(ctx, s.liveWriteMediaReaders(catalog), []MediaID{mediaID}, filter, live)
	if err != nil {
		return err
	}
	if _, ok := visible[mediaID]; !ok {
		return errPlaneMediaNotFound
	}
	if err := s.checkLibraryWriteDeadline(live); err != nil {
		return err
	}
	if favorite {
		_, err = s.eventsW.ExecContext(ctx, `
			INSERT INTO media_favorite(profile_id, media_id, favorited_at_ms)
			VALUES (?, ?, ?)
			ON CONFLICT(profile_id, media_id) DO UPDATE SET
			  favorited_at_ms = excluded.favorited_at_ms
		`, profileID, mediaID, timeToMillis(time.Now().UTC()))
	} else {
		_, err = s.eventsW.ExecContext(ctx, `
			DELETE FROM media_favorite
			WHERE profile_id = ? AND media_id = ?
		`, profileID, mediaID)
	}
	if err != nil {
		return err
	}
	return catalog.Commit()
}

// favoriteItemsSQL backs the favorites Source: the Profile's favorited Media
// (CORE-1635) and Entities (CORE-3322), most recently favorited first.
// Read-only over media_favorite and entity_favorite; profileItemsSQL drops the
// targets filter hides.
func (s *Store) favoriteItemsSQL(ctx context.Context, profileID ProfileID, filter LibraryFilter, limit, offset int) ([]SourceItem, error) {
	return s.profileItemsSQL(ctx, filter, favoriteItemsQuery, profileID, limit, offset)
}

const favoriteItemsQuery = `
	WITH caller(profile_id) AS (SELECT ?)
	SELECT kind, id, 0 FROM (
		SELECT 'media' AS kind, f.media_id AS id, f.favorited_at_ms AS at
		FROM media_favorite f JOIN caller c ON f.profile_id = c.profile_id
		UNION ALL
		SELECT 'entity', f.entity_id, f.favorited_at_ms
		FROM entity_favorite f JOIN caller c ON f.profile_id = c.profile_id
	)
	ORDER BY at DESC, kind, id
	LIMIT ? OFFSET ?
`

// SetMediaKeep is the ADR-0051 retention-facing name for the same viewer-
// writable rescue bit as Favorite. Retention only consumes the aggregate
// "any Profile kept/favorited this" boolean, never which Profile set it.
func (s *Store) SetMediaKeep(ctx context.Context, profileID ProfileID, mediaID MediaID, keep bool, filter LibraryFilter) error {
	return s.SetMediaFavorite(ctx, profileID, mediaID, keep, filter)
}

// MediaFavorited reports whether profileID has marked mediaID as favorite.
func (s *Store) MediaFavorited(ctx context.Context, profileID ProfileID, mediaID MediaID) (bool, error) {
	if profileID == "" || mediaID == "" {
		return false, ValidationError("profile ID and media ID are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var one int
	err := s.eventsR.QueryRowContext(ctx, `
		SELECT 1 FROM media_favorite
		WHERE profile_id = ? AND media_id = ?
	`, profileID, mediaID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// MediaFavoritedSet reports the favorited IDs from ids in batches of at most 500.
func (s *Store) MediaFavoritedSet(ctx context.Context, profileID ProfileID, ids []MediaID) (map[MediaID]bool, error) {
	if profileID == "" {
		return nil, ValidationError("profile ID is required")
	}
	unique := make([]MediaID, 0, len(ids))
	seen := make(map[MediaID]bool, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	return s.MediaFavorites(ctx, profileID, unique)
}
