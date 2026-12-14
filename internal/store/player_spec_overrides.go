package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"regexp"
	"slices"
	"time"
)

// PlayerSpecVideoStageSpecID is the reserved spec id of the Profile override
// that carries a pre-ADR-0246 Profile skip interval: a fixed skip for every
// video-stage spec, beaten by an explicit per-spec skip (ADR-0246 §4.2 step 3,
// migration 0164). It can never collide with a declared kebab-case spec id.
const PlayerSpecVideoStageSpecID = "stage:video"

// PlayerSpecOverride is one Profile's overrides for one (plugin, spec)
// (ADR-0246 §4.2 step 3). PluginID is empty for a host preset, whose SpecID is
// the preset name. A nil field follows the media.
type PlayerSpecOverride struct {
	ProfileID     ProfileID
	PluginID      string
	SpecID        string
	SkipBack      *int
	SkipForward   *int
	SpeedDefault  *float64
	AutoplayNext  *bool
	AutoSkipIntro *bool
	UpdatedAt     time.Time
}

// LibraryPlaybackOverride is Manage > Library > Playback (ADR-0246 §4.2 step
// 2): at most one of PinPreset and PinSpecID, plus Library-level skips,
// starting speed and play next. A nil or empty field follows the player.
type LibraryPlaybackOverride struct {
	LibraryID    LibraryID
	PinPreset    string
	PinSpecID    string
	SkipBack     *int
	SkipForward  *int
	SpeedDefault *float64
	AutoplayNext *bool
	UpdatedAt    time.Time
}

// Host bounds (ADR-0246 §3.3) and preset names (§5) an override must respect.
// The store cannot import internal/playerspec (its tests import the store);
// playerspec's contract tests pin these to its own values.
const (
	PlayerSpecMinSkipSeconds  = 5
	PlayerSpecMaxSkipSeconds  = 300
	PlayerSpecMinSpeedDefault = 0.75
	PlayerSpecMaxSpeedDefault = 1.5
)

// PlayerSpecPresets are the host presets a Library may pin and a Profile may
// override.
var PlayerSpecPresets = []string{"video", "audio-track", "audio-long-form", "live"}

// Spec ids are kebab-case (ADR-0246 §3.1); plugin ids are the plugin slug.
var (
	playerSpecIDPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	pluginIDPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
)

const (
	maxPlayerSpecIDLen = 128
	maxPluginIDLen     = 128
)

func (o PlayerSpecOverride) empty() bool {
	return o.SkipBack == nil && o.SkipForward == nil && o.SpeedDefault == nil && o.AutoplayNext == nil && o.AutoSkipIntro == nil
}

func (o LibraryPlaybackOverride) empty() bool {
	return o.PinPreset == "" && o.PinSpecID == "" && o.SkipBack == nil && o.SkipForward == nil &&
		o.SpeedDefault == nil && o.AutoplayNext == nil
}

func validPlayerSpecID(id string) bool {
	return len(id) <= maxPlayerSpecIDLen && playerSpecIDPattern.MatchString(id)
}

func validateOverrideBounds(back, forward *int, speed *float64) error {
	for _, skip := range []*int{back, forward} {
		if skip != nil && (*skip < PlayerSpecMinSkipSeconds || *skip > PlayerSpecMaxSkipSeconds) {
			return ValidationError("skip must be between 5 and 300 seconds")
		}
	}
	if speed != nil && (math.IsNaN(*speed) || *speed < PlayerSpecMinSpeedDefault || *speed > PlayerSpecMaxSpeedDefault) {
		return ValidationError("default speed must be between 0.75 and 1.5")
	}
	return nil
}

func validatePlayerSpecOverride(o PlayerSpecOverride) error {
	if o.ProfileID == "" {
		return ValidationError("profile ID is required")
	}
	switch {
	case o.SpecID == PlayerSpecVideoStageSpecID:
		if o.PluginID != "" || o.SpeedDefault != nil || o.AutoplayNext != nil || o.AutoSkipIntro != nil {
			return ValidationError("the video-stage override carries only a skip interval")
		}
		if (o.SkipBack == nil) != (o.SkipForward == nil) || (o.SkipBack != nil && *o.SkipBack != *o.SkipForward) {
			return ValidationError("the video-stage skip interval is the same in both directions")
		}
	case o.PluginID == "":
		if !slices.Contains(PlayerSpecPresets, o.SpecID) {
			return ValidationError("unknown player preset")
		}
	default:
		if len(o.PluginID) > maxPluginIDLen || !pluginIDPattern.MatchString(o.PluginID) {
			return ValidationError("invalid plugin ID")
		}
		if !validPlayerSpecID(o.SpecID) {
			return ValidationError("invalid player spec ID")
		}
	}
	return validateOverrideBounds(o.SkipBack, o.SkipForward, o.SpeedDefault)
}

func validateLibraryPlaybackOverride(o LibraryPlaybackOverride) error {
	if o.LibraryID == "" {
		return ValidationError("library ID is required")
	}
	if o.PinPreset != "" && o.PinSpecID != "" {
		return ValidationError("pin either a preset or a player spec, not both")
	}
	if o.PinPreset != "" && !slices.Contains(PlayerSpecPresets, o.PinPreset) {
		return ValidationError("unknown player preset")
	}
	if o.PinSpecID != "" && !validPlayerSpecID(o.PinSpecID) {
		return ValidationError("invalid player spec ID")
	}
	return validateOverrideBounds(o.SkipBack, o.SkipForward, o.SpeedDefault)
}

func nullableIntPtr(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func nullableFloat(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func nullableBool(v *bool) any {
	if v == nil {
		return nil
	}
	return boolToInt(*v)
}

func intPointer(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}

func floatPointer(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	f := v.Float64
	return &f
}

func boolPointer(v sql.NullInt64) *bool {
	if !v.Valid {
		return nil
	}
	b := v.Int64 != 0
	return &b
}

// SetPlayerSpecOverride stores a Profile's overrides for one (plugin, spec).
// An override with every field nil deletes the row: the Profile follows the
// media again (reset). Values outside the §3.3 bounds are refused.
func (s *Store) SetPlayerSpecOverride(ctx context.Context, o PlayerSpecOverride, now time.Time) error {
	o.PluginID = CanonicalPluginID(o.PluginID)
	if err := validatePlayerSpecOverride(o); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if o.empty() {
		_, err := s.catalogW.ExecContext(ctx, `
			DELETE FROM profile_player_spec_override WHERE profile_id = ? AND plugin_id = ? AND spec_id = ?
		`, o.ProfileID, o.PluginID, o.SpecID)
		return err
	}
	if exists, err := s.profileExistsSQL(ctx, o.ProfileID); err != nil {
		return err
	} else if !exists {
		return ValidationError("unknown profile")
	}
	_, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO profile_player_spec_override(
			profile_id, plugin_id, spec_id, skip_back, skip_forward, speed_default,
			autoplay_next, auto_skip_intro, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(profile_id, plugin_id, spec_id) DO UPDATE SET
			skip_back = excluded.skip_back,
			skip_forward = excluded.skip_forward,
			speed_default = excluded.speed_default,
			autoplay_next = excluded.autoplay_next,
			auto_skip_intro = excluded.auto_skip_intro,
			updated_at_ms = excluded.updated_at_ms
	`, o.ProfileID, o.PluginID, o.SpecID, nullableIntPtr(o.SkipBack), nullableIntPtr(o.SkipForward),
		nullableFloat(o.SpeedDefault), nullableBool(o.AutoplayNext), nullableBool(o.AutoSkipIntro),
		now.UTC().UnixMilli())
	return err
}

// PlayerSpecOverrides returns every override the Profile stored, ordered by
// (plugin, spec), including the video-stage skip interval row.
func (s *Store) PlayerSpecOverrides(ctx context.Context, profileID ProfileID) ([]PlayerSpecOverride, error) {
	if profileID == "" {
		return nil, ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT plugin_id, spec_id, skip_back, skip_forward, speed_default,
		       autoplay_next, auto_skip_intro, updated_at_ms
		FROM profile_player_spec_override
		WHERE profile_id = ?
		ORDER BY plugin_id, spec_id
	`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PlayerSpecOverride{}
	for rows.Next() {
		o := PlayerSpecOverride{ProfileID: profileID}
		var back, forward, autoplay, autoSkip sql.NullInt64
		var speed sql.NullFloat64
		var updatedMS int64
		if err := rows.Scan(&o.PluginID, &o.SpecID, &back, &forward, &speed, &autoplay, &autoSkip, &updatedMS); err != nil {
			return nil, err
		}
		o.PluginID = CanonicalPluginID(o.PluginID)
		o.SkipBack, o.SkipForward = intPointer(back), intPointer(forward)
		o.SpeedDefault = floatPointer(speed)
		o.AutoplayNext, o.AutoSkipIntro = boolPointer(autoplay), boolPointer(autoSkip)
		o.UpdatedAt = time.UnixMilli(updatedMS).UTC()
		out = append(out, o)
	}
	return out, rows.Err()
}

// SetLibraryPlaybackOverride stores Manage > Library > Playback. An override
// with nothing set deletes the row: the Library follows its plugin again.
// Whether a pinned spec id exists in the plugin is decided at resolution,
// which falls back and reports a diagnostic when it does not.
func (s *Store) SetLibraryPlaybackOverride(ctx context.Context, o LibraryPlaybackOverride, now time.Time) error {
	if err := validateLibraryPlaybackOverride(o); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if o.empty() {
		_, err := s.catalogW.ExecContext(ctx, `DELETE FROM library_playback_override WHERE library_id = ?`, o.LibraryID)
		return err
	}
	if err := libraryExists(ctx, s.catalogW, o.LibraryID); err != nil {
		return err
	}
	_, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO library_playback_override(
			library_id, pin_preset, pin_spec_id, skip_back, skip_forward, speed_default,
			autoplay_next, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(library_id) DO UPDATE SET
			pin_preset = excluded.pin_preset,
			pin_spec_id = excluded.pin_spec_id,
			skip_back = excluded.skip_back,
			skip_forward = excluded.skip_forward,
			speed_default = excluded.speed_default,
			autoplay_next = excluded.autoplay_next,
			updated_at_ms = excluded.updated_at_ms
	`, o.LibraryID, nullableString(o.PinPreset), nullableString(o.PinSpecID), nullableIntPtr(o.SkipBack),
		nullableIntPtr(o.SkipForward), nullableFloat(o.SpeedDefault), nullableBool(o.AutoplayNext),
		now.UTC().UnixMilli())
	return err
}

// LibraryPlaybackOverride returns the Library's playback override; ok is false
// when it has none.
func (s *Store) LibraryPlaybackOverride(ctx context.Context, id LibraryID) (LibraryPlaybackOverride, bool, error) {
	if id == "" {
		return LibraryPlaybackOverride{}, false, ValidationError("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LibraryPlaybackOverride{}, false, err
	}
	o := LibraryPlaybackOverride{LibraryID: id}
	var preset, specID sql.NullString
	var back, forward, autoplay sql.NullInt64
	var speed sql.NullFloat64
	var updatedMS int64
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT pin_preset, pin_spec_id, skip_back, skip_forward, speed_default, autoplay_next, updated_at_ms
		FROM library_playback_override
		WHERE library_id = ?
	`, id).Scan(&preset, &specID, &back, &forward, &speed, &autoplay, &updatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return LibraryPlaybackOverride{}, false, nil
	}
	if err != nil {
		return LibraryPlaybackOverride{}, false, err
	}
	o.PinPreset, o.PinSpecID = preset.String, specID.String
	o.SkipBack, o.SkipForward = intPointer(back), intPointer(forward)
	o.SpeedDefault = floatPointer(speed)
	o.AutoplayNext = boolPointer(autoplay)
	o.UpdatedAt = time.UnixMilli(updatedMS).UTC()
	return o, true, nil
}
