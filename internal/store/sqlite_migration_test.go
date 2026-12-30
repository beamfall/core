package store

import (
	"context"
	"database/sql"
	"io/fs"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
)

func TestEmbeddedMigrationOrdinalsAreUnique(t *testing.T) {
	t.Parallel()
	if _, _, err := loadEmbeddedMigrations(); err != nil {
		t.Fatal(err)
	}
}

func TestCachedMigrationSetScansOnce(t *testing.T) {
	t.Parallel()
	migrations := &countingMigrationFS{MapFS: fstest.MapFS{
		"migrations/0001_first.sql": {Data: []byte("CREATE TABLE item (id INTEGER PRIMARY KEY);")},
	}}
	load := cachedMigrationSet(migrations, "migrations")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := load(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "catalog.db")
	backupDir := filepath.Join(t.TempDir(), "backups")
	for _, want := range []int{1, 0} {
		set, err := load()
		if err != nil {
			t.Fatal(err)
		}
		db, err := openSQLite(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		applied, migrateErr := set.migrate(ctx, slog.Default(), db, dbPath, "catalog", backupDir, backupDatabase)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if migrateErr != nil || applied != want {
			t.Fatalf("applied %d migrations with error %v, want %d with no error", applied, migrateErr, want)
		}
	}
	if got := migrations.readDirs.Load(); got != 1 {
		t.Fatalf("scanned the migration directory %d times, want one", got)
	}
}

type countingMigrationFS struct {
	fstest.MapFS
	readDirs atomic.Int32
}

func (fsys *countingMigrationFS) ReadDir(dir string) ([]fs.DirEntry, error) {
	fsys.readDirs.Add(1)
	return fsys.MapFS.ReadDir(dir)
}

func TestMigrateRejectsDuplicateOrdinals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "catalog.db")
	backupDir := filepath.Join(t.TempDir(), "backups")
	db, err := openSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	migrations := fstest.MapFS{
		"migrations/0001_first.sql":  {Data: []byte("CREATE TABLE migration_one (id INTEGER PRIMARY KEY);")},
		"migrations/0001_second.sql": {Data: []byte("CREATE TABLE migration_two (id INTEGER PRIMARY KEY);")},
	}
	err = migrate(ctx, slog.Default(), db, dbPath, "catalog", migrations, "migrations", backupDir)
	const want = `duplicate migration ordinal 0001 in migrations: "0001_first.sql" and "0001_second.sql"`
	if err == nil || err.Error() != want {
		t.Fatalf("migrate error = %v, want %q", err, want)
	}
	if version := migrationUserVersion(t, db); version != 0 {
		t.Fatalf("user_version = %d, want zero", version)
	}
}

func TestMigrateRejectsMalformedFilename(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "catalog.db")
	db, err := openSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	migrations := fstest.MapFS{
		"migrations/0146_first.sql":  {Data: []byte("CREATE TABLE migration_one (id INTEGER PRIMARY KEY);")},
		"migrations/0146-second.sql": {Data: []byte("CREATE TABLE migration_two (id INTEGER PRIMARY KEY);")},
	}
	err = migrate(ctx, slog.Default(), db, dbPath, "catalog", migrations, "migrations", filepath.Join(t.TempDir(), "backups"))
	const want = `malformed migration filename "0146-second.sql" in migrations: expected <ordinal>_<name>.sql`
	if err == nil || err.Error() != want {
		t.Fatalf("migrate error = %v, want %q", err, want)
	}
	if version := migrationUserVersion(t, db); version != 0 || tableExists(t, db, "schema_migrations") {
		t.Fatalf("malformed migration set changed the database (user_version = %d)", version)
	}
}

func TestMigrateUserVersionDoesNotRegressForOutOfOrderMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "catalog.db")
	backupDir := filepath.Join(t.TempDir(), "backups")
	initial := fstest.MapFS{
		"migrations/0001_initial.sql": {Data: []byte("CREATE TABLE migration_one (id INTEGER PRIMARY KEY);")},
		"migrations/0003_later.sql":   {Data: []byte("CREATE TABLE migration_three (id INTEGER PRIMARY KEY);")},
		"migrations/0004_latest.sql":  {Data: []byte("CREATE TABLE migration_four (id INTEGER PRIMARY KEY);")},
	}

	db, err := openSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, slog.Default(), db, dbPath, "catalog", initial, "migrations", backupDir); err != nil {
		t.Fatalf("initial migrate: %v", err)
	}
	before := migrationUserVersion(t, db)
	if before != 3 {
		t.Fatalf("initial user_version = %d, want 3", before)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	withEarlierMigration := fstest.MapFS{
		"migrations/0001_initial.sql": {Data: []byte("CREATE TABLE migration_one (id INTEGER PRIMARY KEY);")},
		"migrations/0002_earlier.sql": {Data: []byte("CREATE TABLE migration_two (id INTEGER PRIMARY KEY);")},
		"migrations/0003_later.sql":   {Data: []byte("CREATE TABLE migration_three (id INTEGER PRIMARY KEY);")},
		"migrations/0004_latest.sql":  {Data: []byte("CREATE TABLE migration_four (id INTEGER PRIMARY KEY);")},
	}
	db, err = openSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, slog.Default(), db, dbPath, "catalog", withEarlierMigration, "migrations", backupDir); err != nil {
		t.Fatalf("migrate with earlier file: %v", err)
	}

	after := migrationUserVersion(t, db)
	if after < before {
		t.Fatalf("user_version regressed from %d to %d", before, after)
	}
	if after != 4 {
		t.Fatalf("user_version = %d, want applied-file count 4", after)
	}
	var recorded int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations WHERE name = ?", "0002_earlier.sql").Scan(&recorded); err != nil {
		t.Fatal(err)
	}
	if recorded != 1 {
		t.Fatalf("0002_earlier.sql records = %d, want 1", recorded)
	}
}

func TestMigrateUserVersionUnchangedForInOrderMigrations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "catalog.db")
	backupDir := filepath.Join(t.TempDir(), "backups")
	db, err := openSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	initial := fstest.MapFS{
		"migrations/0001_initial.sql": {Data: []byte("CREATE TABLE migration_one (id INTEGER PRIMARY KEY);")},
		"migrations/0002_second.sql":  {Data: []byte("CREATE TABLE migration_two (id INTEGER PRIMARY KEY);")},
	}
	if err := migrate(ctx, slog.Default(), db, dbPath, "catalog", initial, "migrations", backupDir); err != nil {
		t.Fatalf("initial migrate: %v", err)
	}
	if version := migrationUserVersion(t, db); version != 2 {
		t.Fatalf("initial user_version = %d, want 2", version)
	}

	withNextMigration := fstest.MapFS{
		"migrations/0001_initial.sql": {Data: []byte("CREATE TABLE migration_one (id INTEGER PRIMARY KEY);")},
		"migrations/0002_second.sql":  {Data: []byte("CREATE TABLE migration_two (id INTEGER PRIMARY KEY);")},
		"migrations/0003_third.sql":   {Data: []byte("CREATE TABLE migration_three (id INTEGER PRIMARY KEY);")},
	}
	if err := migrate(ctx, slog.Default(), db, dbPath, "catalog", withNextMigration, "migrations", backupDir); err != nil {
		t.Fatalf("migrate with next file: %v", err)
	}
	if version := migrationUserVersion(t, db); version != 3 {
		t.Fatalf("user_version = %d, want 3", version)
	}
}

func TestMigrateReportsRecordedMigrationMissingFromFilesystem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "catalog.db")
	backupDir := filepath.Join(t.TempDir(), "backups")
	db, err := openSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	initial := fstest.MapFS{
		"migrations/0001_initial.sql": {Data: []byte("CREATE TABLE migration_one (id INTEGER PRIMARY KEY);")},
		"migrations/0002_second.sql":  {Data: []byte("CREATE TABLE migration_two (id INTEGER PRIMARY KEY);")},
	}
	if err := migrate(ctx, slog.Default(), db, dbPath, "catalog", initial, "migrations", backupDir); err != nil {
		t.Fatalf("initial migrate: %v", err)
	}

	missingRecordedFile := fstest.MapFS{
		"migrations/0001_initial.sql": {Data: []byte("CREATE TABLE migration_one (id INTEGER PRIMARY KEY);")},
	}
	err = migrate(ctx, slog.Default(), db, dbPath, "catalog", missingRecordedFile, "migrations", backupDir)
	if err == nil {
		t.Fatal("migrate accepted a recorded migration missing from the filesystem")
	}
	const want = "catalog recorded migration 0002_second.sql is missing from the migration filesystem; migration files are append-only"
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

// migrate loads a fixture filesystem anew so each test can provide its own
// migration set without using the immutable embedded caches.
func migrate(ctx context.Context, logger *slog.Logger, db *sql.DB, dbPath, name string, migrations fs.FS, dir, backupDir string) error {
	set, err := loadMigrationSet(migrations, dir)
	if err != nil {
		return err
	}
	_, err = set.migrate(ctx, logger, db, dbPath, name, backupDir, backupDatabase)
	return err
}

func migrationUserVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	version, err := userVersion(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	return version
}
