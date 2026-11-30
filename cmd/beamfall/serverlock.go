package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/beamfall/core/internal/restorestage"
	"github.com/beamfall/core/internal/store"
)

// serverLockName is the file a running `serve` holds an exclusive advisory
// lock on for the life of the process. The lock, not the file, is the signal:
// the OS drops it when the process exits or crashes, so a leftover file never
// blocks offline commands.
const serverLockName = "server.lock"

// errServerLockHeld reports that another process holds the data directory's
// server lock.
var errServerLockHeld = errors.New("server lock held by another process")

// takeServerLock creates <dataDir>/server.lock (0600) and takes an
// exclusive, non-blocking lock on it. It also returns current, which reports
// whether the data directory's lock file is still the one held.
//
// A staged restore renames the data directory, and the lock file with it,
// while holding the lock, so a lock taken on a descriptor opened before the
// rename would guard the rollback copy instead. Only the owner handing off
// the restore lock may skip the journal check.
func takeServerLock(dataDir string, createDir, allowRestore bool) (release func(), current func() bool, err error) {
	dataDir = filepath.Clean(dataDir)
	if createDir {
		if err := os.MkdirAll(dataDir, 0o700); err != nil { // #nosec G703 -- operator-chosen data directory (flag or env)
			return nil, nil, err
		}
	}
	path := filepath.Join(dataDir, serverLockName)
	for attempt := 0; attempt < 3; attempt++ {
		root, err := os.OpenRoot(dataDir)
		if err != nil {
			return nil, nil, err
		}
		// Pin the directory before rechecking the journal. A restore that
		// starts after this check can move the directory, but this open will
		// still address the original lock, leaving the replacement empty.
		if !allowRestore {
			if err := refuseInterruptedRestore(dataDir); err != nil {
				_ = root.Close()
				return nil, nil, err
			}
		}
		f, err := root.OpenFile(serverLockName, os.O_RDWR|os.O_CREATE, 0o600)
		_ = root.Close()
		if err != nil {
			return nil, nil, err
		}
		if err := lockFileExclusive(f); err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		release := func() {
			_ = unlockFile(f)
			_ = f.Close()
		}
		current := func() bool { return lockStillAt(f, path) }
		if current() {
			return release, current, nil
		}
		release()
	}
	return nil, nil, fmt.Errorf("data directory %s kept moving while its server lock was taken", dataDir)
}

// lockStillAt reports whether path still names the open file f.
func lockStillAt(f *os.File, path string) bool {
	held, err := f.Stat()
	if err != nil {
		return false
	}
	current, err := os.Stat(path) // #nosec G703 -- operator-chosen data directory; fixed file name
	return err == nil && os.SameFile(held, current)
}

// lockServeDataDir takes the server lock for `serve`, naming the data
// directory when another server already owns it. It checks for the restore
// journal before trying to take ownership and before using the directory.
func lockServeDataDir(dataDir string) (release func(), err error) {
	release, err = lockDataDir(dataDir, true)
	if errors.Is(err, errServerLockHeld) {
		return nil, fmt.Errorf("another Beamfall server is already running against data directory %s", dataDir)
	}
	if err != nil {
		return nil, err
	}
	// A start that stopped after claiming a staged set but before renaming
	// the data directory leaves the decrypted set beside it; the data is
	// intact, so remove the copy.
	restorestage.RemoveOrphanClaims(dataDir)
	return release, nil
}

func lockDataDir(dataDir string, createDir bool) (func(), error) {
	for attempt := 0; attempt < 3; attempt++ {
		if err := refuseInterruptedRestore(dataDir); err != nil {
			return nil, err
		}
		release, current, err := takeServerLock(dataDir, createDir, false)
		if err != nil {
			return nil, err
		}
		if err := refuseInterruptedRestore(dataDir); err != nil {
			release()
			return nil, err
		}
		// A restore journal is written before the data directory is renamed
		// and cleared only after any rollback, so a lock file that is still
		// current once the journal is gone cannot be moved by that restore.
		if !current() {
			release()
			continue
		}
		return release, nil
	}
	return nil, fmt.Errorf("data directory %s kept moving while its server lock was taken", dataDir)
}

var errOfflineServerRunning = errors.New("server appears to be running; stop the server, then run this command again")

func lockOfflineDataDir(dataDir string, createDir bool) (func(), error) {
	release, err := lockDataDir(dataDir, createDir)
	if errors.Is(err, errServerLockHeld) {
		return nil, errOfflineServerRunning
	}
	return release, err
}

// openOfflineStore holds server.lock from recovery through the requested write.
func openOfflineStore(ctx context.Context, dataDir string, opts store.Options) (*store.Store, func(), error) {
	if opts.RequireExisting {
		// Keep a wrong directory untouched, including when it has no lock
		// file yet. OpenOwner validates the catalog again under the lock.
		if err := refuseServerLock(dataDir); err != nil {
			return nil, nil, err
		}
		if err := store.RequireExistingDataDir(ctx, dataDir); err != nil {
			return nil, nil, err
		}
	}
	release, err := lockOfflineDataDir(dataDir, !opts.RequireExisting)
	switch {
	case opts.RequireExisting && errors.Is(err, os.ErrNotExist):
		return nil, nil, fmt.Errorf("%w in %s", store.ErrNoDataDir, dataDir)
	case err != nil:
		return nil, nil, err
	}
	st, err := store.OpenOwner(ctx, dataDir, opts)
	if err != nil {
		release()
		return nil, nil, err
	}
	return st, func() {
		_ = st.Close()
		release()
	}, nil
}

// refuseServerLock fails when a running server holds the data directory's
// server lock. It only probes: the lock is released again before returning,
// and a writer must still acquire and retain the lock before making changes.
func refuseServerLock(dataDir string) error {
	f, err := os.OpenFile(filepath.Join(dataDir, serverLockName), os.O_RDWR, 0) // #nosec G304 G703 -- operator-chosen data directory; fixed file name
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lockFileExclusive(f); err != nil {
		if errors.Is(err, errServerLockHeld) {
			return errOfflineServerRunning
		}
		return err
	}
	return unlockFile(f)
}
