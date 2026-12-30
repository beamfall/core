package store

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"
)

func overrideInt(v int) *int           { return &v }
func overrideFloat(v float64) *float64 { return &v }
func overrideBool(v bool) *bool        { return &v }

// TestPlayerSpecOverrideMigrationKeepsTheLegacySkipInterval covers CORE-3876
// criterion (c): a skip interval the user set before ADR-0246 survives as the
// video-stage override, clamped to the host bounds; unset or unparseable
// values stay "follow the media".
func TestPlayerSpecOverrideMigrationKeepsTheLegacySkipInterval(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "catalog.db")
	db, err := openSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	backupDir := filepath.Join(t.TempDir(), "backups")
	before := migrationsBefore(t, catalogMigrations, "migrate/catalog", "0164")
	if err := migrate(ctx, slog.Default(), db, dbPath, "catalog", before, "migrate/catalog", backupDir); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO profile(id, name, kind) VALUES
		  ('p-thirty', 'Thirty', 'adult'), ('p-big', 'Big', 'adult'), ('p-word', 'Word', 'adult'),
		  ('p-none', 'None', 'adult'), ('p-zero', 'Zero', 'adult');
		INSERT INTO profile_client_prefs(profile_id, key, value, updated_at_ms) VALUES
		  ('p-thirty', 'playback.skip-interval', ' 30 ', 7),
		  ('p-big', 'playback.skip-interval', '900', 7),
		  ('p-word', 'playback.skip-interval', 'default', 7),
		  ('p-zero', 'playback.skip-interval', '0', 7),
		  ('p-none', 'playback.skip-interval.show.abc', '45', 7);`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, slog.Default(), db, dbPath, "catalog", catalogMigrations, "migrate/catalog", backupDir); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, `
		SELECT profile_id, plugin_id, spec_id, skip_back, skip_forward, updated_at_ms
		FROM profile_player_spec_override ORDER BY profile_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string][2]int{}
	for rows.Next() {
		var profile, pluginID, specID string
		var back, forward int
		var updated int64
		if err := rows.Scan(&profile, &pluginID, &specID, &back, &forward, &updated); err != nil {
			t.Fatal(err)
		}
		if pluginID != "" || specID != PlayerSpecVideoStageSpecID || updated != 7 {
			t.Fatalf("row for %s = (%q, %q, %d), want the video-stage row keeping its timestamp", profile, pluginID, specID, updated)
		}
		got[profile] = [2]int{back, forward}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := map[string][2]int{"p-thirty": {30, 30}, "p-big": {300, 300}}
	if len(got) != len(want) || got["p-thirty"] != want["p-thirty"] || got["p-big"] != want["p-big"] {
		t.Fatalf("migrated overrides = %v, want %v", got, want)
	}
}

func TestPlayerSpecOverrideRoundTripAndReset(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.UnixMilli(1_700_000_000_000).UTC()
	podcast := PlayerSpecOverride{
		ProfileID: "profile-default", PluginID: "spoken", SpecID: "listen",
		SkipBack: overrideInt(10), SkipForward: overrideInt(45), SpeedDefault: overrideFloat(1.25),
		AutoplayNext: overrideBool(false), AutoSkipIntro: overrideBool(true),
	}
	if err := st.SetPlayerSpecOverride(ctx, podcast, now); err != nil {
		t.Fatal(err)
	}
	film := PlayerSpecOverride{ProfileID: "profile-default", SpecID: "video", SkipForward: overrideInt(30)}
	if err := st.SetPlayerSpecOverride(ctx, film, now); err != nil {
		t.Fatal(err)
	}
	got, err := st.PlayerSpecOverrides(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].SpecID != "video" || got[0].SkipBack != nil || *got[0].SkipForward != 30 {
		t.Fatalf("overrides = %+v, want the film row first with only forward set", got)
	}
	p := got[1]
	if p.PluginID != "spoken" || *p.SkipBack != 10 || *p.SkipForward != 45 || *p.SpeedDefault != 1.25 ||
		*p.AutoplayNext || !*p.AutoSkipIntro || !p.UpdatedAt.Equal(now) {
		t.Fatalf("podcast override = %+v", p)
	}
	if other, err := st.PlayerSpecOverrides(ctx, "profile-managed"); err != nil || len(other) != 0 {
		t.Fatalf("another Profile's overrides = %+v, %v; want none", other, err)
	}
	if err := st.SetPlayerSpecOverride(ctx, PlayerSpecOverride{ProfileID: "profile-default", PluginID: "spoken", SpecID: "listen"}, now); err != nil {
		t.Fatal(err)
	}
	if got, err := st.PlayerSpecOverrides(ctx, "profile-default"); err != nil || len(got) != 1 || got[0].SpecID != "video" {
		t.Fatalf("after reset = %+v, %v; want only the film row", got, err)
	}
}

func TestPlayerSpecOverrideRejectsOutOfBoundsAndUnknownTargets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.Now()
	for name, o := range map[string]PlayerSpecOverride{
		"skip below":      {ProfileID: "profile-default", SpecID: "video", SkipBack: overrideInt(4)},
		"skip above":      {ProfileID: "profile-default", SpecID: "video", SkipForward: overrideInt(301)},
		"speed above":     {ProfileID: "profile-default", SpecID: "video", SpeedDefault: overrideFloat(2)},
		"unknown preset":  {ProfileID: "profile-default", SpecID: "films", SkipBack: overrideInt(10)},
		"bad spec id":     {ProfileID: "profile-default", PluginID: "spoken", SpecID: "Listen", SkipBack: overrideInt(10)},
		"bad plugin id":   {ProfileID: "profile-default", PluginID: "-x", SpecID: "listen", SkipBack: overrideInt(10)},
		"stage speed":     {ProfileID: "profile-default", SpecID: PlayerSpecVideoStageSpecID, SpeedDefault: overrideFloat(1)},
		"stage asymmetry": {ProfileID: "profile-default", SpecID: PlayerSpecVideoStageSpecID, SkipBack: overrideInt(10), SkipForward: overrideInt(30)},
		"unknown profile": {ProfileID: "profile-nobody", SpecID: "video", SkipBack: overrideInt(10)},
	} {
		var validation ValidationError
		if err := st.SetPlayerSpecOverride(ctx, o, now); !errors.As(err, &validation) {
			t.Errorf("%s: err = %v, want a validation error", name, err)
		}
	}
}

func TestLibraryPlaybackOverrideRoundTripResetAndCascade(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	library, err := st.CreateLibrary(ctx, "Spoken", false, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	now := time.UnixMilli(1_700_000_000_000).UTC()
	if _, ok, err := st.LibraryPlaybackOverride(ctx, library.ID); err != nil || ok {
		t.Fatalf("fresh Library override ok=%v err=%v, want none", ok, err)
	}
	set := LibraryPlaybackOverride{LibraryID: library.ID, PinPreset: "audio-long-form", SkipBack: overrideInt(20), AutoplayNext: overrideBool(false)}
	if err := st.SetLibraryPlaybackOverride(ctx, set, now); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.LibraryPlaybackOverride(ctx, library.ID)
	if err != nil || !ok || got.PinPreset != "audio-long-form" || got.PinSpecID != "" || *got.SkipBack != 20 ||
		got.SkipForward != nil || got.SpeedDefault != nil || *got.AutoplayNext || !got.UpdatedAt.Equal(now) {
		t.Fatalf("override = %+v ok=%v err=%v", got, ok, err)
	}
	for name, o := range map[string]LibraryPlaybackOverride{
		"both pins":      {LibraryID: library.ID, PinPreset: "video", PinSpecID: "listen"},
		"unknown preset": {LibraryID: library.ID, PinPreset: "films"},
		"bad spec":       {LibraryID: library.ID, PinSpecID: "Listen"},
		"speed below":    {LibraryID: library.ID, SpeedDefault: overrideFloat(0.5)},
		"no library":     {LibraryID: "library-nobody", SkipBack: overrideInt(10)},
	} {
		var validation ValidationError
		if err := st.SetLibraryPlaybackOverride(ctx, o, now); !errors.As(err, &validation) {
			t.Errorf("%s: err = %v, want a validation error", name, err)
		}
	}
	if err := st.SetLibraryPlaybackOverride(ctx, LibraryPlaybackOverride{LibraryID: library.ID}, now); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.LibraryPlaybackOverride(ctx, library.ID); err != nil || ok {
		t.Fatalf("after reset ok=%v err=%v, want none", ok, err)
	}
	if err := st.SetLibraryPlaybackOverride(ctx, set, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `DELETE FROM library WHERE id = ?`, library.ID); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM library_playback_override`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("overrides left after the Library was deleted = %d, %v; want 0", left, err)
	}
}

// TestLegacySkipIntervalWriteMirrorsIntoTheVideoStageOverride keeps the
// pre-ADR-0246 setting working after migration 0164: clients still write
// playback.skip-interval until they switch to the override, and playback reads
// only the override, so each write must reach it with the migration's rule.
func TestLegacySkipIntervalWriteMirrorsIntoTheVideoStageOverride(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.UnixMilli(1_700_000_000_000).UTC()
	videoStage := func() *PlayerSpecOverride {
		t.Helper()
		rows, err := st.PlayerSpecOverrides(ctx, "profile-default")
		if err != nil {
			t.Fatal(err)
		}
		for i := range rows {
			if rows[i].SpecID == PlayerSpecVideoStageSpecID {
				return &rows[i]
			}
		}
		return nil
	}
	for _, tc := range []struct {
		value string
		want  int // 0: no override
	}{
		{" 30 ", 30}, {"2", 5}, {"900", 300}, {"99999999999999999999999", 300},
		{"default", 0}, {"15", 15}, {"0", 0}, {"20", 20}, {"", 0},
	} {
		if err := st.SetClientPref(ctx, "profile-default", LegacySkipIntervalPrefKey, tc.value, now); err != nil {
			t.Fatalf("set %q: %v", tc.value, err)
		}
		got := videoStage()
		switch {
		case tc.want == 0 && got != nil:
			t.Fatalf("after %q: override %+v, want none", tc.value, *got)
		case tc.want != 0 && (got == nil || *got.SkipBack != tc.want || *got.SkipForward != tc.want):
			t.Fatalf("after %q: override %+v, want %d both ways", tc.value, got, tc.want)
		}
	}
	if err := st.SetClientPref(ctx, "profile-default", "playback.skip-interval.show.abc", "45", now); err != nil {
		t.Fatal(err)
	}
	if got := videoStage(); got != nil {
		t.Fatalf("a per-show key wrote the video-stage override: %+v", *got)
	}
}
