package store

import (
	"context"
	"slices"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

func roundedPartDurationSeconds(millis int64) int {
	return int((millis + 500) / 1000)
}

const (
	PartBoundaryMarkerMethod  = "part-boundary"
	ChapterImportMarkerMethod = "chapter-import"
)

// ReplaceMultiPartTimeline persists the default Version's runtime and its
// detected Markers in one transaction, provided the imported Parts are still
// current. Boundaries are indexed by Part, with a zero entry for a Part that
// already has chapters. Encrypted libraries keep the runtime in their own
// catalog plane.
func (s *Store) ReplaceMultiPartTimeline(ctx context.Context, id MediaID, parts []MediaFile, durationMillis int64, chapters, boundaries []Marker, now time.Time) error {
	if len(parts) < 2 || durationMillis <= 0 {
		return nil
	}
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return err
	}
	preparedChapters, err := prepareDetectedMarkers(id, ChapterImportMarkerMethod, chapters)
	if err != nil {
		return err
	}
	var preparedBoundaries []Marker
	for i, marker := range boundaries {
		if marker.EndSeconds == nil {
			continue
		}
		prepared, err := prepareDetectedMarker(id, PartBoundaryMarkerMethod, i, marker)
		if err != nil {
			return err
		}
		preparedBoundaries = append(preparedBoundaries, prepared)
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
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A trailing Part absent from this scan may still be live until the
	// end-of-scan missing-file pass. Compare the membership this import saw.
	current, err := mediaPartFingerprintsTx(ctx, tx, id, timeToMillis(parts[0].LastSeenAt))
	if err != nil {
		return err
	}
	expected := make([]string, 0, len(parts))
	for _, part := range parts {
		expected = append(expected, part.ContentFingerprint)
	}
	if !slices.Equal(current, expected) {
		return nil
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE media SET duration_seconds = ?, multipart_duration_ms = ?
		WHERE id = ? AND trashed_at_ms IS NULL
	`, roundedPartDurationSeconds(durationMillis), durationMillis, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected == 0 {
		return err
	}
	if !plane.encrypted {
		if err := replaceDetectedMarkersTx(ctx, tx, id, PartBoundaryMarkerMethod, preparedBoundaries, now); err != nil {
			return err
		}
		if err := replaceDetectedMarkersTx(ctx, tx, id, ChapterImportMarkerMethod, preparedChapters, now); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if !plane.encrypted {
		s.emitMediaUpdated(ctx, id)
	}
	return nil
}
