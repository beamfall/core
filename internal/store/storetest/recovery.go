package storetest

import (
	"database/sql"
	"path/filepath"
	"testing"
)

const profileDeleteKey = "privacy.profile-delete:profile-default"

// PlantProfileDelete records a deletion interrupted after the catalog intent,
// for tests that exercise recovery through other packages.
func PlantProfileDelete(t *testing.T, dataDir string) {
	t.Helper()
	db := recoveryCatalog(t, dataDir)
	defer db.Close()
	if _, err := db.Exec(`
		INSERT INTO server_config(key, value, updated_at_ms) VALUES (?, ?, 1)
	`, profileDeleteKey, `{
		"operationID":"owner-recovery-test", "profileID":"profile-default", "phase":"intent",
		"activity":{"OperationID":"owner-recovery-test","ProfileID":"profile-default",
			"Action":"mydata.delete","OccurredAt":"2026-01-01T00:00:00Z","TargetType":"all"}
	}`); err != nil {
		t.Fatal(err)
	}
	if !ProfileDeletePending(t, dataDir) {
		t.Fatal("expected a pending Profile deletion")
	}
}

func ProfileDeletePending(t *testing.T, dataDir string) bool {
	t.Helper()
	db := recoveryCatalog(t, dataDir)
	defer db.Close()
	var pending bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM server_config WHERE key = ?)`, profileDeleteKey).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	return pending
}

func recoveryCatalog(t *testing.T, dataDir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dataDir, "db", "catalog.db")+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// ExecCatalog runs one statement against dataDir's catalog.
func ExecCatalog(t *testing.T, dataDir, statement string) {
	t.Helper()
	db := recoveryCatalog(t, dataDir)
	defer db.Close()
	if _, err := db.Exec(statement); err != nil {
		t.Fatal(err)
	}
}

// CountCatalog returns the single number query selects from dataDir's catalog.
func CountCatalog(t *testing.T, dataDir, query string) int {
	t.Helper()
	db := recoveryCatalog(t, dataDir)
	defer db.Close()
	var count int
	if err := db.QueryRow(query).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}
