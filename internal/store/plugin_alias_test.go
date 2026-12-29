package store

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func TestLegacyFamilyArchiveAliasWriteAndRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := migratedDataDir(t)
	st, err := OpenOwner(ctx, dataDir, Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatalf("OpenOwner: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var markerSet bool
	if err := st.catalogR.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM server_config WHERE key = ?)`, archivePluginRenameMarker).Scan(&markerSet); err != nil {
		t.Fatal(err)
	}
	if markerSet {
		t.Fatalf("unexpected %s marker in fresh store with no legacy rows", archivePluginRenameMarker)
	}

	lib, err := st.CreateLibrary(ctx, "Memories", false, "familyarchive", "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	if lib.PluginID == nil || *lib.PluginID != "archive" {
		t.Fatalf("CreateLibrary PluginID = %v, want archive", lib.PluginID)
	}
	gotPlugin, err := st.LibraryPluginID(ctx, lib.ID)
	if err != nil || gotPlugin != "archive" {
		t.Fatalf("LibraryPluginID = (%q, %v), want (archive, nil)", gotPlugin, err)
	}

	now := time.Now().UTC()
	if err := st.SetPluginActivation(ctx, "familyarchive", false, now); err != nil {
		t.Fatalf("SetPluginActivation: %v", err)
	}
	active, err := st.PluginActivation(ctx, "archive")
	if err != nil || active {
		t.Fatalf("PluginActivation(archive) = (%t, %v), want (false, nil)", active, err)
	}
	activeAlias, err := st.PluginActivation(ctx, "familyarchive")
	if err != nil || activeAlias {
		t.Fatalf("PluginActivation(familyarchive) = (%t, %v), want (false, nil)", activeAlias, err)
	}
	activations, err := st.PluginActivations(ctx)
	if err != nil {
		t.Fatalf("PluginActivations: %v", err)
	}
	if val, ok := activations["archive"]; !ok || val {
		t.Fatalf("PluginActivations[archive] = (%t, %t), want (false, true)", val, ok)
	}
	if _, exists := activations["familyarchive"]; exists {
		t.Fatalf("PluginActivations still has legacy key familyarchive: %#v", activations)
	}

	if err := st.SetPluginScopedConfigValues(ctx, "familyarchive", PluginConfigScopeServer, "", map[string]string{"mode": "strict"}, nil, now); err != nil {
		t.Fatalf("SetPluginScopedConfigValues: %v", err)
	}
	cfgVals, err := st.PluginConfigValues(ctx, "archive")
	if err != nil || cfgVals["mode"] != "strict" {
		t.Fatalf("PluginConfigValues(archive) = (%#v, %v), want mode=strict", cfgVals, err)
	}
}

func TestLegacyFamilyArchiveDatabaseUpgradeMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := OpenOwner(ctx, dataDir, Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatalf("OpenOwner initial: %v", err)
	}
	nowMs := timeToMillis(time.Now().UTC())
	// Seed pre-v0.2.0 rows directly via SQL and clear the migration marker so
	// reopening runs the upgrade pass.
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM server_config WHERE key = ?`, []any{archivePluginRenameMarker}},
		{`INSERT INTO library(id, title, plugin_id, is_restricted) VALUES ('lib-legacy-archive', 'Legacy Archive', 'familyarchive', 0)`, nil},
		{`INSERT INTO media(id, library_id, title, duration_seconds, container, codec) VALUES ('media-legacy-archive', 'lib-legacy-archive', 'Clip', 10, 'mp4', 'h264')`, nil},
		{`INSERT INTO plugin_activation(plugin_id, active, updated_at_ms) VALUES ('familyarchive', 0, ?)`, []any{nowMs}},
		{`INSERT INTO profile_certification_ceiling(profile_id, plugin_id, ceiling, allow_unrated) VALUES ('profile-default', 'familyarchive', 'PG', 1)`, nil},
		{`INSERT INTO server_config(key, value, updated_at_ms) VALUES ('plugin.familyarchive.mode', 'legacy', ?)`, []any{nowMs}},
		{`INSERT INTO artwork_candidate(id, media_id, slot, source_url, plugin_id, scraper_id, applied, created_at_ms) VALUES ('ac-legacy', 'media-legacy-archive', 'poster', 'https://example.invalid/p.jpg', 'familyarchive', 'local', 0, ?)`, []any{nowMs}},
		{`INSERT INTO unmatched_queue(media_id, plugin_id, scraper_id, confidence, threshold, queued_at_ms) VALUES ('media-legacy-archive', 'familyarchive', 'local', 0.5, 0.8, ?)`, []any{nowMs}},
		{`INSERT INTO media_metadata_provenance(media_id, plugin_id, scraper_id, candidate_id, updated_at_ms) VALUES ('media-legacy-archive', 'familyarchive', 'local', 'c1', ?)`, []any{nowMs}},
		{`INSERT INTO media_identification_revision(media_id, revision, request_id, request_digest, kind, plugin_id, scraper_id, applied_at_ms) VALUES ('media-legacy-archive', 1, 'req-1', 'dig-1', 'identify', 'familyarchive', 'local', ?)`, []any{nowMs}},
		{`INSERT INTO media_artwork_action(media_id, revision, slot, source_url, plugin_id, scraper_id, created_at_ms) VALUES ('media-legacy-archive', 1, 'poster', 'https://example.invalid/p.jpg', 'familyarchive', 'local', ?)`, []any{nowMs}},
		{`INSERT INTO identify_request(media_id, plugin_id, parsed, queued_at_ms) VALUES ('media-legacy-archive', 'familyarchive', '{}', ?)`, []any{nowMs}},
		{`INSERT INTO integration_worker(plugin_id, version, updated_at_ms) VALUES ('familyarchive', '0.1.21', ?)`, []any{nowMs}},
		{`INSERT INTO plugin_grant(plugin_id, kind, approved, updated_at_ms) VALUES ('familyarchive', 'read-catalog', 1, ?)`, []any{nowMs}},
		{`INSERT INTO plugin_update_source(plugin_id, kind, location, pin_kind, pin, updated_at_ms) VALUES ('familyarchive', 'url', 'https://example.invalid', 'hash', 'abc', ?)`, []any{nowMs}},
		{`INSERT INTO plugin_worker_state(plugin_id, state_key, value_json, updated_at_ms) VALUES ('familyarchive', 'cursor', '{"n":1}', ?)`, []any{nowMs}},
		{`INSERT INTO profile_player_spec_override(profile_id, plugin_id, spec_id, skip_back, updated_at_ms) VALUES ('profile-default', 'familyarchive', 'recording', 15, ?)`, []any{nowMs}},
	} {
		if _, err := st.catalogW.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed %q: %v", stmt.sql, err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := OpenOwner(ctx, dataDir, Options{})
	if err != nil {
		t.Fatalf("OpenOwner upgrade: %v", err)
	}
	defer reopened.Close()

	var markerSet bool
	if err := reopened.catalogR.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM server_config WHERE key = ?)`, archivePluginRenameMarker).Scan(&markerSet); err != nil {
		t.Fatal(err)
	}
	if !markerSet {
		t.Fatalf("expected %s marker after migrating legacy rows", archivePluginRenameMarker)
	}

	gotLibPlugin, err := reopened.LibraryPluginID(ctx, "lib-legacy-archive")
	if err != nil || gotLibPlugin != "archive" {
		t.Fatalf("migrated LibraryPluginID = (%q, %v), want archive", gotLibPlugin, err)
	}
	active, err := reopened.PluginActivation(ctx, "archive")
	if err != nil || active {
		t.Fatalf("migrated PluginActivation(archive) = (%t, %v), want (false, nil)", active, err)
	}
	cfgVals, err := reopened.PluginConfigValues(ctx, "archive")
	if err != nil || cfgVals["mode"] != "legacy" {
		t.Fatalf("migrated PluginConfigValues = (%#v, %v), want mode=legacy", cfgVals, err)
	}
	stateEntry, ok, err := reopened.GetPluginWorkerState(ctx, "archive", "cursor")
	if err != nil || !ok || string(stateEntry.Value) != `{"n":1}` {
		t.Fatalf("migrated GetPluginWorkerState = (%+v, %t, %v)", stateEntry, ok, err)
	}
	overrides, err := reopened.PlayerSpecOverrides(ctx, "profile-default")
	if err != nil || len(overrides) != 1 || overrides[0].PluginID != "archive" {
		t.Fatalf("migrated PlayerSpecOverrides = (%+v, %v), want pluginID=archive", overrides, err)
	}
	for _, table := range []string{
		"library", "plugin_activation", "profile_certification_ceiling",
		"artwork_candidate", "unmatched_queue", "media_metadata_provenance",
		"media_artwork_action", "identify_request", "integration_worker",
		"plugin_grant", "plugin_update_source", "plugin_worker_state",
		"profile_player_spec_override",
	} {
		var legacyCount, canonicalCount int
		if err := reopened.catalogR.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE plugin_id = 'familyarchive'").Scan(&legacyCount); err != nil {
			t.Fatalf("count legacy in %s: %v", table, err)
		}
		if err := reopened.catalogR.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE plugin_id = 'archive'").Scan(&canonicalCount); err != nil {
			t.Fatalf("count canonical in %s: %v", table, err)
		}
		if legacyCount != 0 || canonicalCount != 1 {
			t.Fatalf("table %s counts: legacy=%d canonical=%d, want 0 and 1", table, legacyCount, canonicalCount)
		}
	}
	var legacyConfigCount int
	if err := reopened.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_config WHERE key LIKE 'plugin.familyarchive.%'`).Scan(&legacyConfigCount); err != nil {
		t.Fatal(err)
	}
	if legacyConfigCount != 0 {
		t.Fatalf("legacy plugin.familyarchive.* keys remain: %d", legacyConfigCount)
	}
}

func TestMigrateLegacyEncryptedLibraryPluginIDs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, ddl := range []string{
		`CREATE TABLE artwork_candidate (id TEXT PRIMARY KEY, plugin_id TEXT NOT NULL)`,
		`CREATE TABLE unmatched_queue (media_id TEXT PRIMARY KEY, plugin_id TEXT NOT NULL)`,
		`CREATE TABLE media_metadata_provenance (media_id TEXT PRIMARY KEY, plugin_id TEXT NOT NULL)`,
		`CREATE TABLE media_artwork_action (media_id TEXT PRIMARY KEY, plugin_id TEXT NOT NULL)`,
		`INSERT INTO artwork_candidate VALUES ('a1', 'familyarchive')`,
		`INSERT INTO unmatched_queue VALUES ('m1', 'familyarchive')`,
		`INSERT INTO media_metadata_provenance VALUES ('m1', 'familyarchive')`,
		`INSERT INTO media_artwork_action VALUES ('m1', 'familyarchive')`,
	} {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrateLegacyEncryptedLibraryPluginIDs(ctx, db); err != nil {
		t.Fatalf("migrateLegacyEncryptedLibraryPluginIDs: %v", err)
	}
	for _, table := range []string{"artwork_candidate", "unmatched_queue", "media_metadata_provenance", "media_artwork_action"} {
		var pluginID string
		if err := db.QueryRowContext(ctx, "SELECT plugin_id FROM "+table).Scan(&pluginID); err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		if pluginID != "archive" {
			t.Fatalf("%s.plugin_id = %q, want archive", table, pluginID)
		}
	}
}
