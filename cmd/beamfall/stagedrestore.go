package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/beamfall/core/internal/restorestage"
	"github.com/beamfall/core/internal/store"
)

// errStagedRestoreUnsafe stops startup when a restore did not establish a
// durable, usable data directory or could not finish the lock handoff.
var errStagedRestoreUnsafe = errors.New("restore could not be settled safely")

// applyStagedRestore runs a restore an admin staged from the console
// (CORE-1720). The caller holds the data directory's server lock (release),
// so no other server can open the data while it is replaced. It reuses the
// offline restore path: verify, identity preflight, rename the live data
// directory to a rollback copy, restore, and on failure put the original
// back. The outcome is recorded in the data directory for the console.
//
// It returns the release for the lock it now holds: a successful restore
// replaces the data directory, so the lock moves to the restored one. On error
// the lock is released and the server must not start.
func applyStagedRestore(ctx context.Context, dataDir string, logger *slog.Logger, release func()) (func(), error) {
	marker, ok, err := restorestage.Pending(dataDir)
	if err != nil {
		logger.Error("staged restore could not be read; starting on the current data", "error", err)
		return release, nil
	}
	if !ok {
		return release, nil
	}
	result := restorestage.Result{
		AppliedAt:       time.Now().UTC().Format(time.RFC3339),
		BackupCreatedAt: marker.Summary.CreatedAt,
	}
	snapshot, restoreErr := runStagedRestore(ctx, dataDir, marker.ReplaceIdentity)
	switch {
	case errors.Is(restoreErr, errStagedRestoreUnsafe):
		release()
		return nil, restoreErr
	case restoreErr != nil:
		result.Error = restoreErr.Error()
		logger.Error("staged restore failed; starting on the original data", "error", restoreErr)
	default:
		restored, lockErr := handoffRestoreLock(dataDir)
		release()
		if errors.Is(lockErr, errStagedRestoreUnsafe) {
			return nil, lockErr
		}
		result.OK = true
		result.RollbackCopy = snapshot
		logger.Info("staged restore applied", "rollback_copy", snapshot)
		if lockErr != nil {
			if err := restorestage.WriteResult(dataDir, result); err != nil {
				logger.Error("staged restore result could not be recorded", "error", err)
			}
			return nil, lockErr
		}
		release = restored
	}
	if err := restorestage.WriteResult(dataDir, result); err != nil {
		logger.Error("staged restore result could not be recorded", "error", err)
	}
	return release, nil
}

// runStagedRestore claims and verifies the staged set before replacing data.
func runStagedRestore(ctx context.Context, dataDir string, replaceIdentity bool) (string, error) {
	claimed, manifest, err := restorestage.Claim(dataDir, time.Now())
	if err != nil {
		return "", err
	}
	// The claimed set is a decrypted copy; the encrypted set stays in its
	// backup folder, so the copy is removed whatever the outcome.
	defer os.RemoveAll(claimed)
	if err := store.VerifyBackupManifest(ctx, manifest); err != nil {
		return "", err
	}
	if err := store.PreflightRestoreIdentity(ctx, manifest, dataDir, replaceIdentity); err != nil {
		return "", err
	}
	return replaceRestoreDataDir(ctx, manifest, dataDir)
}

// replaceRestoreDataDir requires the original server lock. The durable journal
// excludes other owners while the lock file is at the rollback path. On success
// the caller must hand off the lock before releasing the original one.
func replaceRestoreDataDir(ctx context.Context, manifest, dataDir string) (string, error) {
	dataDir = filepath.Clean(dataDir)
	snapshot := newRestoreSnapshotPath(dataDir)
	journal := restorestage.Journal{StartedAt: time.Now().UTC().Format(time.RFC3339), Snapshot: snapshot}
	if err := restorestage.WriteJournal(dataDir, journal); err != nil {
		return "", err
	}
	if _, err := snapshotRestoreDataDirTo(dataDir, snapshot); err != nil {
		return "", settleFailedRestore(dataDir, snapshot, err)
	}
	if err := restoreBackupFn(ctx, manifest, dataDir); err != nil {
		return snapshot, settleFailedRestore(dataDir, snapshot, rollbackFailedRestoreDataDir(dataDir, snapshot, err))
	}
	return snapshot, nil
}

// handoffRestoreLock protects the restored directory before clearing its journal.
func handoffRestoreLock(dataDir string) (func(), error) {
	restored, _, lockErr := takeServerLock(dataDir, false, true)
	if lockErr != nil && !errors.Is(lockErr, errServerLockHeld) {
		return nil, fmt.Errorf("%w: the restored data directory could not be locked: %w", errStagedRestoreUnsafe, lockErr)
	}
	// The replacement is already durable. If another process holds the new
	// lock, clear the journal and stop this caller.
	if err := restorestage.ClearJournal(dataDir); err != nil {
		if restored != nil {
			restored()
		}
		return nil, fmt.Errorf("%w: restore applied but its journal could not be cleared: %w", errStagedRestoreUnsafe, err)
	}
	if lockErr != nil {
		return nil, fmt.Errorf("restore applied, but the restored data directory could not be locked: %w", lockErr)
	}
	return restored, nil
}

// settleFailedRestore clears the journal when the original data is
// back in the data directory and otherwise keeps it and marks the failure
// unsafe to start on.
func settleFailedRestore(dataDir, snapshot string, failure error) error {
	if errors.Is(failure, errStagedRestoreUnsafe) {
		return failure
	}
	_, snapErr := os.Lstat(snapshot) // #nosec G703 -- generated sibling of the operator's data directory; metadata only
	_, dataErr := os.Lstat(dataDir)  // #nosec G703 -- operator-chosen data directory; metadata only
	if !errors.Is(snapErr, os.ErrNotExist) || dataErr != nil {
		return fmt.Errorf("%w: the original data was not put back: %w", errStagedRestoreUnsafe, failure)
	}
	if err := restorestage.ClearJournal(dataDir); err != nil {
		return fmt.Errorf("%w: %w; the original data is back but the restore journal could not be cleared: %w", errStagedRestoreUnsafe, failure, err)
	}
	return failure
}

// refuseInterruptedRestore checks the journal beside the directory that a
// restore can rename. A symlink at that path would put the journal beside
// the link while the lock follows the link to the target.
func refuseInterruptedRestore(dataDir string) error {
	dataDir = filepath.Clean(dataDir)
	info, err := os.Lstat(dataDir) // #nosec G703 -- operator-chosen data directory; metadata only
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("data directory %s is a symlink; use its target path", dataDir)
	}
	journal, ok, err := restorestage.ReadJournal(dataDir)
	if !ok {
		return nil
	}
	if err != nil {
		return fmt.Errorf("a restore journal exists at %s and could not be read (%w); a restore is running or was interrupted. Inspect the data directory and remove the journal to start", restorestage.JournalPath(dataDir), err)
	}
	return fmt.Errorf("a restore is running or was interrupted: the original data may be at %s. Stop any other server, inspect the data directory %s and the rollback copy, then remove %s once the correct data is in place", journal.Snapshot, dataDir, restorestage.JournalPath(dataDir))
}
