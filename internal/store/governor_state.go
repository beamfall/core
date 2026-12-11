package store

import (
	"context"
	"strings"
	"time"
)

// GovernorKindState is one background job kind's resource-governor slot state
// as last saved (CORE-4184): the slots it held, since when it waited (zero
// when it was not waiting) and how often it yielded.
type GovernorKindState struct {
	Kind         string
	Holding      int
	WaitingSince time.Time
	Yields       int64
}

// GovernorKindStates returns every saved kind's state, ordered by kind.
func (s *Store) GovernorKindStates(ctx context.Context) ([]GovernorKindState, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT kind, holding, waiting_since_ms, yields FROM governor_kind_state ORDER BY kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var states []GovernorKindState
	for rows.Next() {
		var st GovernorKindState
		var waitingMs int64
		if err := rows.Scan(&st.Kind, &st.Holding, &waitingMs, &st.Yields); err != nil {
			return nil, err
		}
		st.WaitingSince = millisToTime(waitingMs)
		states = append(states, st)
	}
	return states, rows.Err()
}

// ReplaceGovernorKindStates replaces every saved kind state with states in
// one transaction, so a reader never sees half of a save. Invalid rows are
// refused and nothing is written.
func (s *Store) ReplaceGovernorKindStates(ctx context.Context, states []GovernorKindState, now time.Time) error {
	for _, st := range states {
		if strings.TrimSpace(st.Kind) == "" || st.Holding < 0 || st.Yields < 0 ||
			(!st.WaitingSince.IsZero() && st.WaitingSince.UnixMilli() <= 0) {
			return ValidationError("invalid governor kind state")
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM governor_kind_state`); err != nil {
		return err
	}
	for _, st := range states {
		var waitingMs int64
		if !st.WaitingSince.IsZero() {
			waitingMs = st.WaitingSince.UnixMilli()
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO governor_kind_state (kind, holding, waiting_since_ms, yields, updated_at_ms)
			VALUES (?, ?, ?, ?, ?)`,
			st.Kind, st.Holding, waitingMs, st.Yields, now.UnixMilli()); err != nil {
			return err
		}
	}
	return tx.Commit()
}
