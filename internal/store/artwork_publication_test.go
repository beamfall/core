package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	pendingArtworkMedia   MediaID   = "media-alpha"
	pendingArtworkLibrary LibraryID = "library-local"
	pendingArtworkSlot              = "poster"
)

func artworkTestLock(_ context.Context, _ MediaID, _ string, run func() error) error {
	return run()
}

func interruptArtworkPublication(t *testing.T, st *Store) ArtworkCandidateApply {
	t.Helper()
	fault := errors.New("interrupt artwork publication after catalog commit")
	apply := ArtworkCandidateApply{
		MediaID: pendingArtworkMedia, Slot: pendingArtworkSlot, SourceURL: "https://images.example.test/pending.jpg",
		Filter:          &LibraryFilter{AllLibraries: true},
		WithArtworkLock: func(run func() error) error { return run() },
		StageArtwork:    func() ([]byte, error) { return []byte("pending normalized artwork"), nil },
		PublishArtwork:  func(MediaID, string, []byte) error { return fault },
	}
	if err := st.ApplyArtworkCandidate(t.Context(), apply); !errors.Is(err, fault) {
		t.Fatalf("pin did not reach the injected publication error: %v", err)
	}
	if !st.ArtworkPublicationPending(t.Context(), apply.MediaID, apply.Slot) {
		t.Fatal("interrupted pin did not commit its recovery intent")
	}
	return apply
}

func TestArtworkPublicationLookupsConcurrentWithClose(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	apply := interruptArtworkPublication(t, st)
	key := artworkPublicationKey(apply.MediaID, apply.Slot)
	start := make(chan struct{})
	closed := make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		<-start
		for range 20 {
			if !st.ArtworkPublicationPending(ctx, apply.MediaID, apply.Slot) {
				t.Error("artwork read exposed the interrupted slot")
			}
		}
		<-closed
		if !st.ArtworkPublicationPending(ctx, apply.MediaID, apply.Slot) {
			t.Error("artwork read after close did not fail closed")
		}
	}()
	go func() {
		defer workers.Done()
		<-start
		for range 20 {
			_ = st.recoverArtworkPublication(ctx, key, artworkTestLock, apply.PublishArtwork)
		}
		<-closed
		if err := st.recoverArtworkPublication(ctx, key, artworkTestLock, apply.PublishArtwork); !errors.Is(err, ErrClosed) {
			t.Errorf("recovery lookup after close: %v", err)
		}
	}()
	close(start)
	err := st.Close()
	close(closed)
	workers.Wait()
	if err != nil {
		t.Fatal(err)
	}
}

func TestArtworkRecoveryHonorsCommittedUnlock(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	apply := interruptArtworkPublication(t, st)
	if _, err := st.SetMediaFieldLock(ctx, apply.MediaID, ArtworkLockField(apply.Slot), false, *apply.Filter); err != nil {
		t.Fatal(err)
	}
	candidateID := ArtworkCandidateID(apply.MediaID, apply.Slot, apply.SourceURL)
	candidate, err := st.ArtworkCandidate(ctx, candidateID, *apply.Filter)
	if err != nil || !candidate.Applied || posterLocked(t, st) {
		t.Fatalf("fixture did not reach the committed unlock before candidate cleanup: %+v, %v", candidate, err)
	}
	st = reopenPendingArtworkStore(t, st, Options{})
	if err := st.RecoverArtworkPublications(ctx, artworkTestLock, func(MediaID, string, []byte) error {
		t.Error("recovery tried to publish artwork after its provenance was unlocked")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if st.ArtworkPublicationPending(ctx, apply.MediaID, apply.Slot) {
		t.Fatal("unlocked pin still suppresses the artwork slot")
	}
}

func TestPendingArtworkRecoversFromProtectedBackup(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	apply := interruptArtworkPublication(t, st)
	installBackupTestSealer(st, st.dataDir)
	result, err := st.Backup(ctx, filepath.Join(st.dataDir, "pending-artwork-backup"))
	if err != nil {
		t.Fatal(err)
	}
	opener, _ := bootstrapBackupTestCredentials(t, st.dataDir, time.Now())
	restoredDir := filepath.Join(t.TempDir(), "clean-restore")
	if _, err := RestoreBackupWithOptions(ctx, result.Envelope, restoredDir, RestoreOptions{SnapshotOpener: opener}); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(ctx, restoredDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	if !restored.ArtworkPublicationPending(ctx, apply.MediaID, apply.Slot) {
		t.Fatal("clean restore did not have the pending intent")
	}
	var got string
	if err := restored.RecoverArtworkPublications(ctx, artworkTestLock, func(id MediaID, slot string, data []byte) error {
		if id != apply.MediaID || slot != apply.Slot {
			t.Errorf("recovered unexpected artwork slot %s/%s", id, slot)
		}
		got = string(data)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got != "pending normalized artwork" || restored.ArtworkPublicationPending(ctx, apply.MediaID, apply.Slot) {
		t.Fatalf("restored publication did not finish with the backup payload: %q", got)
	}
}

func TestReplacementArtworkPinAfterEncryptionCancellationAndRestart(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	apply := interruptArtworkPublication(t, st)
	if err := st.SetLibraryBacking(ctx, pendingArtworkLibrary, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.artworkPublicationDir(pendingArtworkLibrary)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("encryption did not erase the staged image: %v", err)
	}
	if err := st.SetLibraryBacking(ctx, pendingArtworkLibrary, false, false); err != nil {
		t.Fatal(err)
	}
	st = reopenPendingArtworkStore(t, st, Options{})
	if err := st.RecoverArtworkPublications(ctx, artworkTestLock, func(MediaID, string, []byte) error {
		t.Error("recovery attempted to publish the discarded image")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !st.ArtworkPublicationPending(ctx, apply.MediaID, apply.Slot) {
		t.Fatal("canceling encryption exposed stale artwork before replacement")
	}
	apply.SourceURL = "https://images.example.test/replacement.jpg"
	apply.StageArtwork = func() ([]byte, error) { return []byte("replacement"), nil }
	var published string
	apply.PublishArtwork = func(_ MediaID, _ string, data []byte) error {
		published = string(data)
		return nil
	}
	if err := st.ApplyArtworkCandidate(ctx, apply); err != nil {
		t.Fatal(err)
	}
	if published != "replacement" || st.ArtworkPublicationPending(ctx, apply.MediaID, apply.Slot) {
		t.Fatalf("replacement publication did not finish: %q", published)
	}
}

func TestArtworkStageRecoveryRemovesOrphansAndKeepsPendingPayload(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	apply := interruptArtworkPublication(t, st)
	// Both interrupted staging before commit and failed cleanup after intent
	// retirement leave a stage file with no matching catalog key.
	var orphanPaths []string
	for _, slot := range []string{"backdrop", "thumbnail"} {
		orphan := artworkPublication{
			MediaID: apply.MediaID, Slot: slot, Activity: ActivityEntry{LibraryID: pendingArtworkLibrary},
		}
		if err := st.stageArtworkPublication(orphan, []byte("unreferenced plaintext")); err != nil {
			t.Fatal(err)
		}
		orphanPaths = append(orphanPaths, st.artworkPublicationPath(orphan))
	}
	st = reopenPendingArtworkStore(t, st, Options{})
	if err := st.RecoverArtworkPublications(ctx, artworkTestLock, apply.PublishArtwork); err != nil {
		t.Fatal(err)
	}
	for _, path := range orphanPaths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("startup retained orphaned publication stage %s: %v", path, err)
		}
	}
	intent := artworkPublication{
		MediaID: apply.MediaID, Slot: apply.Slot, Activity: ActivityEntry{LibraryID: pendingArtworkLibrary},
	}
	if _, err := os.Stat(st.artworkPublicationPath(intent)); err != nil || !st.ArtworkPublicationPending(ctx, apply.MediaID, apply.Slot) {
		t.Fatalf("startup removed a referenced stage after publication failed: %v", err)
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
	if err := st.UnsealEncryptedLibraryDB(ctx, pendingArtworkLibrary, cipher); err != nil {
		t.Fatal(err)
	}
	holdArtworkTestCatalogSnapshot(t, st)
	if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO server_config(key, value, updated_at_ms) VALUES ('unrelated', 'changed', 0)`); err != nil {
		t.Fatal(err)
	}
	var busy, frames, checkpointed int
	if err := st.catalogW.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &checkpointed); err != nil || busy == 0 {
		t.Fatalf("fixture did not block the shared WAL checkpoint: busy=%d, %v", busy, err)
	}
	if err := st.SealEncryptedLibraryDB(ctx, pendingArtworkLibrary, cipher); err != nil {
		t.Fatalf("seal waited for an unrelated shared catalog reader: %v", err)
	}
	if st.EncryptedLibraryDBRegistered(pendingArtworkLibrary) {
		t.Fatal("seal left the private database registered")
	}
}

func TestLegacyArtworkScrubMarkerSurvivesInterruptedCheckpoint(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	apply := interruptArtworkPublication(t, st)
	key := artworkPublicationKey(apply.MediaID, apply.Slot)
	data, err := apply.StageArtwork()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE server_config SET value = json_set(value, '$.Data', ?) WHERE key = ?`,
		base64.StdEncoding.EncodeToString(data), key); err != nil {
		t.Fatal(err)
	}
	read := holdArtworkTestCatalogSnapshot(t, st)
	if err := st.SetLibraryBacking(ctx, pendingArtworkLibrary, false, true); err == nil ||
		!strings.Contains(err.Error(), "checkpoint shared catalog") {
		t.Fatalf("legacy scrub did not reach the obstructed checkpoint: %v", err)
	}
	scrubKey := artworkScrubPrefix + string(pendingArtworkLibrary)
	checkMarker := func(want bool) {
		t.Helper()
		var marker bool
		if err := st.catalogR.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM server_config WHERE key = ?)`,
			scrubKey).Scan(&marker); err != nil || marker != want {
			t.Fatalf("durable scrub marker = %t, want %t (%v)", marker, want, err)
		}
	}
	checkMarker(true)
	var inline bool
	if err := st.catalogR.QueryRowContext(ctx, `SELECT json_type(value, '$.Data') IS NOT NULL FROM server_config WHERE key = ?`,
		key).Scan(&inline); err != nil || inline {
		t.Fatalf("legacy bytes were not removed ahead of the checkpoint: %v", err)
	}
	if err := read.Rollback(); err != nil {
		t.Fatal(err)
	}
	st = reopenPendingArtworkStore(t, st, Options{})
	checkMarker(true)
	if err := st.SetLibraryBacking(ctx, pendingArtworkLibrary, false, true); err != nil {
		t.Fatalf("retry legacy scrub: %v", err)
	}
	checkMarker(false)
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

func reopenPendingArtworkStore(t *testing.T, st *Store, opts Options) *Store {
	t.Helper()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(t.Context(), st.dataDir, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	return reopened
}
