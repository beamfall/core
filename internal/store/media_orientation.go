package store

import (
	"context"
	"errors"
	"fmt"
)

// ErrMediaNotRotatable reports a rotate request for a Media that is not a
// still image (CORE-2991): only image derivation applies the override.
var ErrMediaNotRotatable = errors.New("only image media can be rotated")

// ValidMediaRotation reports whether degrees is a clockwise quarter turn the
// orientation override can hold: 0 (none), 90, 180 or 270.
func ValidMediaRotation(degrees int) bool {
	switch degrees {
	case 0, 90, 180, 270:
		return true
	}
	return false
}

// SetMediaOrientationOverride records the clockwise rotation a user applied to
// a visible image Media (CORE-2991). The original file is never touched: the
// override lives on the Media row, preview and thumbnail derivation apply it,
// and no scan writes it, so a rescan keeps it. A Media the filter hides reads
// as not found, so one Profile can never rotate another's private image.
func (s *Store) SetMediaOrientationOverride(ctx context.Context, id MediaID, filter LibraryFilter, degrees int) error {
	if !ValidMediaRotation(degrees) {
		return fmt.Errorf("invalid rotation %d: want 0, 90, 180 or 270", degrees)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	media, err := s.visibleMediaSQL(ctx, id, filter)
	if err != nil {
		return err
	}
	if media.Class != MediaClassImage {
		return ErrMediaNotRotatable
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return err
	}
	_, err = plane.writer.ExecContext(ctx,
		`UPDATE media SET orientation_override = ? WHERE id = ? AND media_class = ?`,
		degrees, id, string(MediaClassImage))
	return err
}

// MediaOrientationOverride returns the clockwise rotation recorded for a Media,
// 0 when none. It is a server-internal read for derivation, which has already
// bound the Media to its owning Library; it carries no viewer filter.
func (s *Store) MediaOrientationOverride(ctx context.Context, id MediaID) (int, error) {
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
	err = plane.reader.QueryRowContext(ctx,
		`SELECT orientation_override FROM media WHERE id = ?`, id).Scan(&degrees)
	return degrees, err
}
