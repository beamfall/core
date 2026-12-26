package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

type fixtureColumn struct {
	name       string
	typ        string
	defaultSQL sql.NullString
	primaryKey bool
	notNull    bool
}

type fixtureForeignKey struct {
	childColumn  string
	parentTable  string
	parentColumn string
}

type fixtureTableExpectation struct {
	Rows     int    `json:"rows"`
	Checksum string `json:"checksum"`
}

type fixtureExpectations struct {
	SchemaFingerprint string                             `json:"schemaFingerprint"`
	Tables            map[string]fixtureTableExpectation `json:"tables"`
	SchemaVersions    map[string]int                     `json:"schemaVersions"`
	FixturePolicy     map[string]int                     `json:"fixturePolicy"`
	// columns holds each table's columns read from a historical snapshot
	// before migration, so an additive migration can be checked column-wise.
	columns map[string][]fixtureSelectedColumn
}

type fixtureDescriptor struct {
	Format              int      `json:"format"`
	Envelope            string   `json:"envelope"`
	Expectations        string   `json:"expectations"`
	EncryptedLibraryIDs []string `json:"encryptedLibraryIDs"`
	SyntheticKey        string   `json:"syntheticTestBackupKey"`
	CredentialScope     string   `json:"credentialScope"`
}

const fixtureMediaTable = "media"

// Open consumes or discards these staging rows. Recovery tests supply real
// pending batches, while the backup fixture covers the empty table's shape.
const fixtureVersionMergePlaybackTable = "version_merge_playback"

// Recovery settles pending undo plans, so the fixture covers the empty table.
const fixtureVersionMergeUndoQueueTable = "version_merge_undo_queue"

func TestBackupFixtureSeedCoversEveryDurableTable(t *testing.T) {
	ctx := context.Background()
	output := os.Getenv("BEAMFALL_BACKUP_FIXTURE_DIR")
	dataDir := t.TempDir()
	opts := Options{SeedProfile: SeedProfileAcceptance, EnableEncryptedLibraryDBLifecycle: true}
	if output != "" {
		opts.AllowedRoots = []string{output}
	}
	st, err := Open(ctx, dataDir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	installBackupTestSealer(st, dataDir)
	if err := prepareFixtureMediaReferences(ctx, st.catalogW); err != nil {
		t.Fatal(err)
	}
	encryptedLibraryID, err := prepareFixtureEncryptedLibrary(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	for label, db := range fixtureDatabases(st) {
		if err := seedEveryDurableFixtureTable(ctx, db); err != nil {
			t.Fatalf("%s fixture seed: %v", label, err)
		}
		if err := assertFixtureDatabase(ctx, db); err != nil {
			t.Fatalf("%s fixture coverage: %v", label, err)
		}
	}
	// One progress row is removed from Continue Watching, so the expectation
	// checksums prove the flag survives backup and restore (CORE-2039).
	if _, err := st.eventsW.ExecContext(ctx, `
		UPDATE playback_progress SET continue_hidden = 1
		WHERE rowid = (SELECT min(rowid) FROM playback_progress)
	`); err != nil {
		t.Fatal(err)
	}
	if n := fixtureContinueHiddenRows(t, st.eventsW); n != 1 {
		t.Fatalf("fixture seed has %d rows removed from Continue Watching, want 1", n)
	}
	if output == "" {
		return
	}
	if err := os.MkdirAll(output, 0o700); err != nil { //nolint:gosec // G703: output is an explicit test-only fixture generation destination.
		t.Fatal(err)
	}
	outputRoot, err := os.OpenRoot(output)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := outputRoot.Close(); err != nil {
			t.Errorf("close fixture output root: %v", err)
		}
	})
	result, err := st.BackupWithOptions(ctx, output, BackupOptions{EncryptedLibraryDBCipher: copyEncryptedLibraryDBCipher{}})
	if err != nil {
		t.Fatal(err)
	}
	opener, keyDisplay := bootstrapBackupTestCredentials(t, dataDir, time.Now())
	expectations, err := collectFixtureExpectations(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(expectations, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := outputRoot.WriteFile("expectations.json", append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	canonicalOutput, err := filepath.EvalSymlinks(output)
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := filepath.Rel(canonicalOutput, result.Envelope)
	if err != nil || strings.HasPrefix(envelope, "..") {
		t.Fatalf("fixture envelope path escapes output: %q: %v", envelope, err)
	}
	descriptor := fixtureDescriptor{
		Format:       1,
		Envelope:     filepath.ToSlash(envelope),
		Expectations: "expectations.json",
		EncryptedLibraryIDs: []string{
			string(encryptedLibraryID),
		},
		SyntheticKey:    keyDisplay,
		CredentialScope: "public synthetic fixture data only; never accepted for production",
	}
	raw, err = json.MarshalIndent(descriptor, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := outputRoot.WriteFile("fixture.json", append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	restoreDir := filepath.Join(t.TempDir(), "restored")
	report, err := RestoreBackupWithOptions(ctx, result.Envelope, restoreDir, RestoreOptions{SnapshotOpener: opener})
	if err != nil {
		t.Fatalf("restore generated fixture: %v", err)
	}
	if report.MediaReconciliation.Severity != "clean" {
		t.Fatalf("generated fixture media reconciliation = %#v", report.MediaReconciliation)
	}
	verifyFixtureSessionReset(t, ctx, opener, restoreDir, result.Envelope, expectations)
	restored, err := Open(ctx, restoreDir, Options{EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatalf("boot restored fixture: %v", err)
	}
	defer restored.Close()
	if err := verifyFixtureExpectations(ctx, restored, expectations); err != nil {
		t.Fatalf("generated fixture drill: %v", err)
	}
	if n := fixtureContinueHiddenRows(t, restored.eventsR); n != 1 {
		t.Fatalf("restored fixture has %d rows removed from Continue Watching, want 1", n)
	}
}

func fixtureContinueHiddenRows(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM playback_progress WHERE continue_hidden = 1`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestBackupRestoreDrillDetectsRowChecksumCorruption pins the drill to the
// path a real regression takes: a future migration corrupts a row, not a raw
// UPDATE against an already-open store. It seeds a store, backs it up,
// restores into a fresh data directory, boots the restored store, applies a
// deliberately-corrupting migration through the SAME append-only migration
// path a production restart uses (migrate(), fed a merged fs.FS — see
// corruptingCatalogMigrationFS — rather than a change to the tracked
// internal/store/migrate/catalog corpus), and asserts the drill's row
// checksum diff catches it.
func TestBackupRestoreDrillDetectsRowChecksumCorruption(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	backupOut := t.TempDir()
	st, err := Open(ctx, dataDir, Options{SeedProfile: SeedProfileAcceptance, EnableEncryptedLibraryDBLifecycle: true, AllowedRoots: []string{backupOut}})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	installBackupTestSealer(st, dataDir)
	if err := prepareFixtureMediaReferences(ctx, st.catalogW); err != nil {
		t.Fatal(err)
	}
	encryptedID, err := prepareFixtureEncryptedLibrary(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	for _, db := range fixtureDatabases(st) {
		if err := seedEveryDurableFixtureTable(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	expected, err := collectFixtureExpectations(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	result, err := st.BackupWithOptions(ctx, backupOut, BackupOptions{EncryptedLibraryDBCipher: copyEncryptedLibraryDBCipher{}})
	if err != nil {
		t.Fatal(err)
	}
	opener, _ := bootstrapBackupTestCredentials(t, dataDir, time.Now())

	restoreDir := filepath.Join(t.TempDir(), "restored")
	report, err := RestoreBackupWithOptions(ctx, result.Envelope, restoreDir, RestoreOptions{SnapshotOpener: opener})
	if err != nil {
		t.Fatalf("restore fixture: %v", err)
	}
	if report.MediaReconciliation.Severity != "clean" {
		t.Fatalf("restored fixture media reconciliation = %#v", report.MediaReconciliation)
	}
	verifyFixtureSessionReset(t, ctx, opener, restoreDir, result.Envelope, expected)
	restored, err := Open(ctx, restoreDir, Options{EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatalf("boot restored fixture: %v", err)
	}
	defer restored.Close()
	if err := restored.UnsealEncryptedLibraryDB(ctx, encryptedID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}

	if err := verifyMigratedFixture(ctx, fixtureDatabases(restored), expected, nil); err != nil {
		t.Fatalf("clean restore before corrupting migration: %v", err)
	}
	corrupting := corruptingCatalogMigrationFS(t,
		"9999_test_only_corrupting_row_update.sql",
		"UPDATE library SET title = title || '-corrupted' WHERE id = (SELECT id FROM library ORDER BY id LIMIT 1);\n",
	)
	backupDir := preMigrationSnapshotDir(restoreDir)
	if err := migrate(ctx, restored.logger, restored.catalogW, restored.catalogPath, "catalog", corrupting, "migrate/catalog", backupDir); err != nil {
		t.Fatalf("apply test-only corrupting migration: %v", err)
	}

	if err := verifyMigratedFixture(ctx, fixtureDatabases(restored), expected, nil); err == nil || !strings.Contains(err.Error(), "catalog.library checksum") {
		t.Fatalf("corrupting migration was not caught by row checksum diff: %v", err)
	}
}

// corruptingCatalogMigrationFS returns the real catalog migration set plus one
// synthetic migration appended after the highest real ordinal. migrate()
// accepts any fs.FS, so this is the smallest test-only injection point for "a
// future migration corrupts a row" — it never adds a file to the tracked
// internal/store/migrate/catalog corpus, which stays append-only production
// history.
func corruptingCatalogMigrationFS(t *testing.T, name, sqlText string) fs.FS {
	t.Helper()
	const dir = "migrate/catalog"
	entries, err := fs.ReadDir(catalogMigrations, dir)
	if err != nil {
		t.Fatal(err)
	}
	merged := fstest.MapFS{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := fs.ReadFile(catalogMigrations, path.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		merged[path.Join(dir, entry.Name())] = &fstest.MapFile{Data: data}
	}
	merged[path.Join(dir, name)] = &fstest.MapFile{Data: []byte(sqlText)}
	return merged
}

func TestBackupFixtureCorpusDrill(t *testing.T) {
	ctx := context.Background()
	fixtureDir := os.Getenv("BEAMFALL_BACKUP_FIXTURE_DRILL_DIR")
	if fixtureDir == "" {
		t.Skip("set BEAMFALL_BACKUP_FIXTURE_DRILL_DIR to a generated fixture directory")
	}
	raw, err := os.ReadFile(filepath.Join(fixtureDir, "fixture.json")) //nolint:gosec // G304: fixtureDir is an explicit test-only corpus input.
	if err != nil {
		t.Fatal(err)
	}
	var descriptor fixtureDescriptor
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		t.Fatal(err)
	}
	if descriptor.Format != 1 || descriptor.CredentialScope != "public synthetic fixture data only; never accepted for production" {
		t.Fatalf("invalid fixture descriptor: %+v", descriptor)
	}
	opener := backupTestOpenerFromDisplay(t, descriptor.SyntheticKey)
	raw, err = os.ReadFile(filepath.Join(fixtureDir, descriptor.Expectations)) //nolint:gosec // G304: Expectations comes from the test-only fixture descriptor.
	if err != nil {
		t.Fatal(err)
	}
	var expected fixtureExpectations
	if err := json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	restoreDir := filepath.Join(t.TempDir(), "restored")
	envelope := filepath.Join(fixtureDir, filepath.FromSlash(descriptor.Envelope))
	report, err := RestoreBackupWithOptions(ctx, envelope, restoreDir, RestoreOptions{SnapshotOpener: opener})
	if err != nil {
		t.Fatalf("restore fixture: %v", err)
	}
	if report.MediaReconciliation.Severity != "clean" {
		t.Fatalf("fixture media reconciliation = %#v", report.MediaReconciliation)
	}
	verifyFixtureSessionReset(t, ctx, opener, restoreDir, envelope, expected)
	currentSchema := expected.SchemaFingerprint == fixtureSchemaFingerprint(
		schemaFreezeCatalogMigrations, schemaFreezeEventsMigrations, schemaFreezeEncryptedLibraryMigrations)
	var historicalQueue []fixtureQueueRow
	if !currentSchema {
		historicalQueue, expected.columns, err = verifyHistoricalFixture(ctx, restoreDir, descriptor.EncryptedLibraryIDs, &expected)
		if err != nil {
			t.Fatalf("verify restored snapshot before migration: %v", err)
		}
	}

	restored, err := Open(ctx, restoreDir, Options{EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatalf("boot restored fixture: %v", err)
	}
	defer restored.Close()
	if currentSchema {
		if err := verifyFixtureExpectations(ctx, restored, expected); err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, id := range descriptor.EncryptedLibraryIDs {
		if err := restored.UnsealEncryptedLibraryDB(ctx, LibraryID(id), copyEncryptedLibraryDBCipher{}); err != nil {
			t.Fatalf("boot restored fixture library %s: %v", id, err)
		}
	}
	if err := verifyMigratedFixture(ctx, fixtureDatabases(restored), expected, historicalQueue); err != nil {
		t.Fatalf("verify restored snapshot after migration: %v", err)
	}
}

func verifyHistoricalFixture(ctx context.Context, restoreDir string, encryptedIDs []string, expected *fixtureExpectations) ([]fixtureQueueRow, map[string][]fixtureSelectedColumn, error) {
	dbDir := filepath.Join(restoreDir, "db")
	paths := map[string]string{
		"catalog": filepath.Join(dbDir, "catalog.db"),
		"events":  filepath.Join(dbDir, "events.db"),
	}
	// The corpus wraps synthetic SQLite snapshots in the encrypted Backup Set.
	// Its copy cipher leaves the inner encrypted Library snapshots readable.
	layout := Store{encryptedDBRoot: filepath.Join(dbDir, "encrypted-library")}
	for _, id := range encryptedIDs {
		paths["encrypted:"+id] = layout.encryptedLibraryDBPaths(LibraryID(id)).ciphertext
	}
	databases := make(map[string]*sql.DB, len(paths))
	for label, path := range paths {
		db, err := openSQLiteReader(path)
		if err != nil {
			return nil, nil, fmt.Errorf("open %s: %w", label, err)
		}
		defer db.Close()
		databases[label] = db
	}
	actual, err := collectFixtureDatabaseExpectations(ctx, databases)
	if err != nil {
		return nil, nil, err
	}
	var encryptedVersion int
	for _, id := range encryptedIDs {
		encryptedVersion = max(encryptedVersion, actual.SchemaVersions["encrypted:"+id])
	}
	actual.SchemaFingerprint = fixtureSchemaFingerprint(actual.SchemaVersions["catalog"], actual.SchemaVersions["events"], encryptedVersion)
	if err := compareFixtureExpectations(ctx, databases, actual, *expected); err != nil {
		return nil, nil, err
	}
	columns := map[string][]fixtureSelectedColumn{}
	for label, db := range databases {
		tables, err := durableFixtureTables(ctx, db)
		if err != nil {
			return nil, nil, err
		}
		for _, table := range tables {
			names, err := fixtureSelectedColumns(ctx, db, table)
			if err != nil {
				return nil, nil, err
			}
			key := label + "." + table
			columns[key] = names
			if table == "media_artwork_action" && !slices.Contains(names, fixtureSelectedColumn{name: "owner_library_id"}) {
				// The owner migration supersedes pending actions that cannot be
				// attributed to a Library. Hash the old rows with only that change.
				const projection = `media_id, revision, slot, source_url, plugin_id, scraper_id,
					CASE WHEN state = 'pending' THEN 'superseded' ELSE state END, outcome, created_at_ms, completed_at_ms`
				migrated, err := fixtureTableChecksum(ctx, db, table, projection, []string{"media_id", "revision", "slot"})
				if err != nil {
					return nil, nil, fmt.Errorf("%s expected owner migration: %w", key, err)
				}
				expected.Tables[key] = migrated
			}
			if key == "catalog.pairing_code" && expected.Tables[key].Rows != 0 {
				// Opening the Store hashes plaintext pairing codes. Hash the old
				// rows with only that change.
				hashed, err := fixtureHashedPairingCodes(ctx, db, names)
				if err != nil {
					return nil, nil, fmt.Errorf("%s expected hashed codes: %w", key, err)
				}
				expected.Tables[key] = hashed
			}
		}
	}
	var queue []fixtureQueueRow
	if actual.SchemaVersions["events"] < fixtureQueueStateMigration {
		queue, err = readFixtureQueueRows(ctx, databases["events"])
	}
	return queue, columns, err
}

func verifyMigratedFixture(ctx context.Context, databases map[string]*sql.DB, expected fixtureExpectations, historicalQueue []fixtureQueueRow) error {
	actual, err := collectFixtureDatabaseExpectations(ctx, databases)
	if err != nil {
		return err
	}
	unchanged := maps.Clone(expected.Tables)
	for db, before := range expected.SchemaVersions {
		if after := actual.SchemaVersions[db]; after < before {
			return fmt.Errorf("%s schema version regressed from %d to %d", db, before, after)
		} else if after > before {
			delete(unchanged, db+".schema_migrations")
			delete(actual.Tables, db+".schema_migrations")
		}
	}
	if historicalQueue != nil {
		if err := verifyFixtureQueueMigration(ctx, databases["events"], actual.Tables, unchanged, historicalQueue); err != nil {
			return err
		}
	}
	if expected.columns != nil {
		relocated, err := relocateEvacuatedFixtureRows(ctx, databases, expected.columns, actual.Tables, unchanged)
		if err != nil {
			return err
		}
		if err := reconcilePendingEvacuationMarkers(ctx, databases, expected.columns, actual.Tables, unchanged); err != nil {
			return err
		}
		if err := narrowAdditiveFixtureMigration(ctx, databases, expected.columns, actual.Tables, unchanged, relocated); err != nil {
			return err
		}
	}
	if err := compareFixtureTables(actual.Tables, unchanged); err != nil {
		return err
	}
	for _, db := range databases {
		if err := assertFixtureDatabaseIntegrity(ctx, db); err != nil {
			return err
		}
	}
	return nil
}

// relocateEvacuatedFixtureRows lets the drill follow rows that unseal moved
// from catalog.db into an Encrypted Library's protected plane (ADR-0045,
// CORE-0769). A plane table the migration created may hold rows only when the
// catalog table of the same name is now empty and the plane rows, hashed over
// the catalog table's historical columns, match its historical checksum
// exactly. The plane table then stands in for the catalog table in the diff.
// It returns the catalog tables it relocated.
func relocateEvacuatedFixtureRows(ctx context.Context, databases map[string]*sql.DB, before map[string][]fixtureSelectedColumn, actual, unchanged map[string]fixtureTableExpectation) (map[string]bool, error) {
	relocated := map[string]bool{}
	for key, got := range actual {
		if !strings.HasPrefix(key, "encrypted:") || got.Rows == 0 {
			continue
		}
		if _, existed := before[key]; existed {
			continue
		}
		cut := strings.LastIndex(key, ".")
		table := key[cut+1:]
		source := "catalog." + table
		want, tracked := unchanged[source]
		old, hadColumns := before[source]
		if !tracked || !hadColumns || actual[source].Rows != 0 {
			continue
		}
		names := make([]string, len(old))
		for index, column := range old {
			names[index] = column.name
		}
		moved, err := fixtureTableChecksum(ctx, databases[key[:cut]], table, quoteFixtureIdentifiers(names), names)
		if err != nil {
			return nil, err
		}
		if moved != want {
			return nil, fmt.Errorf("%s does not hold %s's historical rows: got %+v, want %+v", key, source, moved, want)
		}
		actual[source] = want
		delete(actual, key)
		relocated[source] = true
	}
	return relocated, nil
}

// narrowAdditiveFixtureMigration lets an additive migration pass the drill. A
// table that gained columns is hashed over the columns it had before, once every
// added column is shown to hold its declared default; a table the migration
// created must be empty or match its declared backfill query. Any other schema
// change still fails the checksum diff. A catalog table whose rows unseal
// relocated keeps its schema checks, but its checksum stays the relocated one:
// re-hashing the now empty catalog table would discard the moved rows.
func narrowAdditiveFixtureMigration(ctx context.Context, databases map[string]*sql.DB, before map[string][]fixtureSelectedColumn, actual, unchanged map[string]fixtureTableExpectation, relocated map[string]bool) error {
	for key, got := range actual {
		if _, existed := before[key]; existed {
			continue
		}
		if query, derived := fixtureTableBackfills[key]; derived {
			dbLabel := key[:strings.LastIndex(key, ".")]
			rows, err := databases[dbLabel].QueryContext(ctx, query)
			if err != nil {
				return fmt.Errorf("%s backfill query: %w", key, err)
			}
			want, err := fixtureRowsChecksum(rows)
			if err != nil {
				return fmt.Errorf("%s backfill checksum: %w", key, err)
			}
			if got != want {
				return fmt.Errorf("%s backfill mismatch: got %+v, want %+v", key, got, want)
			}
		} else if got.Rows != 0 {
			return fmt.Errorf("%s created by migration holds %d rows", key, got.Rows)
		}
		delete(actual, key)
	}
	for key, old := range before {
		if _, ok := unchanged[key]; !ok {
			continue
		}
		cut := strings.LastIndex(key, ".")
		db, table := databases[key[:cut]], key[cut+1:]
		if db == nil {
			continue
		}
		names, err := fixtureSelectedColumns(ctx, db, table)
		if err != nil {
			return err
		}
		if len(names) < len(old) {
			return fmt.Errorf("%s lost columns in migration", key)
		}
		for index, column := range old {
			if names[index] != column {
				return fmt.Errorf("%s column %d got %s, want %s", key, index, names[index], column)
			}
		}
		if len(names) == len(old) {
			continue
		}
		// The narrowed checksum and the default check below read ordinary
		// columns only; a table with generated columns keeps its full diff.
		var generated int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_xinfo(?) WHERE hidden IN (2, 3)", table).Scan(&generated); err != nil {
			return err
		}
		if generated != 0 {
			return fmt.Errorf("%s has generated columns; additive narrowing does not apply", key)
		}
		columns, err := fixtureColumns(ctx, db, table)
		if err != nil {
			return err
		}
		for _, column := range columns[len(old):] {
			if fixtureIdentityBackfills[key+"."+column.name] {
				if err := verifyFixtureIdentityBackfill(ctx, db, key, table, column); err != nil {
					return err
				}
				continue
			}
			want := "NULL"
			if column.defaultSQL.Valid {
				want = column.defaultSQL.String
			}
			if derived, ok := fixtureColumnBackfills[key+"."+column.name]; ok {
				want = derived
			}
			var n int
			query := "SELECT count(*) FROM " + quoteFixtureIdentifier(table) + " WHERE " + quoteFixtureIdentifier(column.name) + " COLLATE BINARY IS NOT (" + want + ")" //nolint:gosec // G202: identifiers are quoted names and the default is SQL from the fixture's local SQLite schema.
			if err := db.QueryRowContext(ctx, query).Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				return fmt.Errorf("%s.%s added by migration holds %d non-default values", key, column.name, n)
			}
		}
		oldNames := make([]string, len(old))
		for index, column := range old {
			oldNames[index] = column.name
		}
		if relocated[key] {
			continue
		}
		narrowed, err := fixtureTableChecksum(ctx, db, table, quoteFixtureIdentifiers(oldNames), oldNames)
		if err != nil {
			return err
		}
		actual[key] = narrowed
	}
	return nil
}

// Each query runs in the target table's migrated database. Return every column
// in table order and order the rows as fixtureTableChecksum does.
var fixtureTableBackfills = map[string]string{
	// The migration's INSERT OR IGNORE coalesces duplicate Subscription roots.
	"catalog.library_download_root": `
		SELECT DISTINCT subscription.library_id, subscription.root
		FROM subscription JOIN library ON library.id = subscription.library_id
		WHERE library.encrypted = 0 AND subscription.root <> ''
		ORDER BY subscription.library_id, subscription.root
	`, // 0145_library_download_root (CORE-3652)
	// Existing entries count as already observed so the upgrade sends no notifications.
	"catalog.subscription_notification_seen": `
		SELECT DISTINCT subscription_id, media_id
		FROM subscription_entry
		ORDER BY subscription_id, media_id
	`, // 0146_subscription_notifications (CORE-3667)
	// The migration seeds one random server scope, so the drill can only prove
	// its shape: the single row must survive this filter unchanged.
	"catalog.live_source_identity_scope": `
		SELECT singleton, server_scope
		FROM live_source_identity_scope
		WHERE singleton = 1 AND length(server_scope) = 64
		  AND server_scope NOT GLOB '*[^0-9a-f]*'
		  AND (SELECT count(*) FROM live_source_identity_scope) = 1
	`, // 0161_live_source_identity (CORE-245)
	// The migration seeds one random generation per Profile owner, so the drill
	// proves the owner set and each generation's shape: every row must survive
	// this filter, and there is exactly one row per distinct non-empty owner.
	"catalog.offline_pack_owner_generation": `
		SELECT owner_id, generation
		FROM offline_pack_owner_generation
		WHERE owner_id IN (SELECT owner_id FROM profile WHERE owner_id <> '')
		  AND length(generation) = 35 AND generation GLOB 'pg-*'
		  AND substr(generation, 4) NOT GLOB '*[^0-9a-f]*'
		  AND (SELECT count(*) FROM offline_pack_owner_generation) =
		      (SELECT count(DISTINCT owner_id) FROM profile WHERE owner_id <> '')
		ORDER BY owner_id
	`, // 0166_offline_pack_owner_generation (CORE-3620)
}

// fixtureColumnBackfills names added columns that their migration derives from
// other rows. Each value is an SQL expression over the migrated table's row that
// every row's column must equal, in place of the declared default.
var fixtureColumnBackfills = map[string]string{
	// 0166_offline_pack_owner_generation (CORE-3620): packs and pending builds
	// take their Profile's owner, and builds the owner's seeded generation.
	"catalog.offline_pack.owner_id":       `COALESCE((SELECT p.owner_id FROM profile p WHERE p.id = offline_pack.profile_id), '')`,
	"catalog.offline_pack_build.owner_id": `COALESCE((SELECT p.owner_id FROM profile p WHERE p.id = offline_pack_build.profile_id), '')`,
	"catalog.offline_pack_build.pack_generation": `COALESCE((SELECT g.generation FROM profile p
		JOIN offline_pack_owner_generation g ON g.owner_id = p.owner_id
		WHERE p.id = offline_pack_build.profile_id), '')`,
}

// fixtureIdentityBackfills names added columns that their migration fills with
// a fresh random identity per row, so they can never hold the declared default.
// The drill requires every such value to differ from the default and from every
// other row's instead.
var fixtureIdentityBackfills = map[string]bool{
	"catalog.profile.owner_id": true, // 0143_profile_owner_and_fixed_session (CORE-3618)
}

func verifyFixtureIdentityBackfill(ctx context.Context, db *sql.DB, key, table string, column fixtureColumn) error {
	want := "NULL"
	if column.defaultSQL.Valid {
		want = column.defaultSQL.String
	}
	name, quoted := quoteFixtureIdentifier(column.name), quoteFixtureIdentifier(table)
	var rows, distinct, defaulted int
	query := "SELECT count(*), count(DISTINCT " + name + "), count(*) FILTER (WHERE " + name + " IS NULL OR " + name + " COLLATE BINARY IS (" + want + ")) FROM " + quoted //nolint:gosec // G202: identifiers are quoted names and the default is SQL from the fixture's local SQLite schema.
	if err := db.QueryRowContext(ctx, query).Scan(&rows, &distinct, &defaulted); err != nil {
		return err
	}
	if defaulted != 0 || distinct != rows {
		return fmt.Errorf("%s.%s identity backfill holds %d default and %d duplicate values", key, column.name, defaulted, rows-distinct)
	}
	return nil
}

func prepareFixtureMediaReferences(ctx context.Context, db *sql.DB) error {
	paths := []string{"backup.go", "sqlite.go", "backup_fixture_test.go"}
	rows, err := db.QueryContext(ctx, "SELECT id FROM media_file WHERE missing_at_ms IS NULL ORDER BY id")
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return errors.Join(err, rows.Close())
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(ids) > len(paths) {
		return fmt.Errorf("fixture has %d live media references, only %d stable paths", len(ids), len(paths))
	}
	for index, id := range ids {
		info, err := os.Stat(paths[index])
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("stable fixture media path %s is unavailable", paths[index])
		}
		if _, err := db.ExecContext(ctx, "UPDATE media_file SET path = ? WHERE id = ?", paths[index], id); err != nil {
			return err
		}
	}
	return nil
}

func prepareFixtureEncryptedLibrary(ctx context.Context, st *Store) (LibraryID, error) {
	var rawID string
	if err := st.catalogW.QueryRowContext(ctx, "SELECT id FROM library ORDER BY id LIMIT 1").Scan(&rawID); err != nil {
		return "", err
	}
	libraryID := LibraryID(rawID)
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		return "", err
	}
	db := st.encryptedDBs[libraryID]
	if db == nil || db.writer == nil {
		return "", errors.New("encrypted fixture database was not registered")
	}
	if err := seedEveryDurableFixtureTable(ctx, db.writer); err != nil {
		return "", err
	}
	if err := assertFixtureDatabase(ctx, db.writer); err != nil {
		return "", err
	}
	return libraryID, nil
}

func fixtureDatabases(st *Store) map[string]*sql.DB {
	databases := map[string]*sql.DB{"catalog": st.catalogW, "events": st.eventsW}
	for libraryID, db := range st.encryptedDBs {
		if db != nil && db.state == "unsealed-registered" && db.writer != nil {
			databases["encrypted:"+string(libraryID)] = db.writer
		}
	}
	return databases
}

func seedEveryDurableFixtureTable(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return err
	}
	defer db.ExecContext(ctx, "PRAGMA foreign_keys = ON") //nolint:errcheck // assertion below verifies the final posture
	if _, err := db.ExecContext(ctx, "PRAGMA ignore_check_constraints = ON"); err != nil {
		return err
	}
	defer db.ExecContext(ctx, "PRAGMA ignore_check_constraints = OFF") //nolint:errcheck // test cleanup; subsequent assertion catches failure
	tables, err := durableFixtureTables(ctx, db)
	if err != nil {
		return err
	}
	for _, table := range tables {
		if table == fixtureVersionMergePlaybackTable || table == fixtureVersionMergeUndoQueueTable {
			continue
		}
		var count int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+quoteFixtureIdentifier(table)).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			continue
		}
		if err := seedCompositeFixtureParents(ctx, db, table); err != nil {
			return fmt.Errorf("%s parents: %w", table, err)
		}
		if err := insertFixtureRow(ctx, db, table); err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
		if table == "media" {
			if err := duplicateFixtureMediaRow(ctx, db); err != nil {
				return fmt.Errorf("media secondary row: %w", err)
			}
		}
	}
	return nil
}

// seedCompositeFixtureParents seeds the empty parent of a multi-column foreign
// key before its child: per-column synthetic values cannot name one parent
// row, so the child copies the parent's real columns instead.
func seedCompositeFixtureParents(ctx context.Context, db *sql.DB, table string) error {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT "table" FROM pragma_foreign_key_list(?) WHERE seq > 0`, table)
	if err != nil {
		return err
	}
	var parents []string
	for rows.Next() {
		var parent string
		if err := rows.Scan(&parent); err != nil {
			_ = rows.Close()
			return err
		}
		parents = append(parents, parent)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, parent := range parents {
		var count int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+quoteFixtureIdentifier(parent)).Scan(&count); err != nil {
			return err
		}
		if count == 0 && parent != table {
			if err := insertFixtureRow(ctx, db, parent); err != nil {
				return fmt.Errorf("%s: %w", parent, err)
			}
		}
	}
	return nil
}

func duplicateFixtureMediaRow(ctx context.Context, db *sql.DB) error {
	columns, err := fixtureColumns(ctx, db, fixtureMediaTable)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(columns))
	values := make([]string, 0, len(columns))
	for _, column := range columns {
		names = append(names, quoteFixtureIdentifier(column.name))
		if column.name == "id" {
			values = append(values, "?")
		} else {
			values = append(values, quoteFixtureIdentifier(column.name))
		}
	}
	_, err = db.ExecContext(ctx,
		"INSERT INTO "+fixtureMediaTable+" ("+strings.Join(names, ",")+") SELECT "+strings.Join(values, ",")+" FROM "+fixtureMediaTable+" ORDER BY id LIMIT 1", //nolint:gosec // G202: fixtureMediaTable is a test-local constant; columns are quoted fixture-schema identifiers.
		"fixture-media-secondary",
	)
	return err
}

// Download grants are intentionally cleared on restore, so they have no row
// parity expectation in the durable backup corpus.
func durableFixtureTables(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT name
		FROM pragma_table_list
		WHERE schema = 'main'
		  AND type = 'table'
		  AND name NOT LIKE 'sqlite_%'
		  AND name <> 'offline_pack_download_grant'
		ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return nil, err
		}
		tables = append(tables, table)
	}
	return tables, rows.Err()
}

func insertFixtureRow(ctx context.Context, db *sql.DB, table string) error {
	columns, err := fixtureColumns(ctx, db, table)
	if err != nil {
		return err
	}
	foreignKeys, err := fixtureForeignKeys(ctx, db, table)
	if err != nil {
		return err
	}
	foreignValues := map[string]any{}
	for _, foreignKey := range foreignKeys {
		childRequired := false
		for _, column := range columns {
			if column.name == foreignKey.childColumn {
				childRequired = column.notNull
				break
			}
		}
		if !childRequired && (table != "media_relation" || foreignKey.childColumn != "to_media_id") {
			foreignValues[foreignKey.childColumn] = nil
			continue
		}
		if foreignKey.parentTable == table {
			foreignValues[foreignKey.childColumn] = nil
			continue
		}
		value, found, err := firstFixtureValue(ctx, db, foreignKey.parentTable, foreignKey.parentColumn)
		if err != nil {
			return err
		}
		if !found {
			parentColumns, err := fixtureColumns(ctx, db, foreignKey.parentTable)
			if err != nil {
				return err
			}
			parentType := ""
			for _, parentColumn := range parentColumns {
				if parentColumn.name == foreignKey.parentColumn {
					parentType = parentColumn.typ
					break
				}
			}
			value = syntheticFixtureValue(foreignKey.parentTable, foreignKey.parentColumn, parentType)
		}
		foreignValues[foreignKey.childColumn] = value
	}
	if table == "media_relation" {
		value, found, err := fixtureValueAtOffset(ctx, db, "media", "id", 1)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("media_relation requires two seeded media rows")
		}
		foreignValues["to_media_id"] = value
	}
	if table == "entity_relation" {
		fromEntity, found, err := firstFixtureValue(ctx, db, "entity", "id")
		if err != nil {
			return err
		}
		if !found {
			return errors.New("entity_relation source entity is missing")
		}
		foreignValues["from_entity_id"] = fromEntity
		foreignValues["to_entity_id"] = nil
		foreignValues["to_media_id"] = syntheticFixtureValue("media", "id", "TEXT")
	}
	names := make([]string, 0, len(columns))
	args := make([]any, 0, len(columns))
	for _, column := range columns {
		if value, ok := foreignValues[column.name]; ok {
			names = append(names, quoteFixtureIdentifier(column.name))
			args = append(args, value)
			continue
		}
		if value, ok, err := fixtureSemanticValue(ctx, db, table, column.name); err != nil {
			return err
		} else if ok {
			names = append(names, quoteFixtureIdentifier(column.name))
			args = append(args, value)
			continue
		}
		if !column.notNull && !column.primaryKey {
			continue
		}
		if column.defaultSQL.Valid && !column.primaryKey {
			continue
		}
		names = append(names, quoteFixtureIdentifier(column.name))
		args = append(args, syntheticFixtureValue(table, column.name, column.typ))
	}
	placeholders := make([]string, len(names))
	for index := range placeholders {
		placeholders[index] = "?"
	}
	_, err = db.ExecContext(ctx,
		"INSERT INTO "+quoteFixtureIdentifier(table)+" ("+strings.Join(names, ",")+") VALUES ("+strings.Join(placeholders, ",")+")", //nolint:gosec // G202: table and columns come only from the test fixture's local SQLite schema and are identifier-quoted.
		args...,
	)
	return err
}

func fixtureSemanticValue(ctx context.Context, db *sql.DB, table, column string) (any, bool, error) {
	if value, ok := map[string]any{
		"detection_run.completion_outcome":          "completed",
		"detection_run_lifecycle.event_type":        "revoke",
		"detection_run_lifecycle.model_id":          "fixture-model",
		"detection_run_lifecycle.model_version":     "fixture-version",
		"detection_run_lifecycle.model_hash":        "fixture-hash",
		"watchlist_item.target_kind":                "media",
		"item_rating.target_kind":                   "media",
		"item_rating.rating":                        5,
		"device_build_binding.surface":              "ios-viewer",
		"media_operator_ordinal.sequence":           "2",
		"media_relation_activity.before_rows":       "[]",
		"media_relation_activity.after_rows":        "[]",
		"activity_outbox.activity":                  `{"OperationID":"fixture-outbox-operation","OccurredAt":"2026-01-01T00:00:00Z","Action":"artwork.pin","TargetType":"media","TargetID":"fixture-media","LibraryID":"fixture-library"}`,
		"entity_relation.operator_locked_at_ms":     int64(1700000000000),
		"entity_relation.operator_lock_activity_id": "fixture-relation-activity",
		"entity_relation.operator_lock_one":         1,
		"media_operator_ordinal.ordinal_index":      5,
		"subscription_seen_entry.feed_position":     2,
		"notification_service.credential_hash":      make([]byte, sha256.Size),
		"notification_service.status":               "pending",
		"party_entry.state":                         "waiting",
		"party_screen.kind":                         "popout",
		"party_screen.carrier":                      "local",
		"party_screen.chosen_lead":                  0,
		"player_controller.mode":                    "include",
		"playback_grant.walk_up":                    0,
		"playback_grant.ambient":                    0,
		"playback_grant_report.seq":                 1,
	}[table+"."+column]; ok {
		return value, true, nil
	}
	source := map[string][2]string{
		"profile_id":          {"profile", "id"},
		"library_id":          {"library", "id"},
		"media_id":            {"media", "id"},
		"entity_id":           {"entity", "id"},
		"device_id":           {"device", "id"},
		"session_id":          {"session", "id"},
		"content_fingerprint": {"media_file", "content_fingerprint"},
	}[column]
	if source[0] == "" {
		return nil, false, nil
	}
	var exists int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", source[0]).Scan(&exists); err != nil {
		return nil, false, err
	}
	if exists == 0 {
		return nil, false, nil
	}
	return firstFixtureValue(ctx, db, source[0], source[1])
}

// fixtureSelectedColumn is one column SELECT * returns. A generated column
// that replaces an ordinary one of the same name is a different column.
type fixtureSelectedColumn struct {
	name      string
	generated bool
}

func (c fixtureSelectedColumn) String() string {
	if c.generated {
		return c.name + " (generated)"
	}
	return c.name
}

// fixtureSelectedColumns lists the columns SELECT * returns, generated ones
// included, in order.
func fixtureSelectedColumns(ctx context.Context, db *sql.DB, table string) ([]fixtureSelectedColumn, error) {
	rows, err := db.QueryContext(ctx, "SELECT name, hidden IN (2, 3) FROM pragma_table_xinfo(?) WHERE hidden != 1 ORDER BY cid", table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var columns []fixtureSelectedColumn
	for rows.Next() {
		var column fixtureSelectedColumn
		if err := rows.Scan(&column.name, &column.generated); err != nil {
			return nil, err
		}
		columns = append(columns, column)
	}
	return columns, rows.Err()
}

func fixtureColumns(ctx context.Context, db *sql.DB, table string) ([]fixtureColumn, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA table_xinfo("+quoteFixtureIdentifier(table)+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var columns []fixtureColumn
	for rows.Next() {
		var cid, notNull, primaryKey, hidden int
		var name, typ string
		var defaultSQL sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultSQL, &primaryKey, &hidden); err != nil {
			return nil, err
		}
		if hidden != 0 {
			continue
		}
		columns = append(columns, fixtureColumn{
			name: name, typ: typ, defaultSQL: defaultSQL,
			primaryKey: primaryKey != 0, notNull: notNull != 0,
		})
	}
	return columns, rows.Err()
}

func fixtureForeignKeys(ctx context.Context, db *sql.DB, table string) ([]fixtureForeignKey, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_list("+quoteFixtureIdentifier(table)+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []fixtureForeignKey
	for rows.Next() {
		var id, seq int
		var parentTable, childColumn, parentColumn, onUpdate, onDelete, match string
		if err := rows.Scan(&id, &seq, &parentTable, &childColumn, &parentColumn, &onUpdate, &onDelete, &match); err != nil {
			return nil, err
		}
		keys = append(keys, fixtureForeignKey{childColumn: childColumn, parentTable: parentTable, parentColumn: parentColumn})
	}
	return keys, rows.Err()
}

func firstFixtureValue(ctx context.Context, db *sql.DB, table, column string) (any, bool, error) {
	return fixtureValueAtOffset(ctx, db, table, column, 0)
}

func fixtureValueAtOffset(ctx context.Context, db *sql.DB, table, column string, offset int) (any, bool, error) {
	query := "SELECT " + quoteFixtureIdentifier(column) + " FROM " + quoteFixtureIdentifier(table) +
		" ORDER BY " + quoteFixtureIdentifier(column) + " LIMIT 1 OFFSET ?"
	var value any
	err := db.QueryRowContext(ctx, query, offset).Scan(&value)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	return value, err == nil, err
}

func syntheticFixtureValue(table, column, typ string) any {
	if value, ok := map[string]any{
		"playback_rendition.kind":             "hls",
		"playback_rendition.status":           "ready",
		"schedules.trigger_kind":              "daily",
		"marker_suppression.segment_kind":     "intro",
		"segment_detection.segment_kind":      "intro",
		"segment_detection.start_seconds":     float64(0),
		"segment_detection.end_seconds":       float64(1),
		"segment_detection.confidence":        float64(0.5),
		"subscription.retention_kind":         "keep-all",
		"offline_pack_build.state":            "building",
		"media_identification_revision.kind":  "identify",
		"media_artwork_action.state":          "pending",
		"media_document.kind":                 "transcript",
		"collection_share.grantee_kind":       "profile",
		"profile_theme.document":              `{"schema_version":3}`,
		"server_theme_default.document":       `{"schema_version":3}`,
		"identify_request.parsed":             `{"Title":"fixture"}`,
		"live_source_identity_key.key_check":  []byte("fixture-live-source-id-key-check"),
		"live_source_identity_alias.identity": []byte("fixture-live-source-id-alias-001"),
		"home_layout_document.scope":          "profile",
		"home_layout_revision.scope":          "profile",
		"home_layout_revision.revision":       int64(2),
		"home_layout_revision.kind":           "save",
		"home_layout_lock.scope":              "profile",
		"home_layout_lock.mode":               "rows",
		"subscription_seed_folder.state":      "pending",
		"item_report.category":                "video",
		"item_report.status":                  "open",
		"pairing_code.code":                   hashPairingCode("fixture"),
	}[table+"."+column]; ok {
		return value
	}
	upper := strings.ToUpper(typ)
	switch {
	case strings.Contains(upper, "INT"):
		return int64(1)
	case strings.Contains(upper, "REAL"), strings.Contains(upper, "FLOA"), strings.Contains(upper, "DOUB"):
		return float64(1)
	case strings.Contains(upper, "BLOB"):
		return []byte("fixture-" + table + "-" + column)
	default:
		return "fixture-" + table + "-" + column
	}
}

func quoteFixtureIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

func assertFixtureDatabase(ctx context.Context, db *sql.DB) error {
	tables, err := durableFixtureTables(ctx, db)
	if err != nil {
		return err
	}
	for _, table := range tables {
		var count int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+quoteFixtureIdentifier(table)).Scan(&count); err != nil {
			return err
		}
		if count == 0 && table != fixtureVersionMergePlaybackTable && table != fixtureVersionMergeUndoQueueTable {
			return fmt.Errorf("durable table %s is empty", table)
		}
	}
	return assertFixtureDatabaseIntegrity(ctx, db)
}

func assertFixtureDatabaseIntegrity(ctx context.Context, db *sql.DB) error {
	var violation string
	if err := db.QueryRowContext(ctx, "SELECT format('%s:%s:%s', `table`, rowid, parent) FROM pragma_foreign_key_check LIMIT 1").Scan(&violation); err == nil {
		return fmt.Errorf("foreign-key violation %s", violation)
	} else if err != sql.ErrNoRows {
		return err
	}
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return fmt.Errorf("integrity_check = %s", integrity)
	}
	return nil
}

func collectFixtureExpectations(ctx context.Context, st *Store) (fixtureExpectations, error) {
	expectations, err := collectFixtureDatabaseExpectations(ctx, fixtureDatabases(st))
	if err != nil {
		return fixtureExpectations{}, err
	}
	expectations.SchemaFingerprint = fixtureSchemaFingerprint(
		schemaFreezeCatalogMigrations, schemaFreezeEventsMigrations, schemaFreezeEncryptedLibraryMigrations)
	expectations.FixturePolicy = map[string]int{"months": 12, "minimumRecentReleases": 3}
	for database, version := range migrationTargetVersions() {
		expectations.SchemaVersions[database] = version
	}
	return expectations, nil
}

func collectFixtureDatabaseExpectations(ctx context.Context, databases map[string]*sql.DB) (fixtureExpectations, error) {
	expectations := fixtureExpectations{
		Tables:         map[string]fixtureTableExpectation{},
		SchemaVersions: map[string]int{},
	}
	for label, db := range databases {
		version, err := userVersion(ctx, db)
		if err != nil {
			return fixtureExpectations{}, err
		}
		expectations.SchemaVersions[label] = version
		tables, err := durableFixtureTables(ctx, db)
		if err != nil {
			return fixtureExpectations{}, err
		}
		for _, table := range tables {
			tableColumns, err := fixtureColumns(ctx, db, table)
			if err != nil {
				return fixtureExpectations{}, err
			}
			names := make([]string, 0, len(tableColumns))
			for _, column := range tableColumns {
				names = append(names, column.name)
			}
			selected := "*"
			if label == "events" && table == "history_token" {
				// A restore gives every live owner a new token (CORE-3628), so
				// only a live row's token and updated_at_ms may differ.
				selected, names = fixtureHistoryTokenProjection, []string{"owner_id"}
			}
			expectation, err := fixtureTableChecksum(ctx, db, table, selected, names)
			if err != nil {
				return fixtureExpectations{}, err
			}
			expectations.Tables[label+"."+table] = expectation
		}
	}
	return expectations, nil
}

// fixtureHistoryTokenProjection is every history_token value a restore keeps.
//
//nolint:gosec // G101: SQL naming the token column, not a credential.
const fixtureHistoryTokenProjection = `"owner_id", "tombstoned",
	CASE WHEN "tombstoned" = 0 THEN NULL ELSE "token" END,
	CASE WHEN "tombstoned" = 0 THEN NULL ELSE "updated_at_ms" END`

func quoteFixtureIdentifiers(names []string) string {
	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, quoteFixtureIdentifier(name))
	}
	return strings.Join(quoted, ",")
}

// fixtureTableChecksum hashes the selected values of a table's rows, ordered by
// the order columns. selected is "*" or an identifier-quoted column list.
// reconcilePendingEvacuationMarkers accounts for a retained
// legacy_subscription_evacuation='pending' row on an encrypted Library plane
// when legacy subscription evacuation remains blocked on unmigrated media
// (CORE-3516). It verifies the catalog still holds subscription rows for the
// library and that the remaining encrypted_library_metadata rows match the
// historical checksum exactly.
func reconcilePendingEvacuationMarkers(ctx context.Context, databases map[string]*sql.DB, before map[string][]fixtureSelectedColumn, actual, unchanged map[string]fixtureTableExpectation) error {
	for key, got := range actual {
		if !strings.HasPrefix(key, "encrypted:") || !strings.HasSuffix(key, ".encrypted_library_metadata") {
			continue
		}
		want, tracked := unchanged[key]
		old, hadColumns := before[key]
		if !tracked || !hadColumns || got.Rows != want.Rows+1 {
			continue
		}
		dbLabel := strings.TrimSuffix(key, ".encrypted_library_metadata")
		libraryID := strings.TrimPrefix(dbLabel, "encrypted:")
		planeDB := databases[dbLabel]
		catalogDB := databases["catalog"]
		if planeDB == nil || catalogDB == nil {
			continue
		}
		var markerCount int
		if err := planeDB.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM encrypted_library_metadata WHERE key = 'legacy_subscription_evacuation' AND value = 'pending'`,
		).Scan(&markerCount); err != nil {
			return err
		}
		if markerCount != 1 {
			continue
		}
		var subCount int
		if err := catalogDB.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM subscription WHERE library_id = ?`, libraryID,
		).Scan(&subCount); err != nil {
			return err
		}
		if subCount == 0 {
			return fmt.Errorf("%s kept pending evacuation marker without catalog subscriptions", key)
		}
		names := make([]string, len(old))
		for index, column := range old {
			names[index] = column.name
		}
		cols := quoteFixtureIdentifiers(names)
		query := "SELECT " + cols + ` FROM "encrypted_library_metadata" WHERE "key" <> 'legacy_subscription_evacuation' ORDER BY ` + cols //nolint:gosec // G202: columns are quoted schema names from the test fixture.
		rows, err := planeDB.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		filtered, err := fixtureRowsChecksum(rows)
		if err != nil {
			return err
		}
		if filtered != want {
			return fmt.Errorf("%s after excluding pending evacuation marker: got %+v, want %+v", key, filtered, want)
		}
		actual[key] = want
	}
	return nil
}

func fixtureTableChecksum(ctx context.Context, db *sql.DB, table, selected string, order []string) (fixtureTableExpectation, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+selected+" FROM "+quoteFixtureIdentifier(table)+" ORDER BY "+quoteFixtureIdentifiers(order)) //nolint:gosec // G202: table and columns are identifier-quoted names from the test fixture's local SQLite schema.
	if err != nil {
		return fixtureTableExpectation{}, err
	}
	return fixtureRowsChecksum(rows)
}

// fixtureHashedPairingCodes returns the checksum pairing_code has once its one
// plaintext code is replaced by its domain-separated SHA-256. The digest is computed here, not
// with the Store's own helper, so a change to that helper fails the drill.
func fixtureHashedPairingCodes(ctx context.Context, db *sql.DB, columns []fixtureSelectedColumn) (fixtureTableExpectation, error) {
	var count int
	var code string
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*), MAX(code) FROM pairing_code`).Scan(&count, &code); err != nil {
		return fixtureTableExpectation{}, err
	}
	if count != 1 {
		return fixtureTableExpectation{}, fmt.Errorf("corpus holds %d pairing codes, want 1: hashing may reorder rows", count)
	}
	digest := sha256.Sum256([]byte("beamfall:pairing-code:v1:" + code))
	selected := make([]string, len(columns))
	for index, column := range columns {
		selected[index] = quoteFixtureIdentifier(column.name)
		if column.name == "code" {
			selected[index] = "'" + hex.EncodeToString(digest[:]) + "'"
		}
	}
	return fixtureTableChecksum(ctx, db, "pairing_code", strings.Join(selected, ", "), []string{"code"})
}

func fixtureRowsChecksum(rows *sql.Rows) (fixtureTableExpectation, error) {
	columns, err := rows.Columns()
	if err != nil {
		return fixtureTableExpectation{}, errors.Join(err, rows.Close())
	}
	hash := sha256.New()
	count := 0
	for rows.Next() {
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for index := range values {
			dest[index] = &values[index]
		}
		if err := rows.Scan(dest...); err != nil {
			return fixtureTableExpectation{}, errors.Join(err, rows.Close())
		}
		for index, value := range values {
			// The corpora were recorded with modernc.org/sqlite 1.53, which scanned a zero-length
			// BLOB (X'') as a nil []byte that encodes as null; 1.64 scans it as an empty slice,
			// which encodes as "". Hash it as the corpora recorded it.
			if blob, ok := value.([]byte); ok && len(blob) == 0 {
				values[index] = []byte(nil)
			}
		}
		encoded, _ := json.Marshal(values)
		hash.Write(encoded)
		count++
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fixtureTableExpectation{}, err
	}
	return fixtureTableExpectation{Rows: count, Checksum: hex.EncodeToString(hash.Sum(nil))}, nil
}

func verifyFixtureExpectations(ctx context.Context, st *Store, expected fixtureExpectations) error {
	for database := range expected.SchemaVersions {
		if !strings.HasPrefix(database, "encrypted:") {
			continue
		}
		libraryID := LibraryID(strings.TrimPrefix(database, "encrypted:"))
		if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, copyEncryptedLibraryDBCipher{}); err != nil {
			return fmt.Errorf("unseal fixture library %s: %w", libraryID, err)
		}
	}
	actual, err := collectFixtureExpectations(ctx, st)
	if err != nil {
		return err
	}
	return compareFixtureExpectations(ctx, fixtureDatabases(st), actual, expected)
}

func compareFixtureExpectations(ctx context.Context, databases map[string]*sql.DB, actual, expected fixtureExpectations) error {
	if actual.SchemaFingerprint != expected.SchemaFingerprint {
		return fmt.Errorf("schema fingerprint got %s, want %s", actual.SchemaFingerprint, expected.SchemaFingerprint)
	}
	for database, want := range expected.SchemaVersions {
		if got := actual.SchemaVersions[database]; got != want {
			return fmt.Errorf("%s schema version got %d, want %d", database, got, want)
		}
	}
	if err := compareFixtureTables(actual.Tables, expected.Tables); err != nil {
		return err
	}
	for _, db := range databases {
		if err := assertFixtureDatabase(ctx, db); err != nil {
			return err
		}
	}
	return nil
}

func compareFixtureTables(actual, expected map[string]fixtureTableExpectation) error {
	for table, want := range expected {
		got, ok := actual[table]
		if !ok {
			return fmt.Errorf("%s missing after restore", table)
		}
		if got.Rows != want.Rows {
			return fmt.Errorf("%s row count got %d, want %d", table, got.Rows, want.Rows)
		}
		if got.Checksum != want.Checksum {
			return fmt.Errorf("%s checksum got %s, want %s", table, got.Checksum, want.Checksum)
		}
	}
	for table := range actual {
		if _, ok := expected[table]; !ok {
			return fmt.Errorf("%s unexpected after restore", table)
		}
	}
	return nil
}

func fixtureSchemaFingerprint(catalog, events, encrypted int) string {
	raw, _ := json.Marshal(struct {
		Catalog          int `json:"catalog"`
		Events           int `json:"events"`
		EncryptedLibrary int `json:"encryptedLibrary"`
	}{
		Catalog:          catalog,
		Events:           events,
		EncryptedLibrary: encrypted,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestNarrowAdditiveFixtureMigrationKeepsChecksumDiff(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, seed, migration, want string
		empty                       bool
	}{
		{name: "defaults", migration: "ALTER TABLE item ADD COLUMN lock INTEGER NOT NULL DEFAULT 0; ALTER TABLE item ADD COLUMN note TEXT; CREATE TABLE activity (id INTEGER PRIMARY KEY);"},
		{name: "added value", migration: "ALTER TABLE item ADD COLUMN lock INTEGER NOT NULL DEFAULT 0; UPDATE item SET lock = 1 WHERE id = 1;", want: "catalog.item.lock added by migration holds 1 non-default values"},
		{name: "old value", migration: "ALTER TABLE item ADD COLUMN note TEXT; UPDATE item SET title = 'changed' WHERE id = 1;", want: "catalog.item checksum"},
		{name: "collation", migration: "ALTER TABLE item ADD COLUMN mode TEXT COLLATE NOCASE NOT NULL DEFAULT 'off'; UPDATE item SET mode = 'OFF' WHERE id = 1;", want: "catalog.item.mode added by migration holds 1 non-default values"},
		{name: "generated", migration: "ALTER TABLE item ADD COLUMN upper TEXT AS (upper(title)); ALTER TABLE item ADD COLUMN note TEXT;", want: "catalog.item has generated columns"},
		{name: "empty reorder", empty: true, migration: "DROP TABLE item; CREATE TABLE item (title TEXT NOT NULL, id INTEGER PRIMARY KEY);", want: "catalog.item column 0 got title, want id"},
		{name: "empty generated drop", empty: true, seed: "ALTER TABLE item ADD COLUMN upper TEXT AS (upper(title));", migration: "ALTER TABLE item DROP COLUMN upper;", want: "catalog.item lost columns in migration"},
		{name: "empty replace", empty: true, migration: "ALTER TABLE item DROP COLUMN title; ALTER TABLE item ADD COLUMN name TEXT NOT NULL DEFAULT '';", want: "catalog.item column 1 got name, want title"},
		{name: "empty generated replace", empty: true, migration: "ALTER TABLE item DROP COLUMN title; ALTER TABLE item ADD COLUMN title TEXT AS ('x');", want: "catalog.item column 1 got title (generated), want title"},
		{name: "new rows", migration: "CREATE TABLE activity (id INTEGER PRIMARY KEY); INSERT INTO activity VALUES (1);", want: "catalog.activity created by migration holds 1 rows"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "catalog.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			seed := "CREATE TABLE item (id INTEGER PRIMARY KEY, title TEXT NOT NULL);"
			if !tc.empty {
				seed += " INSERT INTO item VALUES (1, 'a'), (2, 'b');"
			}
			seed += tc.seed
			if _, err := db.ExecContext(ctx, seed); err != nil {
				t.Fatal(err)
			}
			databases := map[string]*sql.DB{"catalog": db}
			before, err := collectFixtureDatabaseExpectations(ctx, databases)
			if err != nil {
				t.Fatal(err)
			}
			columns, err := fixtureSelectedColumns(ctx, db, "item")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, tc.migration); err != nil {
				t.Fatal(err)
			}
			after, err := collectFixtureDatabaseExpectations(ctx, databases)
			if err != nil {
				t.Fatal(err)
			}
			unchanged := maps.Clone(before.Tables)
			err = narrowAdditiveFixtureMigration(ctx, databases, map[string][]fixtureSelectedColumn{"catalog.item": columns}, after.Tables, unchanged, nil)
			if err == nil {
				err = compareFixtureTables(after.Tables, unchanged)
			}
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestNarrowAdditiveFixtureMigrationChecksDerivedRows(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, backfill, want string
	}{
		{name: "matching rows", backfill: "INSERT INTO library_download_root VALUES ('live', '/media/b'), ('live', '/media/a');"},
		{name: "wrong rows at the same count", backfill: "INSERT INTO library_download_root VALUES ('live', '/media/a'), ('locked', '/private');", want: "catalog.library_download_root backfill mismatch"},
		{name: "missing rows", want: "catalog.library_download_root backfill mismatch"},
		{name: "undeclared rows", backfill: "CREATE TABLE activity (id INTEGER PRIMARY KEY); INSERT INTO activity VALUES (1); INSERT INTO library_download_root VALUES ('live', '/media/a'), ('live', '/media/b');", want: "catalog.activity created by migration holds 1 rows"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "catalog.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.ExecContext(ctx, `
				CREATE TABLE library (id TEXT PRIMARY KEY, encrypted INTEGER NOT NULL);
				CREATE TABLE subscription (library_id TEXT NOT NULL, root TEXT NOT NULL);
				INSERT INTO library VALUES ('live', 0), ('locked', 1);
				INSERT INTO subscription VALUES ('live', '/media/a'), ('live', '/media/a'),
					('live', '/media/b'), ('live', ''), ('locked', '/private');
			`); err != nil {
				t.Fatal(err)
			}
			databases := map[string]*sql.DB{"catalog": db}
			before, err := collectFixtureDatabaseExpectations(ctx, databases)
			if err != nil {
				t.Fatal(err)
			}
			columns := map[string][]fixtureSelectedColumn{}
			for _, table := range []string{"library", "subscription"} {
				names, err := fixtureSelectedColumns(ctx, db, table)
				if err != nil {
					t.Fatal(err)
				}
				columns["catalog."+table] = names
			}
			if _, err := db.ExecContext(ctx, `
				CREATE TABLE library_download_root (
					library_id TEXT NOT NULL, root TEXT NOT NULL, PRIMARY KEY (library_id, root)
				) WITHOUT ROWID;
			`+tc.backfill); err != nil {
				t.Fatal(err)
			}
			after, err := collectFixtureDatabaseExpectations(ctx, databases)
			if err != nil {
				t.Fatal(err)
			}
			err = narrowAdditiveFixtureMigration(ctx, databases, columns, after.Tables, before.Tables, nil)
			if err == nil {
				err = compareFixtureTables(after.Tables, before.Tables)
			}
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// Preserve the historical full-row expectation. Verify it against the original
// snapshot first, then verify the session reset and pack generation bump.
// Continue to compare all columns across any subsequent migrations.
func verifyFixtureSessionReset(t *testing.T, ctx context.Context, opener SnapshotOpener, restoreDir, envelope string, expected fixtureExpectations) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	raw := filepath.Join(t.TempDir(), "original")
	must(opener.OpenDirectory(ctx, envelope, raw))
	old, err := openSQLiteReader(filepath.Join(raw, "catalog.db"))
	must(err)
	defer old.Close()
	fresh, err := openSQLiteReader(filepath.Join(restoreDir, "db", "catalog.db"))
	must(err)
	defer fresh.Close()
	const key = "catalog.auth_session"
	columns, err := tableColumnNames(ctx, old, "auth_session")
	must(err)
	original, err := fixtureTableChecksum(ctx, old, "auth_session", "*", columns)
	must(err)
	if original != expected.Tables[key] {
		t.Fatal("original session checksum differs from fixture")
	}
	before, err := checksumTable(ctx, old, "auth_session")
	must(err)
	after, err := checksumTable(ctx, fresh, "auth_session")
	must(err)
	if before != after {
		t.Fatal("durable session fields changed during restore")
	}
	if slices.Contains(columns, "reveal_generation") {
		must(checkRestoredSessions(ctx, old, fresh))
	} else {
		var active int
		must(fresh.QueryRowContext(ctx, "SELECT count(*) FROM auth_session WHERE revealed<>0 OR admin_until_ms IS NOT NULL").Scan(&active))
		if active != 0 {
			t.Fatal("legacy session retained temporary authority")
		}
	}
	updated, err := fixtureTableChecksum(ctx, fresh, "auth_session", "*", columns)
	must(err)
	expected.Tables[key] = updated
	verifyFixturePackReset(t, ctx, old, fresh, expected)
}

func verifyFixturePackReset(t *testing.T, ctx context.Context, old, fresh *sql.DB, expected fixtureExpectations) {
	t.Helper()
	const key = "catalog.offline_pack"
	want, ok := expected.Tables[key]
	if !ok {
		return
	}
	columns, err := tableColumnNames(ctx, old, "offline_pack")
	if err != nil {
		t.Fatal(err)
	}
	original, err := fixtureTableChecksum(ctx, old, "offline_pack", "*", columns)
	if err != nil || original != want {
		t.Fatalf("original offline_pack checksum: got %v, want %v: %v", original, want, err)
	}
	if !slices.Contains(columns, "rev_backup") {
		return
	}
	rows, err := expectedRestoredPackRows(ctx, old, fresh, columns)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := fixtureRowsChecksum(rows)
	if err != nil {
		t.Fatal(err)
	}
	expected.Tables[key] = updated
}
