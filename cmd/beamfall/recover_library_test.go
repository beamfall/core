package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/libencrypt"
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
	// Deliberately close the handles without a server checkpoint.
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
	release, err := lockServeDataDir(source)
	must(err)
	e := run(ctx, admin, key.Display)
	release()
	if !errors.Is(e, errOfflineServerRunning) {
		t.Fatalf("server lock: %v", e)
	}
	refuse(e)
	refuse(run(ctx, "incorrect", key.Display))
	refuse(run(ctx, admin, "wrong-key"))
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
	must(run(ctx, admin, key.Display))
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
