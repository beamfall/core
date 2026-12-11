package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// ErrIdentificationStale refuses a commit whose ExpectState no longer matches
// the Media's identification state: another writer appended a revision or
// changed a manual lock or the operator ordinal after the caller read it.
// Nothing is written.
const ErrIdentificationStale = ValidationError("identification state changed after it was read")

// MediaIdentificationState digests what a Fix Match plan binds on one visible
// Media: its newest identification revision, its manual and local field locks
// and its operator ordinal. A commit that names the digest in
// IdentificationCommit.ExpectState compares it again inside its own
// transaction, so a lock edit, metadata edit, scan, refresh or other
// identification that lands after the read refuses the commit whichever path
// wrote it (CORE-0707).
func (s *Store) MediaIdentificationState(ctx context.Context, id MediaID, filter LibraryFilter) (string, error) {
	if id == "" {
		return "", ValidationError("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return "", err
	}
	if _, err := s.visibleMediaSQLFrom(ctx, plane.reader, id, filter); err != nil {
		return "", err
	}
	return mediaIdentificationStateFrom(ctx, plane.reader, id)
}

type identificationStateQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func mediaIdentificationStateFrom(ctx context.Context, q identificationStateQueryer, id MediaID) (string, error) {
	var state struct {
		Revision  int64
		RequestID sql.NullString
		Locks     [][2]string
		Ordinal   *MediaOrdinal
	}
	err := q.QueryRowContext(ctx, `
		SELECT revision, request_id FROM media_identification_revision
		WHERE media_id = ? ORDER BY revision DESC LIMIT 1`, id).Scan(&state.Revision, &state.RequestID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	rows, err := q.QueryContext(ctx,
		"SELECT field, source FROM media_field_provenance WHERE media_id = ? AND source IN (?, ?) ORDER BY field",
		id, string(MutationSourceManual), string(MutationSourceLocal))
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var lock [2]string
		if err := rows.Scan(&lock[0], &lock[1]); err != nil {
			return "", err
		}
		state.Locks = append(state.Locks, lock)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	var ordinal MediaOrdinal
	err = q.QueryRowContext(ctx,
		`SELECT sequence, ordinal_index FROM media_operator_ordinal WHERE media_id = ?`, id).
		Scan(&ordinal.Sequence, &ordinal.Index)
	switch {
	case err == nil:
		state.Ordinal = &ordinal
	case !errors.Is(err, sql.ErrNoRows):
		return "", err
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}
