package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
)

func TestEncryptedShutdown(t *testing.T) {
	for _, path := range []string{"close", "service", "expired", "stalled-storage", "failed-write", "prior-failure"} {
		t.Run(path, func(t *testing.T) {
			ctx := context.Background()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			cfg := testConfig(t)
			cfg.SeedDevelopmentData = true
			cfg.Addr = "127.0.0.1:0"
			cfg.Discovery.Enabled = false
			a, err := New(ctx, cfg, discardLogger(), nil)
			must(err)
			t.Cleanup(func() {
				if a != nil {
					_ = a.Close()
				}
			})
			const pass = "fixture-unlock-only"
			create := func(mode libencrypt.UnsealMode) store.LibraryID {
				t.Helper()
				library, err := a.store.CreateLibrary(ctx, string(mode), false, "", "profile-default")
				must(err)
				id := library.ID
				must(a.store.SetLibraryBacking(ctx, id, true, true))
				_, err = a.libEncrypt.Provision(string(id), mode, pass)
				must(err)
				must(a.store.UnsealEncryptedLibraryDB(ctx, id, appLibEncryptDBCipher{manager: a.libEncrypt}))
				_, err = a.store.CreateCollection(ctx, store.Collection{LibraryID: id, Name: "latest-" + string(id)}, time.Now())
				must(err)
				return id
			}
			locked := create(libencrypt.UnsealModePassphrase)
			auto := create(libencrypt.UnsealModeAuto)
			check := func(id store.LibraryID) {
				t.Helper()
				rows, err := a.store.Collections(ctx, id, false)
				must(err)
				if len(rows) != 1 || rows[0].Name != "latest-"+string(id) {
					t.Fatal("missing latest commit")
				}
			}
			check(locked)
			check(auto)
			switch path {
			case "stalled-storage":
				if len(a.store.BeginEncryptedLibraryShutdown()) != 2 {
					t.Fatal("missing registered catalogs")
				}
				stalled := stalledSeal{appLibEncryptDBCipher{manager: a.libEncrypt}, make(chan struct{}), make(chan struct{})}
				sealDone := make(chan error, 1)
				go func() { sealDone <- a.store.SealEncryptedLibraryDB(ctx, locked, stalled) }()
				select {
				case <-stalled.entered:
				case err := <-sealDone:
					t.Fatalf("seal did not reach storage: %v", err)
				case <-time.After(5 * time.Second):
					close(stalled.release)
					t.Fatal("seal did not start")
				}
				closed := make(chan error, 1)
				go func() { closed <- a.store.Close() }()
				select {
				case err := <-closed:
					close(stalled.release)
					must(err)
				case <-time.After(5 * time.Second):
					close(stalled.release)
					<-closed
					<-sealDone
					t.Fatal("stalled file operation blocked store close")
				}
				if !errors.Is(<-sealDone, context.Canceled) {
					t.Fatal("stalled seal failure lost")
				}
				if _, ok := a.store.EncryptedLibraryDBQuarantine(locked); !ok {
					t.Fatal("missing quarantine")
				}
				return
			case "expired":
				// Use the real checkpoint closure with an already expired budget.
				// No catalog may publish, and Close must retain the failure.
				if err := a.checkpointRuntimeState(0)(); err == nil {
					t.Fatal("expired checkpoint succeeded")
				}
				if err := a.Close(); err == nil {
					t.Fatal("close lost checkpoint error")
				}
				for _, id := range []store.LibraryID{locked, auto} {
					if !a.libEncrypt.Sealed(string(id)) {
						t.Fatal("expired shutdown retained an active key")
					}
					working := filepath.Join(cfg.DataDir, "db", "encrypted-library-working", string(id), "working.db")
					info, err := os.Stat(working)
					must(err)
					if info.Size() == 0 {
						t.Fatal("working catalog lost after timeout")
					}
				}
				return
			case "failed-write", "prior-failure":
				// Block atomic publication with a directory in the disposable fixture.
				dest := filepath.Join(cfg.DataDir, "db", "encrypted-library", string(locked), "encrypted_library.db.libencrypt")
				if _, err := os.Stat(dest); err == nil {
					must(os.Rename(dest, dest+".prior"))
				} else if !os.IsNotExist(err) {
					t.Fatal(err)
				}
				must(os.Mkdir(dest, 0700))
				if path == "prior-failure" {
					err := a.libEncrypt.SealPrepared(string(locked), func(c libencrypt.OperationCipher) error {
						return a.store.SealEncryptedLibraryDB(ctx, locked, appOperationDBCipher{cipher: c})
					})
					if err == nil || a.libEncrypt.Sealed(string(locked)) {
						t.Fatal("expected interactive seal failure with active key")
					}
				}
				if err := a.Close(); err == nil || err.Error() != "encrypted library shutdown checkpoint failed" {
					t.Fatalf("unexpected checkpoint result: %v", err)
				}
				if _, ok := a.store.EncryptedLibraryDBQuarantine(locked); !ok {
					t.Fatal("failed seal escaped quarantine")
				}
				if !a.libEncrypt.Sealed(string(locked)) {
					t.Fatal("failed shutdown retained an active key")
				}
				must(os.Remove(dest))
				if err := os.Rename(dest+".prior", dest); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			case "service":
				cancel, done := startShutdownTestApp(t, a)
				cancel()
				waitForShutdownRun(t, done)
				must(a.Close())
			case "close":
				// Freeze registrations while a duplicate unlock owns the key lease.
				must(a.libEncrypt.PassphraseUnsealPrepared(string(locked), pass, func(c libencrypt.OperationCipher) error {
					if len(a.store.BeginEncryptedLibraryShutdown()) != 2 {
						return errors.New("missing open planes")
					}
					return a.store.UnsealEncryptedLibraryDB(ctx, locked, appOperationDBCipher{cipher: c})
				}))
				if err := a.store.UnsealEncryptedLibraryDB(ctx, "new-plane", appLibEncryptDBCipher{manager: a.libEncrypt}); !errors.Is(err, store.ErrClosed) {
					t.Fatalf("new unlock during checkpoint: %v", err)
				}
				// Keep the first library busy. Its reader must not block the other checkpoint.
				first, peer := locked, auto
				if first > peer {
					first, peer = peer, first
				}
				dir := t.TempDir()
				src, dst := filepath.Join(dir, "input"), filepath.Join(dir, "sealed")
				must(os.WriteFile(src, []byte("fixture"), 0600))
				object := libencrypt.MediaObjectContext(string(first), "sha256:test-fixture")
				must(a.libEncrypt.EncryptFile(string(first), src, dst, object))
				reader, err := a.libEncrypt.OpenDecryptReader(string(first), dst, object)
				must(err)
				box := a
				done := make(chan error, 2)
				for range 2 {
					go func(box *App) { done <- box.Close() }(a)
				}
				deadline := time.Now().Add(5 * time.Second)
				for (!box.libEncrypt.SealPending(string(first)) || box.store.EncryptedLibraryDBRegistered(peer)) && time.Now().Before(deadline) {
					time.Sleep(10 * time.Millisecond)
				}
				blocked := box.store.EncryptedLibraryDBRegistered(peer) || !box.libEncrypt.SealPending(string(first))
				must(reader.Close())
				must(<-done)
				must(<-done)
				if blocked {
					t.Fatal("reader prevented independent checkpoint")
				}
			}
			if err := a.store.UnsealEncryptedLibraryDB(ctx, locked, appLibEncryptDBCipher{manager: a.libEncrypt}); !errors.Is(err, store.ErrClosed) {
				t.Fatalf("late unlock: %v", err)
			}
			cfg.SeedDevelopmentData = false
			a, err = New(ctx, cfg, discardLogger(), nil)
			must(err)
			check(auto)
			if !a.libEncrypt.Sealed(string(locked)) || a.store.EncryptedLibraryDBRegistered(locked) {
				t.Fatal("passphrase bypassed")
			}
			unlock := func(repair bool) error {
				return a.libEncrypt.PassphraseUnsealPrepared(string(locked), pass, func(c libencrypt.OperationCipher) error {
					cipher := appOperationDBCipher{cipher: c}
					if repair {
						if err := a.store.RepairEncryptedLibraryDBQuarantine(ctx, locked, cipher); err != nil {
							return err
						}
					}
					return a.store.UnsealEncryptedLibraryDB(ctx, locked, cipher)
				})
			}
			repairNeeded := path == "failed-write" || path == "prior-failure"
			if repairNeeded {
				if err := unlock(false); !errors.Is(err, store.ErrEncryptedLibraryDBQuarantined) {
					t.Fatalf("missing restart quarantine: %v", err)
				}
			}
			must(unlock(repairNeeded))
			check(locked)
			must(a.Close())
		})
	}
}

type stalledSeal struct {
	appLibEncryptDBCipher
	entered, release chan struct{}
}

func (s stalledSeal) SealDBFile(context.Context, store.LibraryID, string, string) error {
	close(s.entered)
	<-s.release
	return context.Canceled
}
