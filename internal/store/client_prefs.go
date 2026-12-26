package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"strconv"
	"strings"
	"time"
)

// ClientPref is one per-Profile client display preference (pre-freeze ask,
// competitor-gap A23): a client-namespaced key with an opaque value the
// server stores but never interprets. By convention values carry no content
// references, so reveal rules do not apply to these reads.
type ClientPref struct {
	Key       string
	Value     string
	UpdatedAt time.Time
}

const (
	maxClientPrefKeyLen   = 200
	maxClientPrefValueLen = 4096
)

// SetClientPref upserts one preference for the Profile. Keys must be
// client-namespaced ("web.subtitle-style"); an empty value deletes the
// preference so clients can reset to their own defaults.
func (s *Store) SetClientPref(ctx context.Context, profileID ProfileID, key, value string, now time.Time) error {
	key = strings.TrimSpace(key)
	if profileID == "" {
		return ValidationError("profile ID is required")
	}
	if key == "" {
		return ValidationError("preference key is required")
	}
	if len(key) > maxClientPrefKeyLen {
		return ValidationError("preference key is too long")
	}
	namespace, _, found := strings.Cut(key, ".")
	if !found || namespace == "" {
		return ValidationError("preference key must be namespaced (\"<client>.<name>\")")
	}
	if len(value) > maxClientPrefValueLen {
		return ValidationError("preference value is too long")
	}
	if key == ProfileAvatarPrefKey {
		if err := validateProfileAvatar(value); err != nil {
			return err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if exists, err := s.profileExistsSQL(ctx, profileID); err != nil {
		return err
	} else if !exists {
		return ValidationError("unknown profile")
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if key == ThemeSelectedPrefKey && value != "" {
		if err := validateThemeSelection(ctx, tx, profileID, value); err != nil {
			return err
		}
	}
	if err := writeClientPref(ctx, tx, profileID, key, value, now); err != nil {
		return err
	}
	if key == LegacySkipIntervalPrefKey {
		if err := mirrorLegacySkipInterval(ctx, tx, profileID, value, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func writeClientPref(ctx context.Context, tx *sql.Tx, profileID ProfileID, key, value string, now time.Time) error {
	var err error
	if value == "" {
		_, err = tx.ExecContext(ctx, `
			DELETE FROM profile_client_prefs WHERE profile_id = ? AND key = ?
		`, profileID, key)
	} else {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO profile_client_prefs(profile_id, key, value, updated_at_ms)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(profile_id, key) DO UPDATE SET
				value = excluded.value,
				updated_at_ms = excluded.updated_at_ms
		`, profileID, key, value, now.UTC().UnixMilli())
	}
	return err
}

// SaveCircleBindings compares the entire binding namespace to prevent two
// clients creating different groups with the same name. Other preferences
// never participate in the comparison or the write.
func (s *Store) SaveCircleBindings(ctx context.Context, profileID ProfileID, expected, changes map[string]string, now time.Time) error {
	const prefix = "circles.library.v1."
	const marker = prefix + "initialized"
	if profileID == "" || expected == nil || changes == nil {
		return ValidationError("invalid library binding update")
	}
	for key, value := range changes {
		if !strings.HasPrefix(key, prefix) || len(key) == len(prefix) || key == marker || len(key) > maxClientPrefKeyLen || strings.TrimSpace(key) != key || len(value) > maxClientPrefValueLen {
			return ValidationError("invalid library binding preference")
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if exists, err := s.profileExistsSQL(ctx, profileID); err != nil {
		return err
	} else if !exists {
		return ValidationError("unknown profile")
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "SELECT key, value FROM profile_client_prefs WHERE profile_id = ? AND key GLOB ?", profileID, prefix+"*")
	if err != nil {
		return err
	}
	defer rows.Close()
	current := make(map[string]string)
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return err
		}
		current[key] = value
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !maps.Equal(current, expected) {
		return ValidationError("circle_bindings_changed")
	}
	for key, value := range changes {
		if err := writeClientPref(ctx, tx, profileID, key, value, now); err != nil {
			return err
		}
	}
	// Explicit edits, including removing the last group, end legacy migration.
	if err := writeClientPref(ctx, tx, profileID, marker, "1", now); err != nil {
		return err
	}
	return tx.Commit()
}

// LegacySkipIntervalPrefKey is the pre-ADR-0246 Profile skip interval. Until
// every client writes the video-stage Player Spec override instead, a write of
// this preference is mirrored into that override, which is what playback reads.
const LegacySkipIntervalPrefKey = "playback.skip-interval"

// mirrorLegacySkipInterval applies migration 0164's rule to one write: a
// positive whole number of seconds, clamped to the §3.3 5-300 s bounds, sets
// the video-stage override; anything else ("default", blank) clears it.
func mirrorLegacySkipInterval(ctx context.Context, tx *sql.Tx, profileID ProfileID, value string, now time.Time) error {
	seconds, ok := legacySkipIntervalSeconds(value)
	if !ok {
		_, err := tx.ExecContext(ctx, `
			DELETE FROM profile_player_spec_override WHERE profile_id = ? AND plugin_id = '' AND spec_id = ?
		`, profileID, PlayerSpecVideoStageSpecID)
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO profile_player_spec_override(
			profile_id, plugin_id, spec_id, skip_back, skip_forward, updated_at_ms)
		VALUES (?, '', ?, ?, ?, ?)
		ON CONFLICT(profile_id, plugin_id, spec_id) DO UPDATE SET
			skip_back = excluded.skip_back,
			skip_forward = excluded.skip_forward,
			updated_at_ms = excluded.updated_at_ms
	`, profileID, PlayerSpecVideoStageSpecID, seconds, seconds, now.UTC().UnixMilli())
	return err
}

func legacySkipIntervalSeconds(value string) (int, bool) {
	value = strings.Trim(value, " ") // SQLite TRIM, as migration 0164 parses it
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		n = 300 // all digits but past int: the migration's CAST saturates, then clamps
	}
	if n <= 0 {
		return 0, false
	}
	return min(max(n, 5), 300), true
}

// ProfileLanguagePrefKey is the client preference naming the Profile's chosen
// interface language as a BCP 47 tag (CORE-2124). Core passes it first to
// l10n.Negotiate; a value that names no shipped locale is ignored there.
const ProfileLanguagePrefKey = "profile.language"

// ClientPref returns one stored preference value for the Profile, or "" when
// none is stored.
func (s *Store) ClientPref(ctx context.Context, profileID ProfileID, key string) (string, error) {
	if profileID == "" {
		return "", ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	var value string
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT value FROM profile_client_prefs WHERE profile_id = ? AND key = ?
	`, profileID, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

// ClientPrefs returns every preference stored for the Profile, ordered by key.
func (s *Store) ClientPrefs(ctx context.Context, profileID ProfileID) ([]ClientPref, error) {
	return s.clientPrefs(ctx, profileID, nil)
}

// ClientPrefsForKeys returns only the requested preferences for this Profile.
func (s *Store) ClientPrefsForKeys(ctx context.Context, profileID ProfileID, keys ...string) ([]ClientPref, error) {
	if len(keys) == 0 {
		return []ClientPref{}, nil
	}
	return s.clientPrefs(ctx, profileID, keys)
}

func (s *Store) clientPrefs(ctx context.Context, profileID ProfileID, keys []string) ([]ClientPref, error) {
	if profileID == "" {
		return nil, ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	query := "SELECT key, value, updated_at_ms FROM profile_client_prefs WHERE profile_id = ?"
	args := []any{profileID}
	if len(keys) > 0 {
		query += " AND key IN (" + sqlPlaceholders(len(keys)) + ")"
		for _, key := range keys {
			args = append(args, key)
		}
	}
	rows, err := s.catalogR.QueryContext(ctx, query+" ORDER BY key", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	prefs := []ClientPref{}
	for rows.Next() {
		var pref ClientPref
		var updatedMS int64
		if err := rows.Scan(&pref.Key, &pref.Value, &updatedMS); err != nil {
			return nil, err
		}
		pref.UpdatedAt = time.UnixMilli(updatedMS).UTC()
		prefs = append(prefs, pref)
	}
	return prefs, rows.Err()
}
