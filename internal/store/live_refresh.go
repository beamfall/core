package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

// LiveRefresh is the last guide refresh outcome for a live Library
// (ADR-0244 D3). Failure is a stable code, empty after a success; a failed
// refresh never replaces the last good guide, so LastSuccess still dates the
// guide clients read.
type LiveRefresh struct {
	LastAttempt         time.Time
	LastSuccess         time.Time
	Failure             string
	ConsecutiveFailures int
}

// RecordLiveRefresh records a guide refresh attempt for a Library. An empty
// failure marks a success and clears the failure streak; a non-empty one keeps
// the last success time and extends the streak.
func (s *Store) RecordLiveRefresh(ctx context.Context, libraryID LibraryID, at time.Time, failure string) error {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return err
	}
	if libraryID == "" {
		return ValidationError("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	atMillis := at.UTC().UnixMilli()
	if failure == "" {
		_, err := s.catalogW.ExecContext(ctx, `
			INSERT INTO live_refresh (library_id, attempted_at_ms, succeeded_at_ms, failure, consecutive_failures)
			VALUES (?, ?, ?, '', 0)
			ON CONFLICT(library_id) DO UPDATE SET
				attempted_at_ms = excluded.attempted_at_ms,
				succeeded_at_ms = excluded.succeeded_at_ms,
				failure = '',
				consecutive_failures = 0`, libraryID, atMillis, atMillis)
		return err
	}
	_, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO live_refresh (library_id, attempted_at_ms, failure, consecutive_failures)
		VALUES (?, ?, ?, 1)
		ON CONFLICT(library_id) DO UPDATE SET
			attempted_at_ms = excluded.attempted_at_ms,
			failure = excluded.failure,
			consecutive_failures = live_refresh.consecutive_failures + 1`, libraryID, atMillis, failure)
	return err
}

// LiveRefreshStatus returns a Library's last guide refresh outcome, or false
// when no refresh has run for it.
func (s *Store) LiveRefreshStatus(ctx context.Context, libraryID LibraryID) (LiveRefresh, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LiveRefresh{}, false, err
	}
	refreshes, err := s.liveRefreshesLocked(ctx, libraryID)
	if err != nil {
		return LiveRefresh{}, false, err
	}
	refresh, ok := refreshes[libraryID]
	return refresh, ok, nil
}

// liveRefreshesLocked reads refresh outcomes, for one Library or, with an
// empty id, for all of them.
func (s *Store) liveRefreshesLocked(ctx context.Context, libraryID LibraryID) (map[LibraryID]LiveRefresh, error) {
	query := "SELECT library_id, attempted_at_ms, succeeded_at_ms, failure, consecutive_failures FROM live_refresh"
	var args []any
	if libraryID != "" {
		query += " WHERE library_id = ?"
		args = append(args, libraryID)
	}
	rows, err := s.catalogR.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[LibraryID]LiveRefresh{}
	for rows.Next() {
		var (
			id        string
			attempted int64
			succeeded sql.NullInt64
			refresh   LiveRefresh
		)
		if err := rows.Scan(&id, &attempted, &succeeded, &refresh.Failure, &refresh.ConsecutiveFailures); err != nil {
			return nil, err
		}
		refresh.LastAttempt = time.UnixMilli(attempted).UTC()
		if succeeded.Valid {
			refresh.LastSuccess = time.UnixMilli(succeeded.Int64).UTC()
		}
		out[LibraryID(id)] = refresh
	}
	return out, rows.Err()
}
