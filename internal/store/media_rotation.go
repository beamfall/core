package store

import (
	"context"
	"database/sql"
	"errors"
)

// Media rotation (CORE-2991) is the non-destructive rotate of a still image:
// a clockwise quarter-turn override the artwork pipeline applies on top of the
// source's own EXIF orientation when it derives previews and thumbnails. The
// original file is never rewritten, and a rescan does not touch the row, so an
// override outlives every rescan of the same Media.

// ValidMediaRotation reports whether degrees is a storable override: 0 (none)
// or a clockwise quarter turn.
func ValidMediaRotation(degrees int) bool {
	switch degrees {
	case 0, 90, 180, 270:
		return true
	}
	return false
}

// SetMediaRotation records a visible Media's orientation override, in
// clockwise degrees; 0 clears it. A hidden or unknown Media is rejected before
// any write, exactly like the other per-Media curation writes.
func (s *Store) SetMediaRotation(ctx context.Context, id MediaID, degrees int, filter LibraryFilter) error {
	if id == "" {
		return ValidationError("media ID is required")
	}
	if !ValidMediaRotation(degrees) {
		return ValidationError("rotation must be 0, 90, 180 or 270")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return err
	}
	catalog, tx, release, err := s.beginCatalogPlaneWrite(ctx, plane)
	if err != nil {
		return err
	}
	defer release()
	live, err := s.liveLibraryWriteFilter(ctx, catalog, filter)
	if err != nil {
		return err
	}
	visible, err := visibleLibraryWriteMedia(ctx, plane.writeMediaReaders(catalog, tx), []MediaID{id}, filter, live)
	if err != nil {
		return err
	}
	if _, ok := visible[id]; !ok {
		return errPlaneMediaNotFound
	}
	if degrees == 0 {
		_, err = tx.ExecContext(ctx, `DELETE FROM media_rotation WHERE media_id = ?`, id)
	} else {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO media_rotation (media_id, degrees) VALUES (?, ?)
			ON CONFLICT(media_id) DO UPDATE SET degrees = excluded.degrees`, id, degrees)
	}
	if err != nil {
		return err
	}
	return s.commitLibraryWrite(tx, live)
}

// MediaRotation returns a Media's orientation override in clockwise degrees,
// 0 when it has none. It reads the plane that owns the Media and applies no
// visibility filter: callers are the artwork pipeline, which derives for any
// Media it holds, and reads that already passed one.
func (s *Store) MediaRotation(ctx context.Context, id MediaID) (int, error) {
	if id == "" {
		return 0, ValidationError("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return 0, err
	}
	var degrees int
	err = plane.reader.QueryRowContext(ctx, `SELECT degrees FROM media_rotation WHERE media_id = ?`, id).Scan(&degrees)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return degrees, err
}
