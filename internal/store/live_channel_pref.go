package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

// Live channel preferences (CORE-4450) are a Profile's own star, hide and
// order over the Live Sources it can see, so each Profile keeps its own
// lineup view and every client reads the same one from the server. A Live
// Source the Profile has not touched has no row; a row whose values return to
// the defaults is deleted. Another Profile's rows are never read or written:
// every call names the session Profile.

// MaxLiveChannelPrefsPerProfile bounds the rows one Profile keeps, and so the
// channels one reorder may name.
const MaxLiveChannelPrefsPerProfile = 5000

// LiveChannelPref is one Profile's preference for one Live Source. Position is
// nil for a channel the Profile has not placed.
type LiveChannelPref struct {
	MediaID   MediaID
	Favorite  bool
	Hidden    bool
	Position  *int
	UpdatedAt time.Time
}

// LiveChannelPrefPatch sets the star or hide flag; a nil field keeps its
// stored value.
type LiveChannelPrefPatch struct {
	Favorite *bool
	Hidden   *bool
}

// LiveChannelPrefs lists profileID's preferences, placed channels first in
// position order, then the rest by Media id. Live Sources the filter no longer
// shows are left out.
func (s *Store) LiveChannelPrefs(ctx context.Context, profileID ProfileID, filter LibraryFilter) ([]LiveChannelPref, error) {
	if profileID == "" {
		return nil, ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.eventsR.QueryContext(ctx, `
		SELECT media_id, favorite, hidden, position, updated_at_ms FROM live_channel_pref
		WHERE profile_id = ?
		ORDER BY position IS NULL, position, media_id`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []LiveChannelPref
	for rows.Next() {
		var pref LiveChannelPref
		var favorite, hidden int
		var position sql.NullInt64
		var updatedMS int64
		if err := rows.Scan(&pref.MediaID, &favorite, &hidden, &position, &updatedMS); err != nil {
			return nil, err
		}
		pref.Favorite, pref.Hidden = favorite != 0, hidden != 0
		if position.Valid {
			p := int(position.Int64)
			pref.Position = &p
		}
		pref.UpdatedAt = millisToTime(updatedMS)
		all = append(all, pref)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	prefs := make([]LiveChannelPref, 0, len(all))
	for _, pref := range all {
		if _, err := s.liveTuningLocked(ctx, filter, pref.MediaID); err != nil {
			if errors.Is(err, ErrLiveSourceNotFound) {
				continue
			}
			return nil, err
		}
		prefs = append(prefs, pref)
	}
	return prefs, nil
}

// SetLiveChannelPref stars or hides one Live Source for profileID. The Live
// Source must be visible to the caller. Clearing both flags on a channel with
// no position removes its row.
func (s *Store) SetLiveChannelPref(ctx context.Context, profileID ProfileID, mediaID MediaID, patch LiveChannelPrefPatch, filter LibraryFilter, now time.Time) error {
	if err := s.guardAuthority(serverrole.FaceEngagement); err != nil {
		return err
	}
	if profileID == "" || mediaID == "" {
		return ValidationError("profile ID and media ID are required")
	}
	if patch.Favorite == nil && patch.Hidden == nil {
		return ValidationError("nothing to update")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if err := s.ensureNotPlayerProfileLocked(ctx, profileID); err != nil {
		return err
	}
	if _, err := s.liveTuningLocked(ctx, filter, mediaID); err != nil {
		return err
	}
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	var favorite, hidden int
	var position sql.NullInt64
	err = tx.QueryRowContext(ctx, `
		SELECT favorite, hidden, position FROM live_channel_pref WHERE profile_id = ? AND media_id = ?`,
		profileID, mediaID).Scan(&favorite, &hidden, &position)
	existed := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if patch.Favorite != nil {
		favorite = boolToInt(*patch.Favorite)
	}
	if patch.Hidden != nil {
		hidden = boolToInt(*patch.Hidden)
	}
	if favorite == 0 && hidden == 0 && !position.Valid {
		if _, err := tx.ExecContext(ctx, `DELETE FROM live_channel_pref WHERE profile_id = ? AND media_id = ?`, profileID, mediaID); err != nil {
			return err
		}
		return tx.Commit()
	}
	if !existed {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM live_channel_pref WHERE profile_id = ?`, profileID).Scan(&count); err != nil {
			return err
		}
		if count >= MaxLiveChannelPrefsPerProfile {
			return ValidationError("too many channel preferences for this profile (limit 5000)")
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO live_channel_pref(profile_id, media_id, favorite, hidden, position, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(profile_id, media_id) DO UPDATE SET favorite = excluded.favorite, hidden = excluded.hidden, updated_at_ms = excluded.updated_at_ms`,
		profileID, mediaID, favorite, hidden, position, timeToMillis(now.UTC())); err != nil {
		return err
	}
	return tx.Commit()
}

// ReorderLiveChannels places mediaIDs, in order, at positions 0..n-1 for
// profileID, and clears the position of every other channel the Profile had
// placed. Each must be a visible Live Source, and none may repeat.
func (s *Store) ReorderLiveChannels(ctx context.Context, profileID ProfileID, mediaIDs []MediaID, filter LibraryFilter, now time.Time) error {
	if err := s.guardAuthority(serverrole.FaceEngagement); err != nil {
		return err
	}
	if profileID == "" {
		return ValidationError("profile ID is required")
	}
	if len(mediaIDs) > MaxLiveChannelPrefsPerProfile {
		return ValidationError("too many channels to order (limit 5000)")
	}
	seen := make(map[MediaID]struct{}, len(mediaIDs))
	for _, id := range mediaIDs {
		if _, dup := seen[id]; dup || id == "" {
			return ValidationError("channel order must name each channel once")
		}
		seen[id] = struct{}{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if err := s.ensureNotPlayerProfileLocked(ctx, profileID); err != nil {
		return err
	}
	for _, id := range mediaIDs {
		if _, err := s.liveTuningLocked(ctx, filter, id); err != nil {
			return err
		}
	}
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	nowMS := timeToMillis(now.UTC())
	if _, err := tx.ExecContext(ctx, `UPDATE live_channel_pref SET position = NULL, updated_at_ms = ? WHERE profile_id = ? AND position IS NOT NULL`, nowMS, profileID); err != nil {
		return err
	}
	for i, id := range mediaIDs {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO live_channel_pref(profile_id, media_id, position, updated_at_ms) VALUES (?, ?, ?, ?)
			ON CONFLICT(profile_id, media_id) DO UPDATE SET position = excluded.position, updated_at_ms = excluded.updated_at_ms`,
			profileID, id, i, nowMS); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM live_channel_pref WHERE profile_id = ? AND favorite = 0 AND hidden = 0 AND position IS NULL`, profileID); err != nil {
		return err
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM live_channel_pref WHERE profile_id = ?`, profileID).Scan(&count); err != nil {
		return err
	}
	if count > MaxLiveChannelPrefsPerProfile {
		return ValidationError("too many channel preferences for this profile (limit 5000)")
	}
	return tx.Commit()
}
