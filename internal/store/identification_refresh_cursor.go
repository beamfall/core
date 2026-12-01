package store

import (
	"context"
	"database/sql"
	"errors"
)

// libraryJobCursorKeyPrefix namespaces a Library-wide job's Media-ID cursor
// among the Encrypted Library plane's encrypted_library_metadata keys.
const libraryJobCursorKeyPrefix = "library_job_cursor/"

// ErrLibraryJobCursorShared reports that the Library's catalog plane is the
// shared catalog, so its jobs keep their cursor in the job checkpoint.
var ErrLibraryJobCursorShared = errors.New("library job cursor: Library has no private plane")

// LibraryJobCursor reads the Media-ID cursor a durable Library-wide job (the
// metadata refresh) keeps on an Encrypted Library's own plane (CORE-0706,
// ADR-0045), so the shared job checkpoint never holds a private Media ID.
// private is false for a plaintext Library, whose jobs keep their cursor in
// the checkpoint; an Encrypted Library with no readable plane returns
// ErrEncryptedLibraryDBDisabled. An unset cursor is "".
func (s *Store) LibraryJobCursor(ctx context.Context, libraryID LibraryID, jobID JobID) (cursor MediaID, private bool, err error) {
	if libraryID == "" || jobID == "" {
		return "", false, ValidationError("library ID and job ID are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", false, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return "", false, err
	}
	if !plane.encrypted {
		return "", false, nil
	}
	err = plane.reader.QueryRowContext(ctx, `SELECT value FROM encrypted_library_metadata WHERE key = ?`,
		libraryJobCursorKeyPrefix+string(jobID)).Scan(&cursor)
	if errors.Is(err, sql.ErrNoRows) {
		return "", true, nil
	}
	if err != nil {
		return "", true, err
	}
	return cursor, true, nil
}

// SetLibraryJobCursor records a job's Media-ID cursor on an Encrypted
// Library's own plane; an empty cursor clears it. A plaintext Library is
// refused with ErrLibraryJobCursorShared rather than written to the shared
// catalog, and a sealed one with ErrEncryptedLibraryDBDisabled.
func (s *Store) SetLibraryJobCursor(ctx context.Context, libraryID LibraryID, jobID JobID, cursor MediaID) error {
	if libraryID == "" || jobID == "" {
		return ValidationError("library ID and job ID are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return err
	}
	if !plane.encrypted {
		return ErrLibraryJobCursorShared
	}
	key := libraryJobCursorKeyPrefix + string(jobID)
	if cursor == "" {
		_, err = plane.writer.ExecContext(ctx, `DELETE FROM encrypted_library_metadata WHERE key = ?`, key)
		return err
	}
	_, err = plane.writer.ExecContext(ctx, `
		INSERT INTO encrypted_library_metadata(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, key, string(cursor))
	return err
}
