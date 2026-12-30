package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestQuickCheckTimeoutIsNotCorruption: the startup check is time-bounded, and
// running out of budget must not brick boot by reporting a healthy database
// as corrupt (CORE-0483).
func TestQuickCheckTimeoutIsNotCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "healthy.db")
	db, err := openSQLite(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatalf("create: %v", err)
	}
	old := sqliteQuickCheckTimeout
	sqliteQuickCheckTimeout = time.Nanosecond
	t.Cleanup(func() { sqliteQuickCheckTimeout = old })
	if err := newSQLiteHealth(t.TempDir(), nil).checkIntegrity(context.Background(), db, "catalog", path); err != nil {
		t.Fatalf("timed-out quick_check reported %v, want nil (skipped)", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := newSQLiteHealth(t.TempDir(), nil).checkIntegrity(cancelled, db, "catalog", path); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled boot = %v, want context.Canceled (not corruption)", err)
	}
}

// TestRuntimeCorruptionLatchesHealthAndRefusesWrites corrupts a table of an
// open store's catalog, then reads it: the SQLITE_CORRUPT error must latch
// the store's health, Ready must report it, every writer statement must be
// refused, and the damaged file must stay in place with restore guidance that
// names the newest local backup (CORE-0483).
func TestRuntimeCorruptionLatchesHealthAndRefusesWrites(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := Open(ctx, dataDir, Options{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	if err := st.Ready(ctx); err != nil {
		t.Fatalf("fresh store not ready: %v", err)
	}
	// A newest backup to restore from: a pre-migration session snapshot.
	sessionDir := filepath.Join(dataDir, "backups", "pre-migration", "session-probe")
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"type":"pre-migration","sessionId":"probe","createdAt":"` + time.Now().UTC().Format(time.RFC3339Nano) + `"}`
	if err := os.WriteFile(filepath.Join(sessionDir, backupManifestBasename), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	// Lay a probe table at the tail of a freelist-free file, then smash its
	// pages on disk so only that table is damaged.
	var pageSize, pagesBefore int64
	for _, stmt := range []string{"VACUUM"} {
		if _, err := st.catalogW.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := st.catalogW.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
		t.Fatal(err)
	}
	if err := st.catalogW.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pagesBefore); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `CREATE TABLE corruption_probe (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 400; i++ {
		if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO corruption_probe(v) VALUES (?)`, strings.Repeat("x", 64)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.catalogW.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	catalogPath := filepath.Join(dataDir, "db", "catalog.db")
	f, err := os.OpenFile(catalogPath, os.O_RDWR, 0o600) // #nosec G304 -- test temp dir
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	garbage := []byte(strings.Repeat("\xff", int(info.Size()-pagesBefore*pageSize)))
	if len(garbage) == 0 {
		t.Fatal("probe table added no pages")
	}
	if _, err := f.WriteAt(garbage, pagesBefore*pageSize); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	if st.Corruption() != nil {
		t.Fatal("health latched before any corrupt read")
	}
	rows, err := st.catalogR.QueryContext(ctx, `SELECT v FROM corruption_probe`)
	if err == nil {
		for rows.Next() {
		}
		err = rows.Err()
		_ = rows.Close()
	}
	if !isSQLiteCorruption(err) {
		t.Fatalf("read of smashed table = %v, want SQLITE_CORRUPT", err)
	}

	corrupt := st.Corruption()
	if corrupt == nil || corrupt.Name != "catalog" || corrupt.Path != catalogPath {
		t.Fatalf("Corruption() = %+v, want catalog at %s", corrupt, catalogPath)
	}
	var readyErr *DatabaseCorruptedError
	if err := st.Ready(ctx); !errors.As(err, &readyErr) {
		t.Fatalf("Ready = %v, want *DatabaseCorruptedError", err)
	}
	wantManifest := filepath.Join(sessionDir, backupManifestBasename)
	if corrupt.NewestBackup != wantManifest || !strings.Contains(corrupt.Error(), "--rollback-manifest "+wantManifest) {
		t.Fatalf("restore guidance = %q, want newest backup %s", corrupt.Error(), wantManifest)
	}
	// Writes are refused on both writers, through every statement path.
	for name, err := range map[string]error{
		"catalog exec": execErr(st.catalogW.ExecContext(ctx, `CREATE TABLE after_corruption (id INTEGER)`)),
		"events exec":  execErr(st.eventsW.ExecContext(ctx, `CREATE TABLE after_corruption (id INTEGER)`)),
		"catalog tx":   txErr(st.catalogW.BeginTx(ctx, nil)),
	} {
		var refused *DatabaseCorruptedError
		if !errors.As(err, &refused) {
			t.Fatalf("%s after corruption = %v, want refusal", name, err)
		}
	}
	// Reads of undamaged tables keep working, and nothing was moved or deleted.
	var applied int
	if err := st.eventsR.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&applied); err != nil || applied == 0 {
		t.Fatalf("events read after corruption = %d, %v", applied, err)
	}
	if _, err := os.Stat(catalogPath); err != nil {
		t.Fatalf("corrupt catalog not left in place: %v", err)
	}
}

func execErr(_ any, err error) error { return err }

func txErr(tx interface{ Rollback() error }, err error) error {
	if err == nil {
		_ = tx.Rollback()
	}
	return err
}
