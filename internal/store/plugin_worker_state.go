package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
)

const (
	// MaxPluginWorkerStateValueBytes caps one persisted plugin state value.
	MaxPluginWorkerStateValueBytes = 64 << 10
	// MaxPluginWorkerStateKeys caps total durable state entries per plugin.
	MaxPluginWorkerStateKeys = 1000
	// MaxPluginWorkerStateListLimit caps one ListPluginWorkerState scan.
	MaxPluginWorkerStateListLimit = 200
)

var pluginWorkerStateKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)

// PluginWorkerStateEntry represents one generic JSON state record persisted on
// behalf of an Integration Worker under its isolated plugin namespace.
type PluginWorkerStateEntry struct {
	Key       string
	Value     []byte
	UpdatedAt time.Time
}

func validatePluginWorkerStateKey(pluginID, key string) (string, string, error) {
	pid := CanonicalPluginID(strings.TrimSpace(pluginID))
	k := strings.TrimSpace(key)
	if !pluginConfigKeyPartPattern.MatchString(pid) {
		return "", "", ValidationError("pluginID must be a lowercase slug")
	}
	if !pluginWorkerStateKeyPattern.MatchString(k) || strings.Contains(k, "..") {
		return "", "", ValidationError("invalid plugin state key")
	}
	return pid, k, nil
}

// GetPluginWorkerState reads one plugin-scoped JSON state entry.
func (s *Store) GetPluginWorkerState(ctx context.Context, pluginID, key string) (PluginWorkerStateEntry, bool, error) {
	pid, k, err := validatePluginWorkerStateKey(pluginID, key)
	if err != nil {
		return PluginWorkerStateEntry{}, false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return PluginWorkerStateEntry{}, false, err
	}
	row := s.catalogR.QueryRowContext(ctx, `
		SELECT value_json, updated_at_ms
		FROM plugin_worker_state
		WHERE plugin_id = ? AND state_key = ?`, pid, k)
	var raw []byte
	var updatedMs int64
	if err := row.Scan(&raw, &updatedMs); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return PluginWorkerStateEntry{}, false, nil
		}
		return PluginWorkerStateEntry{}, false, err
	}
	return PluginWorkerStateEntry{
		Key:       k,
		Value:     raw,
		UpdatedAt: millisToTime(updatedMs),
	}, true, nil
}

// PutPluginWorkerState writes or replaces one plugin-scoped JSON state entry.
func (s *Store) PutPluginWorkerState(ctx context.Context, pluginID, key string, value []byte, now time.Time) error {
	pid, k, err := validatePluginWorkerStateKey(pluginID, key)
	if err != nil {
		return err
	}
	if len(value) == 0 || len(value) > MaxPluginWorkerStateValueBytes {
		return ValidationError("plugin state value exceeds size limits")
	}
	if !json.Valid(value) {
		return ValidationError("plugin state value must be valid JSON")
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
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM plugin_worker_state WHERE plugin_id = ? AND state_key = ?`, pid, k).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		var total int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM plugin_worker_state WHERE plugin_id = ?`, pid).Scan(&total); err != nil {
			return err
		}
		if total >= MaxPluginWorkerStateKeys {
			return ValidationError("plugin state key quota exceeded")
		}
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO plugin_worker_state(plugin_id, state_key, value_json, updated_at_ms)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(plugin_id, state_key) DO UPDATE SET
			value_json = excluded.value_json,
			updated_at_ms = excluded.updated_at_ms`,
		pid, k, value, timeToMillis(now)); err != nil {
		return err
	}
	return tx.Commit()
}

// DeletePluginWorkerState deletes one plugin-scoped state entry idempotently.
func (s *Store) DeletePluginWorkerState(ctx context.Context, pluginID, key string) error {
	pid, k, err := validatePluginWorkerStateKey(pluginID, key)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	_, err = s.catalogW.ExecContext(ctx, `
		DELETE FROM plugin_worker_state WHERE plugin_id = ? AND state_key = ?`, pid, k)
	return err
}

// ListPluginWorkerState lists plugin-scoped state entries ordered newest first.
func (s *Store) ListPluginWorkerState(ctx context.Context, pluginID, prefix string, limit int) ([]PluginWorkerStateEntry, error) {
	pid := CanonicalPluginID(strings.TrimSpace(pluginID))
	if !pluginConfigKeyPartPattern.MatchString(pid) {
		return nil, ValidationError("pluginID must be a lowercase slug")
	}
	trimmedPrefix := strings.TrimSpace(prefix)
	if trimmedPrefix != "" && (!pluginWorkerStateKeyPattern.MatchString(trimmedPrefix) || strings.Contains(trimmedPrefix, "..")) {
		return nil, ValidationError("invalid plugin state prefix")
	}
	if limit <= 0 {
		limit = 50
	} else if limit > MaxPluginWorkerStateListLimit {
		limit = MaxPluginWorkerStateListLimit
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}

	var (
		rows *sql.Rows
		err  error
	)
	if trimmedPrefix == "" {
		rows, err = s.catalogR.QueryContext(ctx, `
			SELECT state_key, value_json, updated_at_ms
			FROM plugin_worker_state
			WHERE plugin_id = ?
			ORDER BY updated_at_ms DESC, state_key
			LIMIT ?`, pid, limit)
	} else {
		likePattern := escapeLikeLiteral(trimmedPrefix) + "%"
		rows, err = s.catalogR.QueryContext(ctx, `
			SELECT state_key, value_json, updated_at_ms
			FROM plugin_worker_state
			WHERE plugin_id = ? AND state_key LIKE ? ESCAPE '\'
			ORDER BY updated_at_ms DESC, state_key
			LIMIT ?`, pid, likePattern, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]PluginWorkerStateEntry, 0)
	for rows.Next() {
		var entry PluginWorkerStateEntry
		var updatedMs int64
		if err := rows.Scan(&entry.Key, &entry.Value, &updatedMs); err != nil {
			return nil, err
		}
		entry.UpdatedAt = millisToTime(updatedMs)
		out = append(out, entry)
	}
	return out, rows.Err()
}
