package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// MediaOrientationOverride returns the extra clockwise quarter turns (0 to 3)
// a manager applied to a photo, on top of the file's own EXIF orientation
// (CORE-2991). It is read from the Media's own plane; an unknown or sealed
// Media reports 0.
func (s *Store) MediaOrientationOverride(ctx context.Context, mediaID MediaID) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if errors.Is(err, errPlaneMediaNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var turns int
	err = plane.reader.QueryRowContext(ctx,
		`SELECT quarter_turns FROM media_orientation_override WHERE media_id = ?`, mediaID).Scan(&turns)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return turns, err
}

// RotateMediaOrientation adds quarterTurns clockwise quarter turns (negative
// turns counter-clockwise) to the Media's override and returns the new total
// in 0 to 3. A total of 0 removes the row. The original file is never touched.
func (s *Store) RotateMediaOrientation(ctx context.Context, mediaID MediaID, quarterTurns int) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return 0, err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var current int
	err = tx.QueryRowContext(ctx,
		`SELECT quarter_turns FROM media_orientation_override WHERE media_id = ?`, mediaID).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	total := ((current+quarterTurns)%4 + 4) % 4
	if total == 0 {
		_, err = tx.ExecContext(ctx, `DELETE FROM media_orientation_override WHERE media_id = ?`, mediaID)
	} else {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO media_orientation_override(media_id, quarter_turns, updated_at_ms) VALUES (?, ?, ?)
			ON CONFLICT(media_id) DO UPDATE SET quarter_turns = excluded.quarter_turns, updated_at_ms = excluded.updated_at_ms`,
			mediaID, total, time.Now().UnixMilli())
	}
	if err != nil {
		return 0, err
	}
	return total, tx.Commit()
}
