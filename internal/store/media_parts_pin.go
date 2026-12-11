package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

// PinnedPartMedia reports the Media holding a file an operator Part edit
// pinned (CORE-3137) or a pairing made a motion Part (CORE-4203) in library,
// or "" when no such file has these bytes. A
// scan sends a pinned file to RefreshPinnedPart rather than an import, so it
// keeps the Media, Version and Part position the operator chose.
func (s *Store) PinnedPartMedia(ctx context.Context, library LibraryID, fingerprint string) (MediaID, error) {
	if fingerprint == "" {
		return "", nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	var id MediaID
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT f.media_id FROM media_file f JOIN media m ON m.id = f.media_id
		WHERE f.content_fingerprint = ? AND (f.part_pinned = 1 OR f.part_role = 'motion') AND m.library_id = ?
	`, fingerprint, library).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// RefreshPinnedPart records a rescan of a pinned file: its path, hashes, size
// and modification time refresh and it is available again, while its Media,
// Version, Part position and the Media row stay as the operator left them.
// Another file the catalog still has at the path goes missing, as an import
// would mark it. It reports false when the file is no longer pinned in
// imported's Library, so the caller imports it instead.
func (s *Store) RefreshPinnedPart(ctx context.Context, imported ImportMediaFile, now time.Time) (bool, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return false, err
	}
	if imported.ContentFingerprint == "" || imported.Path == "" {
		return false, errors.New("a pinned Part refresh needs the file's path and fingerprint")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var pinned bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM media_file f JOIN media m ON m.id = f.media_id
		               WHERE f.content_fingerprint = ? AND (f.part_pinned = 1 OR f.part_role = 'motion') AND m.library_id = ?)
	`, imported.ContentFingerprint, imported.LibraryID).Scan(&pinned); err != nil || !pinned {
		return false, err
	}
	at := timeToMillis(now.UTC())
	if _, err := tx.ExecContext(ctx, `
		UPDATE media_file SET missing_at_ms = ?
		WHERE path = ? AND content_fingerprint <> ? AND missing_at_ms IS NULL
	`, at, imported.Path, imported.ContentFingerprint); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE media_file SET
		  path = ?,
		  oshash = CASE WHEN ? = '' THEN oshash ELSE ? END,
		  phash = CASE WHEN ? = '' THEN phash ELSE ? END,
		  size_bytes = CASE WHEN ? = 0 THEN size_bytes ELSE ? END,
		  mtime_ms = CASE WHEN ? = 0 THEN mtime_ms ELSE ? END,
		  missing_at_ms = NULL,
		  last_seen_at_ms = ?
		WHERE content_fingerprint = ?
	`, imported.Path, imported.OSHash, imported.OSHash, imported.PHash, imported.PHash,
		imported.SizeBytes, imported.SizeBytes, mediaFileTimeToMillis(imported.ModTime), mediaFileTimeToMillis(imported.ModTime),
		at, imported.ContentFingerprint); err != nil {
		if isUniqueConstraint(err) {
			// Another file took this one's slot while it was missing; an
			// import resolves that the way it resolves any slot clash.
			return false, nil
		}
		return false, err
	}
	return true, tx.Commit()
}
