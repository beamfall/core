package lanorigin

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type staticStoreKey struct {
	key []byte
	err error
}

type waitingStoreKey struct{}

func (waitingStoreKey) LANOriginStoreKey(ctx context.Context) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s staticStoreKey) LANOriginStoreKey(context.Context) ([]byte, error) {
	return append([]byte(nil), s.key...), s.err
}

func testStoreState(t *testing.T, generation uint64) DurableState {
	t.Helper()
	req := testIssue()
	req.ExpiresAt = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	binding, err := newRegistry(bytes.NewReader(bytes.Repeat([]byte{0x5a}, 64)), time.Now).Issue(req)
	if err != nil {
		t.Fatal(err)
	}
	return DurableState{
		Generation: generation,
		Bindings:   []Binding{binding},
		Epochs:     []ScopeEpoch{{Scope: binding.Scope, Epoch: binding.Epoch}},
	}
}

func openTestEncryptedStore(t *testing.T, dataDir string, key []byte) *EncryptedStore {
	t.Helper()
	store, err := OpenEncryptedStore(dataDir, staticStoreKey{key: key})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestEncryptedStoreCASRoundTripIsCiphertextAndNonBackup(t *testing.T) {
	dataDir := t.TempDir()
	key := bytes.Repeat([]byte{0x31}, persistKeyBytes)
	store := openTestEncryptedStore(t, dataDir, key)
	missing, err := store.Load(context.Background())
	if err != nil || missing.Generation != 0 {
		t.Fatalf("Load(missing) = %+v, %v", missing, err)
	}
	want := testStoreState(t, 99) // The caller cannot choose the generation.
	got, err := store.CompareAndSwap(context.Background(), 0, want)
	if err != nil || got.Generation != 1 {
		t.Fatalf("CompareAndSwap = %+v, %v", got, err)
	}
	path := filepath.Join(dataDir, persistRootName, persistDirName, persistFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(want.Bindings[0].Scope.ServerID)) || bytes.Contains(raw, []byte(want.Bindings[0].ID)) {
		t.Fatal("encrypted store exposed binding plaintext")
	}
	for _, path := range []string{filepath.Join(dataDir, persistRootName), filepath.Dir(path)} {
		info, statErr := os.Stat(path)
		if statErr != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("directory %q mode = %v, %v", filepath.Base(path), info.Mode().Perm(), statErr)
		}
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("state mode = %v, %v", info.Mode().Perm(), err)
	}
	loaded, err := store.Load(context.Background())
	if err != nil || loaded.Generation != 1 || len(loaded.Bindings) != 1 || loaded.Bindings[0].ID != want.Bindings[0].ID {
		t.Fatalf("Load(saved) = %+v, %v", loaded, err)
	}
	loaded.Bindings[0].Policy.Routes[0].PathPrefix = "/mutated/"
	again, err := store.Load(context.Background())
	if err != nil || again.Bindings[0].Policy.Routes[0].PathPrefix != "/auto/" {
		t.Fatal("caller mutated a loaded snapshot")
	}
}

func TestEncryptedStoreCASSerializesAcrossInstances(t *testing.T) {
	dataDir := t.TempDir()
	key := bytes.Repeat([]byte{0x32}, persistKeyBytes)
	first := openTestEncryptedStore(t, dataDir, key)
	second := openTestEncryptedStore(t, dataDir, key)
	state := testStoreState(t, 1)
	stores := []*EncryptedStore{first, second}
	var success atomic.Int32
	var conflicts atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := stores[i%len(stores)].CompareAndSwap(context.Background(), 0, state)
			switch {
			case err == nil:
				success.Add(1)
			case errors.Is(err, ErrStoreConflict):
				conflicts.Add(1)
			default:
				t.Errorf("CAS error = %v", err)
			}
		}(i)
	}
	wg.Wait()
	if success.Load() != 1 || conflicts.Load() != 31 {
		t.Fatalf("success=%d conflicts=%d", success.Load(), conflicts.Load())
	}
}

func TestEncryptedStoreCancellationLeavesOldGenerationAndSweepsTemp(t *testing.T) {
	dataDir := t.TempDir()
	store := openTestEncryptedStore(t, dataDir, bytes.Repeat([]byte{0x33}, persistKeyBytes))
	state := testStoreState(t, 1)
	if _, err := store.CompareAndSwap(context.Background(), 0, state); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	store.beforeRename = cancel
	if _, err := store.CompareAndSwap(ctx, 1, state); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled CAS = %v", err)
	}
	store.beforeRename = nil
	loaded, err := store.Load(context.Background())
	if err != nil || loaded.Generation != 1 {
		t.Fatalf("old generation after cancellation = %+v, %v", loaded, err)
	}
	entries, err := os.ReadDir(filepath.Join(dataDir, persistRootName, persistDirName))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("cancelled write left %q", entry.Name())
		}
	}
}

func TestEncryptedStoreLockWaitHonorsCancellation(t *testing.T) {
	dataDir := t.TempDir()
	key := bytes.Repeat([]byte{0x34}, persistKeyBytes)
	store := openTestEncryptedStore(t, dataDir, key)
	other := openTestEncryptedStore(t, dataDir, key)
	lock, err := other.root.OpenFile(persistLockName, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unlockStore(lock) })
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if _, err := store.Load(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Load under held lock = %v", err)
	}
}

func TestEncryptedStoreTamperWrongKeyAndBoundsFailClosed(t *testing.T) {
	dataDir := t.TempDir()
	key := bytes.Repeat([]byte{0x35}, persistKeyBytes)
	store := openTestEncryptedStore(t, dataDir, key)
	state := testStoreState(t, 1)
	if _, err := store.CompareAndSwap(context.Background(), 0, state); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dataDir, persistRootName, persistDirName, persistFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wrong := openTestEncryptedStore(t, dataDir, bytes.Repeat([]byte{0x36}, persistKeyBytes))
	if _, err := wrong.Load(context.Background()); !errors.Is(err, ErrStoreCorrupt) {
		t.Fatalf("wrong key = %v", err)
	}
	raw[len(raw)-1] ^= 0x80
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(context.Background()); !errors.Is(err, ErrStoreCorrupt) {
		t.Fatalf("tamper = %v", err)
	}
	if err := os.WriteFile(path, make([]byte, maxPersistedBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(context.Background()); !errors.Is(err, ErrStoreCorrupt) {
		t.Fatalf("oversize = %v", err)
	}
}

func TestEncryptedStoreMigratesAuthenticatedV1Atomically(t *testing.T) {
	dataDir := t.TempDir()
	key := bytes.Repeat([]byte{0x37}, persistKeyBytes)
	store := openTestEncryptedStore(t, dataDir, key)
	state := testStoreState(t, 7)
	state.Epochs = nil
	raw, err := sealDurableState(state, key, persistSchemaV1, bytes.NewReader(bytes.Repeat([]byte{0x42}, 64)))
	if err != nil {
		t.Fatal(err)
	}
	file, err := store.root.OpenFile(persistFileName, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(context.Background())
	if err != nil || loaded.Generation != 7 || len(loaded.Epochs) != 1 || loaded.Epochs[0].Epoch != 1 {
		t.Fatalf("migrated state = %+v, %v", loaded, err)
	}
	migratedRaw, err := os.ReadFile(filepath.Join(dataDir, persistRootName, persistDirName, persistFileName))
	if err != nil {
		t.Fatal(err)
	}
	_, schema, err := openDurableState(migratedRaw, key)
	if err != nil || schema != persistSchemaCurrent {
		t.Fatalf("migrated schema = %d, %v", schema, err)
	}
}

func TestEncryptedStorePostRenameSyncFailureIsExplicitAndRecoverable(t *testing.T) {
	dataDir := t.TempDir()
	store := openTestEncryptedStore(t, dataDir, bytes.Repeat([]byte{0x38}, persistKeyBytes))
	state := testStoreState(t, 1)
	store.syncRoot = func(*os.Root) error { return errors.New("injected fsync failure with secret-token") }
	if _, err := store.CompareAndSwap(context.Background(), 0, state); !errors.Is(err, ErrCommitUncertain) || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("post-rename error = %v", err)
	}
	store.syncRoot = syncRoot
	loaded, err := store.Load(context.Background())
	if err != nil || loaded.Generation != 1 {
		t.Fatalf("recover uncertain commit = %+v, %v", loaded, err)
	}
}

func TestEncryptedStoreErrorsRedactKeyProviderAndRejectInvalidState(t *testing.T) {
	store, err := OpenEncryptedStore(t.TempDir(), staticStoreKey{err: errors.New("kms secret-token at /private/path")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	state := testStoreState(t, 1)
	if _, err := store.CompareAndSwap(context.Background(), 0, state); !errors.Is(err, ErrStoreUnavailable) || strings.Contains(err.Error(), "secret-token") || strings.Contains(err.Error(), "/private/path") {
		t.Fatalf("provider error leaked: %v", err)
	}
	invalid := state
	invalid.Epochs = nil
	if _, err := openTestEncryptedStore(t, t.TempDir(), bytes.Repeat([]byte{0x39}, persistKeyBytes)).CompareAndSwap(context.Background(), 0, invalid); !errors.Is(err, ErrStoreCorrupt) {
		t.Fatalf("invalid state = %v", err)
	}
}

func TestEncryptedStoreRejectsSymlinkedDirectoriesStateAndLock(t *testing.T) {
	key := bytes.Repeat([]byte{0x41}, persistKeyBytes)
	t.Run("non-backup directory", func(t *testing.T) {
		dataDir := t.TempDir()
		target := filepath.Join(dataDir, "secrets")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("secrets", filepath.Join(dataDir, persistRootName)); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenEncryptedStore(dataDir, staticStoreKey{key: key}); !errors.Is(err, ErrStoreUnavailable) {
			t.Fatalf("symlinked non-backup root = %v", err)
		}
		if _, err := os.Stat(filepath.Join(target, persistDirName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("constructor followed symlink before rejecting it: %v", err)
		}
	})
	t.Run("state and lock files", func(t *testing.T) {
		dataDir := t.TempDir()
		store := openTestEncryptedStore(t, dataDir, key)
		dir := filepath.Join(dataDir, persistRootName, persistDirName)
		canary := filepath.Join(dir, "canary")
		if err := os.WriteFile(canary, []byte("do-not-touch"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("canary", filepath.Join(dir, persistFileName)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Load(context.Background()); !errors.Is(err, ErrStoreCorrupt) {
			t.Fatalf("symlinked state = %v", err)
		}
		if err := os.Remove(filepath.Join(dir, persistFileName)); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, persistLockName)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("canary", filepath.Join(dir, persistLockName)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Load(context.Background()); !errors.Is(err, ErrStoreUnavailable) {
			t.Fatalf("symlinked lock = %v", err)
		}
		got, err := os.ReadFile(canary)
		if err != nil || string(got) != "do-not-touch" {
			t.Fatalf("canary changed: %q, %v", got, err)
		}
	})
}

func TestEncryptedStoreLocalQueueHonorsCancellation(t *testing.T) {
	store := openTestEncryptedStore(t, t.TempDir(), bytes.Repeat([]byte{0x40}, persistKeyBytes))
	store.gate <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := store.Load(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Load waiting on local gate = %v", err)
	}
	<-store.gate
}

func TestEncryptedStoreKeyLookupAndConcurrentCloseAreCancellationSafe(t *testing.T) {
	dataDir := t.TempDir()
	bootstrap := openTestEncryptedStore(t, dataDir, bytes.Repeat([]byte{0x42}, persistKeyBytes))
	if _, err := bootstrap.CompareAndSwap(context.Background(), 0, testStoreState(t, 1)); err != nil {
		t.Fatal(err)
	}
	if err := bootstrap.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := OpenEncryptedStore(dataDir, waitingStoreKey{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := store.Load(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Load waiting on key source = %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := store.Close(); err != nil {
				t.Errorf("Close = %v", err)
			}
		}()
	}
	wg.Wait()
}
