package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	artworkTestMedia   MediaID   = "media-alpha"
	artworkTestLibrary LibraryID = "library-local"
	artworkTestSlot              = "poster"
	artworkTestURL               = "https://images.example.test/picked.jpg"
)

func TestArtworkPublicationRollsBackAfterAuditCommitFailure(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	// The audit insert succeeds and COMMIT fails the deferred constraint.
	for _, stmt := range []string{
		`CREATE TEMP TABLE pin_fault_parent (id INTEGER PRIMARY KEY)`,
		`CREATE TEMP TABLE pin_fault_child (parent INTEGER REFERENCES pin_fault_parent(id) DEFERRABLE INITIALLY DEFERRED)`,
		`CREATE TEMP TRIGGER pin_fault AFTER INSERT ON main.activity_entry WHEN NEW.action = 'artwork.pin'
		 BEGIN INSERT INTO pin_fault_child VALUES (1); END`,
	} {
		if _, err := st.eventsW.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO media_field_provenance(media_id, field, source, parser_owned)
		VALUES (?, ?, ?, ?)`, artworkTestMedia, ArtworkLockField(artworkTestSlot), MutationSourceScan, parserOwnedProbe); err != nil {
		t.Fatal(err)
	}
	filter := LibraryFilter{AllLibraries: true}
	var installed, rolledBack bool
	err := st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
		MediaID: artworkTestMedia, Slot: artworkTestSlot, SourceURL: artworkTestURL, Filter: &filter,
		WithArtworkLock: func(run func() error) error { return run() },
		ApplyArtwork: func() (func() error, error) {
			installed = true
			return func() error { rolledBack = true; return nil }, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") || !installed || !rolledBack {
		t.Fatalf("expected a failed audit commit and artwork rollback: installed=%t rollback=%t err=%v", installed, rolledBack, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, st.dataDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	assertArtworkPinRolledBack(t, reopened)
	var source MutationSource
	var parserOwned int
	err = reopened.catalogR.QueryRowContext(ctx, `SELECT source, parser_owned FROM media_field_provenance
		WHERE media_id = ? AND field = ?`, artworkTestMedia, ArtworkLockField(artworkTestSlot)).Scan(&source, &parserOwned)
	if err != nil || source != MutationSourceScan || parserOwned != parserOwnedProbe {
		t.Fatalf("audit rollback lost the prior provenance: %q/%d, %v", source, parserOwned, err)
	}
}

func assertArtworkPinRolledBack(t *testing.T, st *Store) {
	t.Helper()
	ctx := t.Context()
	filter := LibraryFilter{AllLibraries: true}
	candidates, err := st.ArtworkCandidates(ctx, artworkTestMedia, artworkTestSlot, filter)
	if err != nil || len(candidates) != 0 || posterLocked(t, st) {
		t.Fatalf("failed pin committed a candidate or lock: %+v, %v", candidates, err)
	}
	var count int
	if err := st.eventsR.QueryRowContext(ctx, `SELECT count(*) FROM activity_entry WHERE action = ?`, ActivityArtworkPin).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed pin audit count = %d, %v", count, err)
	}
	if err := st.catalogR.QueryRowContext(ctx, `SELECT count(*) FROM server_config WHERE key GLOB 'artwork.*:*'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed pin left a publication record: %d, %v", count, err)
	}
}

type inspectArtworkBackupSealer struct {
	SnapshotSealer
}

func (s inspectArtworkBackupSealer) SealDirectory(ctx context.Context, sourceDir, envelopePath string) (string, error) {
	root, err := os.OpenRoot(sourceDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, path := range []string{"operational/artwork-publications", "operational/artwork", "operational/cache", "artwork"} {
		if _, err := root.Stat(path); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("destination staging contains artwork files")
		}
	}
	return s.SnapshotSealer.SealDirectory(ctx, sourceDir, envelopePath)
}

func TestBackupWaitsForArtworkPublicationAndRestoresSettledState(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	installBackupTestSealer(st, st.dataDir)
	st.SetSnapshotSealer(inspectArtworkBackupSealer{st.snapshotSealer})
	// An orphan left by an earlier process must never travel to the backup
	// destination during plaintext assembly.
	orphan := filepath.Join(st.dataDir, "artwork-publications", "orphan")
	if err := os.MkdirAll(filepath.Dir(orphan), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphan, []byte("unreferenced image bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(st.dataDir, "artwork-backup")
	reached, release := make(chan struct{}), make(chan struct{})
	applyDone := make(chan error, 1)
	fault := errors.New("injected artwork publication failure")
	filter := LibraryFilter{AllLibraries: true}
	go func() {
		applyDone <- st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
			MediaID: artworkTestMedia, Slot: artworkTestSlot, SourceURL: artworkTestURL, Filter: &filter,
			WithArtworkLock: func(run func() error) error { return run() },
			ApplyArtwork: func() (func() error, error) {
				close(reached)
				<-release
				return nil, fault
			},
		})
	}()
	select {
	case <-reached:
	case err := <-applyDone:
		t.Fatalf("pin did not reach publication: %v", err)
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("pin did not start")
	}
	type backupOutcome struct {
		result BackupResult
		err    error
	}
	backupDone := make(chan backupOutcome, 1)
	go func() {
		result, err := st.Backup(ctx, dest)
		backupDone <- backupOutcome{result, err}
	}()
	select {
	case outcome := <-backupDone:
		close(release)
		t.Fatalf("backup crossed an unsettled publication: %v", outcome.err)
	case <-time.After(25 * time.Millisecond):
	}
	close(release)
	if err := <-applyDone; !errors.Is(err, fault) {
		t.Fatalf("pin error = %v", err)
	}
	outcome := <-backupDone
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	opener, _ := bootstrapBackupTestCredentials(t, st.dataDir, time.Now())
	restoredDir := filepath.Join(t.TempDir(), "clean-restore")
	if _, err := RestoreBackupWithOptions(ctx, outcome.result.Envelope, restoredDir, RestoreOptions{SnapshotOpener: opener}); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(ctx, restoredDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	assertArtworkPinRolledBack(t, restored)
	if _, err := os.Stat(filepath.Join(restoredDir, "artwork-publications")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restored backup includes a publication stage: %v", err)
	}
}

func TestOpenRejectsObsoleteArtworkPublicationState(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO server_config(key, value, updated_at_ms)
		VALUES ('artwork.publication:legacy', '{"Data":"legacy plaintext"}', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, st.dataDir, Options{})
	if reopened != nil {
		_ = reopened.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "unfinished artwork from a development build") {
		t.Fatalf("opened a catalog with obsolete artwork publication state: %v", err)
	}
}

func TestSealWithoutArtworkScrubDoesNotWaitForSharedCatalogReader(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, migratedDataDir(t), Options{EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cipher := copyEncryptedLibraryDBCipher{}
	if err := st.UnsealEncryptedLibraryDB(ctx, artworkTestLibrary, cipher); err != nil {
		t.Fatal(err)
	}
	read := holdArtworkTestCatalogSnapshot(t, st)
	if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO server_config(key, value, updated_at_ms) VALUES ('unrelated', 'changed', 0)`); err != nil {
		t.Fatal(err)
	}
	var busy, frames, checkpointed int
	if err := st.catalogW.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &checkpointed); err != nil || busy == 0 {
		t.Fatalf("fixture did not block the shared WAL checkpoint: busy=%d, %v", busy, err)
	}
	if err := st.SealEncryptedLibraryDB(ctx, artworkTestLibrary, cipher); err != nil {
		t.Fatalf("seal waited for an unrelated shared catalog reader: %v", err)
	}
	if st.EncryptedLibraryDBRegistered(artworkTestLibrary) {
		t.Fatal("seal left the private database registered")
	}
	if err := read.Rollback(); err != nil {
		t.Fatal(err)
	}
}

func holdArtworkTestCatalogSnapshot(t *testing.T, st *Store) *sql.Tx {
	t.Helper()
	ctx := t.Context()
	if _, err := st.catalogW.ExecContext(ctx, `PRAGMA busy_timeout = 1`); err != nil {
		t.Fatal(err)
	}
	read, err := st.catalogR.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = read.Rollback() })
	var count int
	if err := read.QueryRowContext(ctx, `SELECT count(*) FROM server_config`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return read
}
