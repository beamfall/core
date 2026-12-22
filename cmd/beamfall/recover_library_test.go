package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/restorestage"
	"github.com/beamfall/core/internal/store"
)

type recoveryTestSecrets struct{ *os.Root }

func (s recoveryTestSecrets) Secret(ref string) (string, error) {
	b, e := s.ReadFile(ref)
	return string(b), e
}
func (s recoveryTestSecrets) SetSecret(ref, value string) error {
	if value == "" {
		err := s.Remove(ref)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return s.WriteFile(ref, []byte(value), 0600)
}

type recoveryTestCipher struct{ m *libencrypt.Manager }

func (c recoveryTestCipher) UnsealDBFile(_ context.Context, id store.LibraryID, src, dst string) error {
	return c.m.UnsealDBFile(string(id), src, dst, libencrypt.LibraryDBObjectContext(string(id)))
}
func (c recoveryTestCipher) SealDBFile(_ context.Context, id store.LibraryID, src, dst string) error {
	return c.m.SealDBFile(string(id), src, dst, libencrypt.LibraryDBObjectContext(string(id)))
}

type failedRecoverySeal struct {
	recoveryTestCipher
	failure error
}

func (c failedRecoverySeal) SealDBFile(context.Context, store.LibraryID, string, string) error {
	return c.failure
}

// Interrupt the second copy pass when it creates the staged worker file.
type cancelRecoveryAfterCopy struct {
	context.Context
	cancel context.CancelFunc
	path   string
}

func (c cancelRecoveryAfterCopy) Err() error {
	if _, err := os.Stat(c.path); err == nil {
		c.cancel()
	}
	return c.Context.Err()
}

func TestRecoverLibraryOffline(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(err)
	source := filepath.Join(base, "original")
	dest := filepath.Join(base, "recovery")
	opts := store.Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true}
	st, err := store.Open(ctx, source, opts)
	must(err)
	const id = "library-local"
	const admin = "fixture-local-admin-4032"
	must(st.SetAdminPassword(ctx, admin, time.Now()))
	must(st.SetLibraryBacking(ctx, id, false, true))
	secretDir := filepath.Join(source, "secrets")
	must(os.MkdirAll(secretDir, 0700))
	root, err := os.OpenRoot(secretDir)
	must(err)
	defer root.Close()
	manager := libencrypt.NewManager(recoveryTestSecrets{root})
	key, err := manager.Provision(id, libencrypt.UnsealModePassphrase, "disposable-fixture-secret")
	must(err)
	cipher := recoveryTestCipher{manager}
	must(st.UnsealEncryptedLibraryDB(ctx, id, cipher))
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{LibraryID: id, Title: "Before interruption", Path: "/external/example.mkv", Container: "matroska", ContentFingerprint: "sha256:test-4941", Codec: "h264", DurationSecondsHint: 60, Class: store.MediaClassVideo})
	must(err)
	other, err := st.CreateLibrary(ctx, "Other", false, "", "profile-default")
	must(err)
	must(st.SetLibraryBacking(ctx, other.ID, false, true))
	otherKey, err := manager.Provision(string(other.ID), libencrypt.UnsealModePassphrase, "second-disposable-secret")
	must(err)
	manager.Seal(string(other.ID))
	failure := errors.New("fixture seal failed")
	if err := st.SealEncryptedLibraryDB(ctx, id, failedRecoverySeal{cipher, failure}); !errors.Is(err, failure) {
		t.Fatalf("seal injection: %v", err)
	}
	if _, ok := st.EncryptedLibraryDBQuarantine(id); !ok {
		t.Fatal("failed seal did not quarantine the catalog")
	}
	must(st.Close())
	manager.Seal(id)
	working := filepath.Join(source, "db", "encrypted-library-working", id, "working.db")
	files, err := os.OpenRoot(source)
	must(err)
	defer files.Close()
	const relative = "db/encrypted-library-working/library-local/working.db"
	before, err := files.ReadFile(relative)
	must(err)
	if len(before) == 0 {
		t.Fatal("empty fixture")
	}
	run := func(ctx context.Context, password, credential string) error {
		t.Helper()
		var out bytes.Buffer
		e := recoverLibrary(ctx, []string{"--data-dir", source, "--output", dest, "--library-id", id}, strings.NewReader(password+"\n"+credential+"\n"), &out)
		if strings.Contains(out.String(), admin) || strings.Contains(out.String(), key.Display) || strings.Contains(out.String(), source) {
			t.Fatal("sensitive output")
		}
		after, readErr := files.ReadFile(relative)
		must(readErr)
		if !bytes.Equal(before, after) {
			t.Fatal("changed original")
		}
		return e
	}
	refuse := func(e error) {
		t.Helper()
		if e == nil {
			t.Fatal("expected refusal")
		}
		if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unexpected output")
		}
	}
	if _, err := files.Lstat(serverLockName); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected a lockless source")
	}
	refuse(run(ctx, "incorrect", key.Display))
	if _, err := files.Lstat(serverLockName); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("refusal left a lock on the original")
	}
	release, err := lockServeDataDir(source)
	must(err)
	e := run(ctx, admin, key.Display)
	release()
	if !errors.Is(e, errOfflineServerRunning) {
		t.Fatalf("server lock: %v", e)
	}
	refuse(e)
	refuse(run(ctx, "incorrect", key.Display))
	lock, err := files.Lstat(serverLockName)
	must(err)
	refuse(run(ctx, admin, "wrong-key"))
	retained, err := files.Lstat(serverLockName)
	must(err)
	if !os.SameFile(lock, retained) {
		t.Fatal("replaced existing server lock")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	refuse(run(canceled, admin, key.Display))
	// A valid key and a renamed directory cannot authorize another library's rows.
	ownerDir := filepath.Dir(working)
	wrongDir := filepath.Join(filepath.Dir(ownerDir), string(other.ID))
	must(os.Rename(ownerDir, wrongDir))
	refuse(recoverOffline(ctx, source, dest, other.ID, admin, otherKey.Display))
	must(os.Rename(wrongDir, ownerDir))
	journal := filepath.Join(source, ".beamfall-restore-publish")
	must(os.Mkdir(journal, 0700))
	refuse(run(ctx, admin, key.Display))
	must(os.Remove(journal))
	must(files.Mkdir(restorestage.DirName, 0700))
	refuse(run(ctx, admin, key.Display))
	marker := filepath.Join(restorestage.DirName, "staged.json")
	payload, err := json.Marshal(restorestage.Marker{StagedAt: time.Now().UTC().Format(time.RFC3339)})
	must(err)
	must(files.WriteFile(marker, payload, 0600))
	if _, pending, err := restorestage.Pending(source); err != nil || !pending {
		t.Fatalf("staged restore fixture: pending=%v err=%v", pending, err)
	}
	refuse(run(ctx, admin, key.Display))
	must(files.Remove(marker))
	must(files.Remove(restorestage.DirName))
	tag := filepath.Join(filepath.Dir(ownerDir), "CACHEDIR.TAG")
	must(os.Rename(tag, filepath.Join(base, "saved-tag")))
	must(os.Mkdir(tag, 0700))
	refuse(run(ctx, admin, key.Display))
	must(os.Remove(tag))
	must(os.Rename(filepath.Join(base, "saved-tag"), tag))
	extra := working + ".unexpected"
	must(os.WriteFile(extra, []byte("preserve"), 0600))
	refuse(run(ctx, admin, key.Display))
	must(os.Remove(extra))
	// A committed journal would remove its rollback files even on a wrong key.
	// First prove the fixture is accepted by the ordinary manager in isolation.
	prefix := fmt.Sprintf("libenc-v2-%x-", sha256.Sum256([]byte(id)))
	journalRef := prefix + "rewrap-journal"
	installJournal := func(secrets *os.Root, name string) {
		t.Helper()
		target := filepath.Join(base, name)
		must(os.WriteFile(target, []byte("rollback"), 0600))
		payload, e := json.Marshal(map[string]any{"version": 2, "committed": true, "files": []map[string]string{{"backup": target}}})
		must(e)
		raw, e := json.Marshal(map[string]any{"version": 2, "owner": id, "kind": "rewrap-journal", "payload": string(payload)})
		must(e)
		must(secrets.WriteFile(journalRef, raw, 0600))
	}
	control, e := os.OpenRoot(t.TempDir())
	must(e)
	defer control.Close()
	installJournal(control, "control")
	if libencrypt.NewManager(recoveryTestSecrets{control}).RecoveryUnseal(id, "invalid") == nil {
		t.Fatal("control unlocked")
	}
	if _, e := os.Stat(filepath.Join(base, "control")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("journal control was not replayed")
	}
	installJournal(root, "rollback")
	refuse(run(ctx, admin, "invalid"))
	if _, err := os.Stat(filepath.Join(base, "rollback")); err != nil {
		t.Fatal("journal touched source on refusal")
	}
	refuse(run(ctx, admin, key.Display))
	must(root.Remove(journalRef))
	must(root.WriteFile("libenc-rewrap-journal-"+id, []byte("pending"), 0600))
	refuse(run(ctx, admin, key.Display))
	must(root.Remove("libenc-rewrap-journal-" + id))
	// A legacy bundle must migrate exclusively inside the new copy.
	bundle, err := root.ReadFile(prefix + "bundle")
	must(err)
	var wrapped struct{ Payload string }
	must(json.Unmarshal(bundle, &wrapped))
	if wrapped.Payload == "" {
		t.Fatal("empty bundle fixture")
	}
	must(root.WriteFile("libenc-bundle-"+id, []byte(wrapped.Payload), 0600))
	must(root.Remove(prefix + "bundle"))
	const worker = "integration-workers/sha256/fixture"
	must(files.MkdirAll(filepath.Dir(worker), 0700))
	must(files.WriteFile(worker, []byte("worker fixture"), 0500))
	must(files.MkdirAll(".pre-migration/session-fixture", 0700))
	must(files.WriteFile(".pre-migration/session-fixture/manifest", []byte("prior"), 0600))
	first := t.TempDir()
	must(copyRecoverySource(ctx, files, first, true))
	if _, err := os.Stat(filepath.Join(first, ".pre-migration/session-fixture/manifest")); err != nil {
		t.Fatal("migration metadata was not staged before open")
	}
	late, stop := context.WithCancel(ctx)
	defer stop()
	refuse(run(cancelRecoveryAfterCopy{late, stop, filepath.Join(dest, ".incomplete", worker)}, admin, key.Display))
	if !errors.Is(late.Err(), context.Canceled) {
		t.Fatal("never reached post-repair copy")
	}
	if runtime.GOOS != "windows" {
		must(files.Remove(serverLockName))
	}
	must(run(ctx, admin, key.Display))
	if runtime.GOOS != "windows" {
		if _, err := files.Lstat(serverLockName); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("successful repair left a new source lock")
		}
	}
	if _, err := root.Stat("libenc-bundle-" + id); err != nil {
		t.Fatal("original bundle moved")
	}
	copied, err := os.OpenRoot(filepath.Join(dest, "data"))
	must(err)
	defer copied.Close()
	info, err := copied.Stat(worker)
	must(err)
	if info.Mode().Perm() != 0500 {
		t.Fatal("worker permissions lost")
	}
	newRoot, err := copied.OpenRoot("secrets")
	must(err)
	defer newRoot.Close()
	manager = libencrypt.NewManager(recoveryTestSecrets{newRoot})
	cipher = recoveryTestCipher{manager}
	if run(ctx, admin, key.Display) == nil {
		t.Fatal("overwrote earlier recovery")
	}
	opts.SeedDevelopmentData = false
	recovered, err := store.Open(ctx, filepath.Join(dest, "data"), opts)
	must(err)
	defer recovered.Close()
	must(manager.RecoveryUnseal(id, key.Display))
	must(recovered.UnsealEncryptedLibraryDB(ctx, id, cipher))
	got, err := recovered.Media(ctx, media.ID, store.LibraryFilter{AllowedIDs: []store.LibraryID{id}, Revealed: true})
	must(err)
	if got.Title != media.Title {
		t.Fatal("catalog content changed")
	}
	must(recovered.SealEncryptedLibraryDB(ctx, id, cipher))
}

func TestRecoverLibraryRejectsUnsafeDestinations(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(base, filepath.Join(base, "link")); err != nil {
		t.Skip(err)
	}
	for _, dest := range []string{base, base + "/link/../outside", filepath.Join(base, "nested"), filepath.Join(base, "link", "target")} {
		if err = recoverOffline(context.Background(), base, dest, "test", "test", "test"); !errors.Is(err, errRecoveryRefused) {
			t.Fatalf("unsafe destination: %v", err)
		}
	}
}

type recoveryCancelWriter struct{ cancel context.CancelFunc }

func (w recoveryCancelWriter) Write(p []byte) (int, error) {
	w.cancel()
	return len(p), nil
}

func TestRecoveryCopyStopsDuringLargeFile(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	content := bytes.Repeat([]byte("x"), 1<<20)
	n, err := io.CopyBuffer(
		recoveryCancelWriter{cancel: cancel},
		recoveryContextReader{ctx: ctx, source: bytes.NewReader(content)},
		make([]byte, 32*1024),
	)
	if !errors.Is(err, context.Canceled) || n <= 0 || n >= int64(len(content)) {
		t.Fatalf("copy continued after cancellation: bytes=%d err=%v", n, err)
	}
}
