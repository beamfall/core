package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
)

// The three INDEPENDENT suppression scopes ADR-0068 §A requires. They are shape
// words (invariant #1) and the caller always names one — scope is never inferred
// from a generic "Ignore".
const (
	// SuppressionScopeSourceRecord skips one Unmatched Record on re-import. An
	// independent scan may still surface its file; that is a different identity.
	SuppressionScopeSourceRecord = "source-record"
	// SuppressionScopeFile skips one stable file identity on re-scan. Other
	// files and other source records stay eligible.
	SuppressionScopeFile = "file"
	// SuppressionScopeCandidate excludes ONE candidate for ONE Unmatched Record.
	// Ignoring a wrong suggestion never suppresses the whole record.
	SuppressionScopeCandidate = "candidate"
)

// mediaEligibleForUnmatchedSQL applies to a Media row aliased as m on its own
// catalog plane. A Media stays eligible if any available Part or Version file
// is eligible, or if there are no available files. Owned suppressions must
// belong to the same Library. Legacy rows have only their plane and fingerprint.
const mediaEligibleForUnmatchedSQL = `NOT EXISTS (
	SELECT 1 FROM media_file f
	WHERE f.media_id = m.id AND f.missing_at_ms IS NULL
	GROUP BY f.media_id
	HAVING COUNT(*) = SUM(EXISTS (
		SELECT 1 FROM unmatched_suppression s
		WHERE s.scope = '` + SuppressionScopeFile + `' AND s.scope_key = f.content_fingerprint
		AND (s.record_id IS NULL OR EXISTS (
			SELECT 1 FROM unmatched_record r WHERE r.id = s.record_id AND r.library_id = m.library_id
		))
	))
)`

// UnmatchedSuppression is one scoped suppression with the provenance the
// operator surface renders beside its own reset control.
type UnmatchedSuppression struct {
	Scope string
	// Key is the opaque identity within the scope: the Unmatched Record id, the
	// stable content fingerprint, or the record+candidate pair. Core compares it
	// and never parses it for meaning.
	Key string
	// RecordID names the Unmatched Record that supplies the suppression's provenance.
	RecordID string
	// SourceHandle is the display handle captured at suppression time (a path or
	// an external-id summary). Context only — never the durable identity.
	SourceHandle   string
	ActorProfileID ProfileID
	CreatedAt      time.Time
}

// CandidateSuppressionKey pairs a candidate with the record it is suppressed
// FOR, so the same candidate stays eligible for every other record. It is the
// single place that composition is defined — callers never hand-build the key.
func CandidateSuppressionKey(recordID, candidateID string) string {
	return recordID + "\x00" + candidateID
}

// validSuppressionScope reports whether the scope is one of the three ADR-0068
// scopes. An unknown scope is rejected rather than stored, so a typo can never
// create a suppression nothing knows how to reset.
func validSuppressionScope(scope string) bool {
	switch scope {
	case SuppressionScopeSourceRecord, SuppressionScopeFile, SuppressionScopeCandidate:
		return true
	}
	return false
}

// SuppressUnmatched records one scoped suppression. It is idempotent on
// the owned (scope, key) on the record's plane. The catalog index separates
// owned rows from older unowned rows so a new suppression preserves the
// older row. The calling surface resolves visibility and authorization.
func (s *Store) SuppressUnmatched(ctx context.Context, suppression UnmatchedSuppression) error {
	if !validSuppressionScope(suppression.Scope) {
		return ValidationError("scope must be source-record, file, or candidate")
	}
	if strings.TrimSpace(suppression.Key) == "" {
		return ValidationError("suppression key is required")
	}
	createdAt := suppression.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.unmatchedSuppressionPlaneLocked(ctx, suppression.RecordID)
	if err != nil {
		return err
	}
	_, err = plane.writer.ExecContext(ctx, `
		INSERT INTO unmatched_suppression(scope, scope_key, record_id, source_handle, actor_profile_id, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET
			record_id = excluded.record_id,
			source_handle = excluded.source_handle,
			actor_profile_id = excluded.actor_profile_id,
			created_at_ms = excluded.created_at_ms
	`, suppression.Scope, suppression.Key, suppression.RecordID,
		suppression.SourceHandle, nullString(string(suppression.ActorProfileID)),
		timeToMillis(createdAt.UTC()))
	return err
}

// unmatchedSuppressionPlaneLocked refuses a record on a sealed plane so its
// suppression can never fall back to the shared catalog.
func (s *Store) unmatchedSuppressionPlaneLocked(ctx context.Context, recordID string) (catalogPlane, error) {
	if recordID == "" {
		return catalogPlane{}, ErrUnmatchedRecordNotFound
	}
	return s.unmatchedRecordPlaneLocked(ctx, recordID)
}

// ResetUnmatchedSuppression lifts one scoped suppression with the specified
// record provenance.
func (s *Store) ResetUnmatchedSuppression(ctx context.Context, scope, key, recordID string) (bool, error) {
	if !validSuppressionScope(scope) {
		return false, ValidationError("scope must be source-record, file, or candidate")
	}
	if strings.TrimSpace(key) == "" {
		return false, ValidationError("suppression key is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.unmatchedSuppressionPlaneLocked(ctx, recordID)
	if err != nil {
		return false, err
	}
	result, err := plane.writer.ExecContext(ctx,
		"DELETE FROM unmatched_suppression WHERE scope = ? AND scope_key = ? AND record_id = ?", scope, key, recordID)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

// UnmatchedSuppressed reports whether any currently open plane holds the key.
// File-backed Media eligibility uses mediaEligibleForUnmatchedSQL on its own plane.
func (s *Store) UnmatchedSuppressed(ctx context.Context, scope, key string) (bool, error) {
	if !validSuppressionScope(scope) {
		return false, ValidationError("scope must be source-record, file, or candidate")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	for _, plane := range s.expressionReadPlanesLocked() {
		var one int
		err := plane.reader.QueryRowContext(ctx,
			"SELECT 1 FROM unmatched_suppression WHERE scope = ? AND scope_key = ?", scope, key).Scan(&one)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	return false, nil
}

// UnmatchedSuppressions lists visible active suppressions, newest first.
// A recordID narrows the list to that record, including after resolution.
func (s *Store) UnmatchedSuppressions(ctx context.Context, recordID string, filter LibraryFilter) ([]UnmatchedSuppression, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	visible := make(map[LibraryID]bool, len(libraries))
	for _, library := range libraries {
		visible[library.ID] = libraryVisible(library, filter)
	}
	out := []UnmatchedSuppression{}
	for _, plane := range s.expressionReadPlanesLocked() {
		if plane.encrypted && !visible[plane.libraryID] {
			continue
		}
		suppressions, err := planeUnmatchedSuppressions(ctx, plane, recordID, visible, filter.AllLibraries)
		if err != nil {
			return nil, err
		}
		out = append(out, suppressions...)
	}
	slices.SortStableFunc(out, func(a, b UnmatchedSuppression) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Scope, b.Scope); c != 0 {
			return c
		}
		return cmp.Compare(a.Key, b.Key)
	})
	return out, nil
}

func planeUnmatchedSuppressions(ctx context.Context, plane catalogPlane, recordID string, visible map[LibraryID]bool, allLibraries bool) ([]UnmatchedSuppression, error) {
	// Require an owning record on the same visible plane. A legacy recordless
	// row still participates in file matching on its plane.
	// #nosec G202 -- unmatchedPlaneFilterSQL returns one of two closed literals.
	query := `
		SELECT s.scope, s.scope_key, s.record_id, s.source_handle, s.actor_profile_id, s.created_at_ms, r.library_id
		FROM unmatched_suppression AS s
		JOIN unmatched_record AS r ON r.id = s.record_id
		WHERE ` + unmatchedPlaneFilterSQL(plane)
	args := []any{}
	if recordID != "" {
		query += " AND s.record_id = ?"
		args = append(args, recordID)
	}
	query += " ORDER BY created_at_ms DESC, scope, scope_key"
	rows, err := plane.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UnmatchedSuppression
	for rows.Next() {
		var (
			suppression UnmatchedSuppression
			actor       sql.NullString
			createdMS   int64
			libraryID   sql.NullString
		)
		if err := rows.Scan(&suppression.Scope, &suppression.Key, &suppression.RecordID,
			&suppression.SourceHandle, &actor, &createdMS, &libraryID); err != nil {
			return nil, err
		}
		if libraryID.Valid {
			if !visible[LibraryID(libraryID.String)] {
				continue
			}
		} else if !allLibraries {
			continue
		}
		suppression.ActorProfileID = ProfileID(actor.String)
		suppression.CreatedAt = millisToTime(createdMS)
		out = append(out, suppression)
	}
	return out, rows.Err()
}
