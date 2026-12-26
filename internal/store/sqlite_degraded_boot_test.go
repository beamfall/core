package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// layTailProbeTable vacuums db and appends a probe table at the tail of the
// freelist-free file, checkpointed into the main file. It returns the byte
// offset where the probe table's pages begin.
func layTailProbeTable(t *testing.T, ctx context.Context, db *sql.DB) int64 {
	t.Helper()
	var pageSize, pagesBefore int64
	// The schema row is written before the pages are counted, so only the
	// probe's rows land past the offset whatever size the schema is.
	if _, err := db.ExecContext(ctx, `CREATE TABLE corruption_probe (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "VACUUM"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pagesBefore); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 400; i++ {
		if _, err := db.ExecContext(ctx, `INSERT INTO corruption_probe(v) VALUES (?)`, strings.Repeat("x", 64)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	return pagesBefore * pageSize
}

// smashFrom overwrites path from offset to its end with 0xff.
func smashFrom(t *testing.T, path string, offset int64) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0o600) // #nosec G304 -- test temp dir
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() <= offset {
		t.Fatal("probe table added no pages")
	}
	if _, err := f.WriteAt(bytes.Repeat([]byte{0xff}, int(info.Size()-offset)), offset); err != nil {
		t.Fatal(err)
	}
}

func preMigrationSessions(t *testing.T, dataDir string) int {
	t.Helper()
	entries, err := os.ReadDir(preMigrationSnapshotDir(dataDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return len(entries)
}

func fileSum(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- test temp dir
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

// TestDegradedBootLatchesStartupCorruptionWithoutMigrating: a catalog that is
// already corrupt at startup must not fail OpenOwner when the server asks for
// a degraded boot. The store opens latched, Ready reports the corruption,
// writes are refused, and no migration runs against the damaged file, even
// one that is pending (CORE-0483). Without the option Open still refuses.
func TestDegradedBootLatchesStartupCorruptionWithoutMigrating(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := Open(ctx, dataDir, Options{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	offset := layTailProbeTable(t, ctx, st.catalogW)
	// Leave one catalog migration pending so a migrate would write.
	if _, err := st.catalogW.ExecContext(ctx, `DELETE FROM schema_migrations WHERE rowid = (SELECT MAX(rowid) FROM schema_migrations)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	catalogPath := filepath.Join(dataDir, "db", "catalog.db")
	smashFrom(t, catalogPath, offset)
	before := fileSum(t, catalogPath)
	sessionsBefore := preMigrationSessions(t, dataDir)

	var refused *DatabaseCorruptedError
	if _, err := Open(ctx, dataDir, Options{}); !errors.As(err, &refused) {
		t.Fatalf("Open without degraded boot = %v, want *DatabaseCorruptedError", err)
	}

	st, err = OpenOwner(ctx, dataDir, Options{BootDegradedOnCorruption: true})
	if err != nil {
		t.Fatalf("degraded OpenOwner = %v, want a latched store", err)
	}
	defer st.Close()
	if c := st.Corruption(); c == nil || c.Name != "catalog" || c.Path != catalogPath {
		t.Fatalf("Corruption() = %+v, want catalog at %s", c, catalogPath)
	}
	var readyErr *DatabaseCorruptedError
	if err := st.Ready(ctx); !errors.As(err, &readyErr) {
		t.Fatalf("Ready = %v, want *DatabaseCorruptedError", err)
	}
	for name, db := range map[string]*sql.DB{"catalog": st.catalogW, "events": st.eventsW} {
		if _, err := db.ExecContext(ctx, `CREATE TABLE after_corruption (id INTEGER)`); !errors.As(err, &refused) {
			t.Fatalf("%s write on degraded boot = %v, want refusal", name, err)
		}
	}
	if got := preMigrationSessions(t, dataDir); got != sessionsBefore {
		t.Fatalf("degraded boot started a migration session: %d sessions, had %d", got, sessionsBefore)
	}
	if fileSum(t, catalogPath) != before {
		t.Fatal("degraded boot changed the corrupt catalog file")
	}
}

// TestEncryptedLibraryCorruptionLatchesStoreHealth: an unsealed encrypted
// library database feeds the same latch as the catalog and events databases
// (CORE-0483).
func TestEncryptedLibraryCorruptionLatchesStoreHealth(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	libraryID := LibraryID("library-enc")
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatalf("UnsealEncryptedLibraryDB: %v", err)
	}
	db := st.encryptedDBs[libraryID]
	smashFrom(t, db.workingPath, layTailProbeTable(t, ctx, db.writer))

	rows, err := db.reader.QueryContext(ctx, `SELECT v FROM corruption_probe`)
	if err == nil {
		for rows.Next() {
		}
		err = rows.Err()
		_ = rows.Close()
	}
	if !isSQLiteCorruption(err) {
		t.Fatalf("read of smashed table = %v, want SQLITE_CORRUPT", err)
	}
	if c := st.Corruption(); c == nil || c.Name != "encrypted-library "+string(libraryID) {
		t.Fatalf("Corruption() = %+v, want the encrypted library", c)
	}
	var refused *DatabaseCorruptedError
	if _, err := st.catalogW.ExecContext(ctx, `CREATE TABLE after_corruption (id INTEGER)`); !errors.As(err, &refused) {
		t.Fatalf("catalog write after encrypted corruption = %v, want refusal", err)
	}
	if _, err := db.writer.ExecContext(ctx, `CREATE TABLE after_corruption (id INTEGER)`); !errors.As(err, &refused) {
		t.Fatalf("encrypted write after corruption = %v, want refusal", err)
	}
}
