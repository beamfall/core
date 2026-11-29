package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
		ApplyArtwork: func(operation ArtworkFileOperation) (ArtworkFileSettle, error) {
			installed = true
			return func(committed bool) error { rolledBack = !committed; return nil }, nil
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
			ApplyArtwork: func(operation ArtworkFileOperation) (ArtworkFileSettle, error) {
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

func TestManualArtworkRestartAtCatalogCommit(t *testing.T) {
	const priorSource = "https://images.example.test/prior.jpg"
	const crashExit = 17
	ctx := t.Context()
	if boundary := os.Getenv("CORE_3164_PIN_BOUNDARY"); boundary != "" {
		st, err := Open(ctx, os.Getenv("CORE_3164_PIN_DATA"), Options{})
		if err != nil {
			t.Fatal(err)
		}
		apply := restartArtworkPick(st.dataDir, artworkTestURL, "replacement image")
		err = st.applyArtworkCandidate(ctx, apply, 0, func(tx *sql.Tx) error {
			if strings.HasPrefix(boundary, "after") {
				if err := tx.Commit(); err != nil {
					return err
				}
			}
			os.Exit(crashExit)
			return nil
		})
		t.Fatalf("did not reach the %s-commit boundary: %v", boundary, err)
	}

	for _, boundary := range []string{"before", "after", "after-revert"} {
		t.Run(boundary, func(t *testing.T) {
			st := openSeeded(t)
			dir := st.dataDir
			if err := st.ApplyArtworkCandidate(ctx, restartArtworkPick(dir, priorSource, "prior image")); err != nil {
				t.Fatal(err)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestManualArtworkRestartAtCatalogCommit$") //nolint:gosec // G204: same test binary with fixed arguments.
			cmd.Env = append(os.Environ(), "CORE_3164_PIN_BOUNDARY="+boundary, "CORE_3164_PIN_DATA="+dir)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != crashExit {
				t.Fatalf("pin did not reach the injected exit: %v\n%s", err, output)
			}
			owner := filepath.Join(dir, "artwork", string(artworkTestMedia))
			path := filepath.Join(owner, "poster.jpg")
			assertRestartArtworkBytes(t, path, "replacement image")
			if !ArtworkUndoPending(owner) {
				t.Fatal("process replaced artwork without a durable undo")
			}
			events, err := openSQLiteReader(filepath.Join(dir, "db", "events.db"))
			if err != nil {
				t.Fatal(err)
			}
			var count int
			err = events.QueryRowContext(ctx, `SELECT count(*) FROM activity_entry WHERE action = ?`, ActivityArtworkPin).Scan(&count)
			_ = events.Close()
			if err != nil || count != 1 {
				t.Fatalf("fault did not leave only the prior audit: %d, %v", count, err)
			}

			wantSource, wantBytes, wantCount := priorSource, "prior image", 1
			if boundary == "after" {
				wantSource, wantBytes, wantCount = artworkTestURL, "replacement image", 2
			}
			if boundary == "after-revert" {
				// Model a revert that cleared the catalog selection while
				// its file writer was blocked by the unfinished journal.
				catalog, err := openSQLiteWriter(filepath.Join(dir, "db", "catalog.db"))
				if err != nil {
					t.Fatal(err)
				}
				_, err = catalog.ExecContext(ctx, `UPDATE artwork_candidate SET applied = 0 WHERE media_id = ? AND slot = ?`, artworkTestMedia, artworkTestSlot)
				_ = catalog.Close()
				if err != nil {
					t.Fatal(err)
				}
				wantSource, wantCount = "", 2
			}
			for range 2 {
				reopened, err := Open(ctx, dir, Options{})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = reopened.Close() })
				if wantSource != "" {
					assertRestartArtworkBytes(t, path, wantBytes)
				} else if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("restart exposed superseded artwork: %v", err)
				}
				if ArtworkUndoPending(owner) {
					t.Fatal("restart left the slot unsettled")
				}
				candidates, err := reopened.ArtworkCandidates(ctx, artworkTestMedia, artworkTestSlot, LibraryFilter{AllLibraries: true})
				if err != nil {
					t.Fatal(err)
				}
				var applied []string
				for _, candidate := range candidates {
					if candidate.Applied {
						applied = append(applied, candidate.SourceURL)
					}
				}
				var wantApplied []string
				if wantSource != "" {
					wantApplied = []string{wantSource}
				}
				if !slices.Equal(applied, wantApplied) {
					t.Fatalf("applied candidates = %v, want %q", applied, wantSource)
				}
				err = reopened.eventsR.QueryRowContext(ctx, `SELECT count(*) FROM activity_entry WHERE action = ?`, ActivityArtworkPin).Scan(&count)
				if err != nil || count != wantCount {
					t.Fatalf("audit count = %d, %v, want %d", count, err, wantCount)
				}
				if err := reopened.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func restartArtworkPick(dataDir, source, data string) ArtworkCandidateApply {
	owner := filepath.Join("artwork", string(artworkTestMedia))
	dir := filepath.Join(dataDir, owner)
	path := filepath.Join(dir, "poster.jpg")
	return ArtworkCandidateApply{
		MediaID: artworkTestMedia, Slot: artworkTestSlot, SourceURL: source,
		ApplyArtwork: func(op ArtworkFileOperation) (ArtworkFileSettle, error) {
			root, err := os.OpenRoot(dataDir)
			if err != nil {
				return nil, err
			}
			defer root.Close()
			if err := root.MkdirAll(owner, 0o700); err != nil {
				return nil, err
			}
			settle, err := PrepareArtworkFileUndo(dir, op, []string{path})
			if err != nil {
				return nil, err
			}
			return settle, writeFileSync0600(path, []byte(data))
		},
	}
}

func assertRestartArtworkBytes(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path) // #nosec G304 -- path under the test data directory.
	if err != nil || string(got) != want {
		t.Fatalf("artwork = %q, %v, want %q", got, err, want)
	}
}
