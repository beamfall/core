package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// fixtureHistoryTokenChecksum restores a corpus's own envelope and hashes the
// restored events.history_token rows through the shared projection, the same
// way the drill does before migration.
func fixtureHistoryTokenChecksum(ctx context.Context, t *testing.T, fixtureDir string) fixtureTableExpectation {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fixtureDir, "fixture.json")) //nolint:gosec // G304: fixtureDir comes from the committed corpus listing.
	if err != nil {
		t.Fatal(err)
	}
	var descriptor fixtureDescriptor
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		t.Fatal(err)
	}
	restoreDir := filepath.Join(t.TempDir(), "restored")
	envelope := filepath.Join(fixtureDir, filepath.FromSlash(descriptor.Envelope))
	opener := backupTestOpenerFromDisplay(t, descriptor.SyntheticKey)
	if _, err := RestoreBackupWithOptions(ctx, envelope, restoreDir, RestoreOptions{SnapshotOpener: opener}); err != nil {
		t.Fatalf("restore fixture: %v", err)
	}
	db, err := openSQLiteReader(filepath.Join(restoreDir, "db", "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	got, err := fixtureTableChecksum(ctx, db, "history_token", fixtureHistoryTokenProjection, []string{"owner_id"})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestBackupFixtureCorporaRecordProjectedHistoryToken keeps every corpus that
// records an events.history_token expectation on the projection the drill
// compares (CORE-3628). A corpus recorded with the old full-row hash fails the
// release-mode drill before migration (CORE-4488).
func TestBackupFixtureCorporaRecordProjectedHistoryToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	descriptors, err := filepath.Glob(filepath.Join("..", "..", "testing", "backup-fixtures", "*", "fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(descriptors) == 0 {
		t.Fatal("backup fixture corpus is empty")
	}
	for _, descriptor := range descriptors {
		fixtureDir := filepath.Dir(descriptor)
		t.Run(filepath.Base(fixtureDir), func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(fixtureDir, "expectations.json")) //nolint:gosec // G304: fixtureDir comes from the committed corpus listing.
			if err != nil {
				t.Fatal(err)
			}
			var expected fixtureExpectations
			if err := json.Unmarshal(raw, &expected); err != nil {
				t.Fatal(err)
			}
			recorded, ok := expected.Tables["events.history_token"]
			if !ok {
				t.Skip("corpus predates events.history_token")
			}
			if got := fixtureHistoryTokenChecksum(ctx, t, fixtureDir); got != recorded {
				t.Fatalf("events.history_token recorded %+v, projection of the corpus's own backup is %+v", recorded, got)
			}
		})
	}
}
