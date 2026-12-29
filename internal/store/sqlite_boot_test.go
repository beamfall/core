package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenSQLiteWriterSetsWALDurabilityPolicy(t *testing.T) {
	t.Parallel()
	db, err := openSQLiteWriter(filepath.Join(t.TempDir(), "policy.db"))
	if err != nil {
		t.Fatalf("open writer: %v", err)
	}
	defer db.Close()

	var synchronous int
	if err := db.QueryRow("PRAGMA synchronous").Scan(&synchronous); err != nil {
		t.Fatalf("synchronous: %v", err)
	}
	if synchronous != 2 {
		t.Fatalf("synchronous = %d, want FULL (2)", synchronous)
	}

	var autoCheckpoint int
	if err := db.QueryRow("PRAGMA wal_autocheckpoint").Scan(&autoCheckpoint); err != nil {
		t.Fatalf("wal_autocheckpoint: %v", err)
	}
	if autoCheckpoint != 1000 {
		t.Fatalf("wal_autocheckpoint = %d, want 1000", autoCheckpoint)
	}

	var journalLimit int64
	if err := db.QueryRow("PRAGMA journal_size_limit").Scan(&journalLimit); err != nil {
		t.Fatalf("journal_size_limit: %v", err)
	}
	if journalLimit != 67108864 {
		t.Fatalf("journal_size_limit = %d, want 67108864", journalLimit)
	}
}

func TestStoreCloseCheckpointsWALAndTruncates(t *testing.T) {
	t.Parallel()
	dir := migratedDataDir(t)
	ctx := context.Background()
	st, err := Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO library(id, title, plugin_id, is_restricted) VALUES ('lib-wal', 'WAL Test', NULL, 0)`); err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Store.Close: %v", err)
	}
	for _, walName := range []string{"catalog.db-wal", "events.db-wal"} {
		info, err := os.Stat(filepath.Join(dir, "db", walName))
		if err == nil && info.Size() != 0 {
			t.Fatalf("%s size = %d after Store.Close(), want 0", walName, info.Size())
		}
	}
}

func TestOpenCleansInterruptedRestoreTempDirs(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	dataDir := filepath.Join(parent, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	staleDirs := []string{
		filepath.Join(dataDir, ".rollback-db-123"),
		filepath.Join(parent, ".data.restore-456"),
		filepath.Join(parent, ".data.decrypt-789"),
	}
	keepDir := filepath.Join(parent, ".other.restore-999")
	for _, d := range append(staleDirs, keepDir) {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "marker"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	st, err := OpenOwner(context.Background(), dataDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, d := range staleDirs {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Fatalf("interrupted restore temp dir %s survived Open: %v", d, err)
		}
	}
	if _, err := os.Stat(keepDir); err != nil {
		t.Fatalf("unrelated dir %s was removed: %v", keepDir, err)
	}
}
