package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"
)

// ArtworkAction is one pending post-commit artwork fetch for an identification
// revision: fetch SourceURL into Slot of MediaID.
type ArtworkAction struct {
	MediaID   MediaID
	LibraryID LibraryID
	Revision  int64
	Slot      string
	SourceURL string
	PluginID  string
	ScraperID string
}

// enqueueArtworkActionsTx records the identification's artwork fetches as
// pending actions of its revision, superseding the Media's older pending
// actions, inside the identification transaction.
func enqueueArtworkActionsTx(ctx context.Context, tx *sql.Tx, id MediaID, revision int64, commit IdentificationCommit, now time.Time) error {
	ms := now.UnixMilli()
	// Always supersede older pending artwork actions, even when the new
	// identification carries no artwork slots, so crash replay cannot later
	// import artwork from the replaced match.
	if _, err := tx.ExecContext(ctx, `
		UPDATE media_artwork_action SET state = 'superseded', completed_at_ms = ?
		WHERE media_id = ? AND state = 'pending'`, ms, id); err != nil {
		return err
	}
	if len(commit.Metadata.Artwork) == 0 {
		return nil
	}
	slots := make([]string, 0, len(commit.Metadata.Artwork))
	for slot, url := range commit.Metadata.Artwork {
		if slot != "" && url != "" {
			slots = append(slots, slot)
		}
	}
	sort.Strings(slots)
	for _, slot := range slots {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO media_artwork_action(media_id, revision, slot, source_url, plugin_id, scraper_id, created_at_ms, owner_library_id)
			SELECT id, ?, ?, ?, ?, ?, ?, library_id FROM media WHERE id = ?`,
			revision, slot, commit.Metadata.Artwork[slot], commit.Provenance.PluginID, commit.Provenance.ScraperID, ms, id); err != nil {
			return err
		}
	}
	return nil
}

// PendingArtworkActions lists up to limit pending artwork actions that are due
// (a deferred retry waits out its backoff), oldest first, from the shared
// catalog and every unsealed Encrypted Library plane.
// A sealed plane's actions wait until it is unsealed.
func (s *Store) PendingArtworkActions(ctx context.Context, limit int) ([]ArtworkAction, error) {
	if limit <= 0 {
		limit = 100
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	nowMS := s.serverNow().UTC().UnixMilli()
	readers := []*sql.DB{s.catalogR}
	for _, db := range s.encryptedDBs {
		if db != nil && db.state == "unsealed-registered" && db.reader != nil {
			readers = append(readers, db.reader)
		}
	}
	var out []ArtworkAction
	for _, reader := range readers {
		rows, err := reader.QueryContext(ctx, `
			SELECT media_id, owner_library_id, revision, slot, source_url, plugin_id, scraper_id
			FROM media_artwork_action WHERE state = 'pending' AND next_attempt_at_ms <= ?
			ORDER BY created_at_ms, media_id, slot LIMIT ?`, nowMS, limit-len(out))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var action ArtworkAction
			if err := rows.Scan(&action.MediaID, &action.LibraryID, &action.Revision, &action.Slot, &action.SourceURL, &action.PluginID, &action.ScraperID); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out = append(out, action)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// CompleteArtworkAction moves one pending action to done with outcome. It
// reports false when the action was already completed or superseded, so of
// any number of workers or replays exactly one completion is recorded.
func (s *Store) CompleteArtworkAction(ctx context.Context, action ArtworkAction, outcome string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, action.MediaID)
	if err != nil {
		return false, err
	}
	res, err := plane.writer.ExecContext(ctx, `
		UPDATE media_artwork_action SET state = 'done', outcome = ?, completed_at_ms = ?
		WHERE media_id = ? AND owner_library_id = ? AND revision = ? AND slot = ? AND state = 'pending'`,
		outcome, s.serverNow().UTC().UnixMilli(), action.MediaID, action.LibraryID, action.Revision, action.Slot)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Artwork fetch retry policy: a failed fetch is retried after an exponential
// backoff from artworkRetryBaseBackoff, capped at artworkRetryMaxBackoff, and
// the action completes with its failure after artworkRetryMaxAttempts fetches.
const (
	artworkRetryMaxAttempts = 6
	artworkRetryBaseBackoff = time.Minute
	artworkRetryMaxBackoff  = 6 * time.Hour
)

// artworkRetryBackoff is the wait before the next fetch after the given number
// of failed attempts (1-based).
func artworkRetryBackoff(attempts int) time.Duration {
	backoff := artworkRetryBaseBackoff
	for i := 1; i < attempts && backoff < artworkRetryMaxBackoff; i++ {
		backoff *= 2
	}
	return min(backoff, artworkRetryMaxBackoff)
}

// DeferArtworkAction records one failed fetch of a pending action. While the
// action has attempts left it stays pending, recording outcome, and is due
// again after a backoff, so PendingArtworkActions returns it only then; the
// last allowed failure completes it with outcome. It reports whether this call
// changed the action, and false when the action was already completed or
// superseded, so a retry is recorded at most once per failed fetch.
func (s *Store) DeferArtworkAction(ctx context.Context, action ArtworkAction, outcome string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, action.MediaID)
	if err != nil {
		return false, err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	key := []any{action.MediaID, action.LibraryID, action.Revision, action.Slot}
	var attempts int
	err = tx.QueryRowContext(ctx, `
		SELECT attempts FROM media_artwork_action
		WHERE media_id = ? AND owner_library_id = ? AND revision = ? AND slot = ? AND state = 'pending'`, key...).Scan(&attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	attempts++
	now := s.serverNow().UTC()
	if attempts >= artworkRetryMaxAttempts {
		_, err = tx.ExecContext(ctx, `
			UPDATE media_artwork_action SET state = 'done', outcome = ?, attempts = ?, completed_at_ms = ?
			WHERE media_id = ? AND owner_library_id = ? AND revision = ? AND slot = ? AND state = 'pending'`,
			append([]any{outcome, attempts, now.UnixMilli()}, key...)...)
	} else {
		_, err = tx.ExecContext(ctx, `
			UPDATE media_artwork_action SET outcome = ?, attempts = ?, next_attempt_at_ms = ?
			WHERE media_id = ? AND owner_library_id = ? AND revision = ? AND slot = ? AND state = 'pending'`,
			append([]any{outcome, attempts, now.Add(artworkRetryBackoff(attempts)).UnixMilli()}, key...)...)
	}
	if err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// PendingArtworkActionsForMedia lists the Media's pending artwork actions that
// are due on its own plane, slot order. Like PendingArtworkActions it leaves out
// an action still waiting out its retry backoff, so a Fix Match retry or an
// inline apply cannot fetch it early and spend its attempts (CORE-3511).
func (s *Store) PendingArtworkActionsForMedia(ctx context.Context, id MediaID) ([]ArtworkAction, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT media_id, owner_library_id, revision, slot, source_url, plugin_id, scraper_id
		FROM media_artwork_action WHERE media_id = ? AND state = 'pending' AND next_attempt_at_ms <= ?
		ORDER BY slot`, id, s.serverNow().UTC().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ArtworkAction
	for rows.Next() {
		var action ArtworkAction
		if err := rows.Scan(&action.MediaID, &action.LibraryID, &action.Revision, &action.Slot, &action.SourceURL, &action.PluginID, &action.ScraperID); err != nil {
			return nil, err
		}
		out = append(out, action)
	}
	return out, rows.Err()
}
