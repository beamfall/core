package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
)

// MediaFileBackfill is what the catalog still lacks for one available file. A
// scan fills these even when the file is unchanged.
type MediaFileBackfill struct {
	// FillsDuration: a probe of the file can fill its Media's duration. It is
	// the first part of a non-image Media.
	FillsDuration bool
	// Duration: FillsDuration, and the Media holds no duration because an
	// earlier rescan cleared it or its probe failed.
	Duration bool
	// Streams: FillsDuration, and the file has no streams while another of its
	// Media does. Versions share one duration, so once one is probed only this
	// tells that the other was not. A pinned Part is never reported, because
	// its import stores no streams. Nor is a Version split into parts: its first
	// part may never yield any, and probing it would probe every part on each
	// scan. Such a Version is probed only for a missing duration.
	Streams bool
	// PHash: the file belongs to an image Media and has no perceptual hash,
	// because it predates hashing or its hash once failed (CORE-0308).
	PHash bool
	// LocalExtraction: local extraction has not completed for the file's
	// content on its Media.
	LocalExtraction bool
	// LegacyParserFields: the Media holds a parser field written before parser
	// ownership was recorded. The next probed parse settles it for every file
	// of the Media (CORE-2554).
	LegacyParserFields bool
}

// mediaFileBackfillSQL runs once per unchanged file, so it seeks the file by
// path and its Media by id and never lists the Library. The CASE stops at the
// first WHEN that holds, so only a first part lists the Media's other files.
// Were every part to do so, a Media of many parts would cost quadratic work.
const mediaFileBackfillSQL = `
	SELECT f.part_ordinal = 0 AND m.media_class <> ?,
	  m.duration_seconds <= 0,
	  CASE
	    WHEN f.part_ordinal <> 0 OR m.media_class = ? OR f.part_pinned <> 0 OR f.part_role <> '' THEN 0
	    WHEN EXISTS (
	      SELECT 1 FROM media_file_stream s WHERE s.content_fingerprint = f.content_fingerprint
	    ) THEN 0
	    WHEN EXISTS (
	      SELECT 1 FROM media_file part
	      WHERE part.media_id = f.media_id AND part.version_label = f.version_label
	        AND part.part_ordinal <> 0 AND part.missing_at_ms IS NULL
	    ) THEN 0
	    ELSE EXISTS (
	      SELECT 1 FROM media_file sibling
	      JOIN media_file_stream s ON s.content_fingerprint = sibling.content_fingerprint
	      WHERE sibling.media_id = f.media_id
	    )
	  END,
	  m.media_class = ? AND COALESCE(f.phash, '') = '',
	  m.trashed_at_ms IS NULL AND NOT EXISTS (
	    SELECT 1 FROM media_field_provenance p
	    WHERE p.media_id = m.id AND p.field = 'local-extract:' || f.content_fingerprint
	  ),
	  EXISTS (
	    SELECT 1 FROM media_field_provenance p
	    WHERE p.media_id = m.id AND p.parser_owned IN (?, ?)
	  ),
	  m.media_class
	FROM media_file f
	JOIN media m ON m.id = f.media_id
	WHERE f.path = ? AND f.missing_at_ms IS NULL AND m.library_id = ?
	`

func mediaFileBackfillArgs(libraryID LibraryID, path string) []any {
	return []any{MediaClassImage, MediaClassImage, MediaClassImage, parserOwnedLegacy, parserOwnedLegacyScan, path, libraryID}
}

// MediaFileBackfill reports what the Library's available file at path still
// lacks. LocalExtraction is reported only for Media of extractClass, or of any
// class when it is empty. A path the Library does not hold lacks nothing.
func (s *Store) MediaFileBackfill(ctx context.Context, libraryID LibraryID, path string, extractClass MediaClass) (MediaFileBackfill, error) {
	if libraryID == "" {
		return MediaFileBackfill{}, errors.New("library ID is required")
	}
	if path == "" {
		return MediaFileBackfill{}, errors.New("path is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return MediaFileBackfill{}, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return MediaFileBackfill{}, err
	}
	var out MediaFileBackfill
	var class MediaClass
	err = plane.reader.QueryRowContext(ctx, mediaFileBackfillSQL,
		mediaFileBackfillArgs(libraryID, path)...,
	).Scan(&out.FillsDuration, &out.Duration, &out.Streams, &out.PHash, &out.LocalExtraction, &out.LegacyParserFields, &class)
	if errors.Is(err, sql.ErrNoRows) {
		return MediaFileBackfill{}, nil
	}
	if err != nil {
		return MediaFileBackfill{}, err
	}
	out.Duration = out.Duration && out.FillsDuration
	out.LocalExtraction = out.LocalExtraction && (extractClass == "" || class == extractClass)
	return out, nil
}

// mediaLacksFieldSQL is MediaLackingFieldInLibrary for one Media.
const mediaLacksFieldSQL = `
	SELECT m.media_class
	FROM media m
	WHERE m.id = ? AND m.library_id = ? AND m.trashed_at_ms IS NULL
	  AND EXISTS (
	    SELECT 1 FROM media_file f
	    WHERE f.media_id = m.id AND f.missing_at_ms IS NULL
	  )
	  AND NOT EXISTS (
	    SELECT 1 FROM media_field_int i
	    WHERE i.media_id = m.id AND i.field = ?
	  )
	`

// MediaLacksField reports whether MediaLackingFieldInLibrary would list the
// Media for any of classes, without listing the Library.
func (s *Store) MediaLacksField(ctx context.Context, libraryID LibraryID, id MediaID, classes []MediaClass, fieldName string) (bool, error) {
	if libraryID == "" {
		return false, errors.New("library ID is required")
	}
	if fieldName == "" {
		return false, errors.New("field name is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return false, err
	}
	var class MediaClass
	err = plane.reader.QueryRowContext(ctx, mediaLacksFieldSQL, id, libraryID, fieldName).Scan(&class)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && slices.Contains(classes, class), err
}
