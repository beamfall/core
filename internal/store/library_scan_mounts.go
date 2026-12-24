package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"time"
)

// libraryScanMountsConfigPrefix keys a Library's ScanMounts in server_config;
// an Encrypted Library keeps them on its own plane instead, since mount points
// name private folders.
const (
	libraryScanMountsConfigPrefix = "library.scan-mounts."
	encryptedScanMountsKey        = "scan_mounts"
)

// ScanMounts is what a Library's scans know about the drives its files are on
// (CORE-5048).
type ScanMounts struct {
	// Since is when scans began recording mounts. A file last seen earlier may
	// be on a drive that Mounts does not list.
	Since time.Time
	// Mounts maps a mount point to an opaque ID of the filesystem found there.
	Mounts map[string]string
}

type scanMountsRecord struct {
	SinceMS int64             `json:"since"`
	Mounts  map[string]string `json:"mounts,omitempty"`
}

// LibraryScanMounts reads the Library's recorded mounts. Since is zero when no
// scan has recorded any.
func (s *Store) LibraryScanMounts(ctx context.Context, libraryID LibraryID) (ScanMounts, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ScanMounts{}, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return ScanMounts{}, err
	}
	return readScanMounts(ctx, plane, plane.reader)
}

// UpdateLibraryScanMounts applies update to the Library's recorded mounts in
// one transaction, so scans of different roots do not undo each other, and
// returns the result. The first update sets Since to now.
func (s *Store) UpdateLibraryScanMounts(ctx context.Context, libraryID LibraryID, now time.Time, update func(mounts map[string]string)) (ScanMounts, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ScanMounts{}, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return ScanMounts{}, err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return ScanMounts{}, err
	}
	defer tx.Rollback()
	recorded, err := readScanMounts(ctx, plane, tx)
	if err != nil {
		return ScanMounts{}, err
	}
	before := maps.Clone(recorded.Mounts)
	update(recorded.Mounts)
	if !recorded.Since.IsZero() && maps.Equal(before, recorded.Mounts) {
		return recorded, nil
	}
	if recorded.Since.IsZero() {
		recorded.Since = time.UnixMilli(now.UnixMilli()).UTC()
	}
	value, err := json.Marshal(scanMountsRecord{SinceMS: recorded.Since.UnixMilli(), Mounts: recorded.Mounts})
	if err != nil {
		return ScanMounts{}, err
	}
	if plane.encrypted {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO encrypted_library_metadata(key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value
		`, encryptedScanMountsKey, string(value))
	} else {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO server_config(key, value, updated_at_ms) VALUES (?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at_ms = excluded.updated_at_ms
		`, libraryScanMountsConfigPrefix+string(libraryID), string(value), now.UnixMilli())
	}
	if err != nil {
		return ScanMounts{}, err
	}
	return recorded, tx.Commit()
}

func readScanMounts(ctx context.Context, plane catalogPlane, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (ScanMounts, error) {
	query, key := `SELECT value FROM server_config WHERE key = ?`, libraryScanMountsConfigPrefix+string(plane.libraryID)
	if plane.encrypted {
		query, key = `SELECT value FROM encrypted_library_metadata WHERE key = ?`, encryptedScanMountsKey
	}
	out := ScanMounts{Mounts: map[string]string{}}
	var value string
	err := q.QueryRowContext(ctx, query, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return ScanMounts{}, err
	}
	var record scanMountsRecord
	if err := json.Unmarshal([]byte(value), &record); err != nil {
		return ScanMounts{}, err
	}
	out.Since = time.UnixMilli(record.SinceMS).UTC()
	maps.Copy(out.Mounts, record.Mounts)
	return out, nil
}

// LibraryFilePathsUnder lists every live file path the Library records at or
// below dir, further copies of a file included.
func (s *Store) LibraryFilePathsUnder(ctx context.Context, libraryID LibraryID, dir string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	prefix := dirPrefix(dir)
	return queryIDs[string](ctx, plane.reader, `
		SELECT f.path FROM media_file f JOIN media m ON m.id = f.media_id
		WHERE m.library_id = ?1 AND m.trashed_at_ms IS NULL AND f.missing_at_ms IS NULL
		  AND (f.path = ?2 OR substr(f.path, 1, length(?3)) = ?3)
		UNION
		SELECT c.path FROM media_file_copy c
		JOIN media_file f ON f.content_fingerprint = c.content_fingerprint
		JOIN media m ON m.id = f.media_id
		WHERE m.library_id = ?1 AND m.trashed_at_ms IS NULL
		  AND (c.path = ?2 OR substr(c.path, 1, length(?3)) = ?3)
	`, libraryID, dir, prefix)
}
