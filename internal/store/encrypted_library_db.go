package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var (
	ErrEncryptedLibraryDBDisabled    = errors.New("encrypted-library DB lifecycle is disabled")
	ErrEncryptedLibraryDBQuarantined = errors.New("encrypted-library DB is quarantined")
)

const (
	encryptedLibraryDBLabel            = "encrypted_library"
	encryptedLibraryDBCipherExt        = ".db.libencrypt"
	cacheDirTagName                    = "CACHEDIR.TAG"
	cacheDirTagHeader                  = "Signature: 8a477f597d28d172789f06886806bc55\n"
	encryptedLibraryLeftoverQuarantine = "leftover plaintext working files"
)

type EncryptedLibraryDBCipher interface {
	UnsealDBFile(ctx context.Context, libraryID LibraryID, ciphertextPath, workingPath string) error
	SealDBFile(ctx context.Context, libraryID LibraryID, workingPath, ciphertextPath string) error
}

// EncryptedObjectSealer is an optional EncryptedLibraryDBCipher extension: it
// seals one plaintext file under the same Library key that unseals the DB.
// ciphertextPath may equal plaintextPath; the write is atomic, so a crash
// leaves either the whole plaintext or the whole ciphertext (CORE-3761).
type EncryptedObjectSealer interface {
	SealObjectFile(ctx context.Context, libraryID LibraryID, plaintextPath, ciphertextPath, objectClass, immutableObjectID string) error
}

// EncryptedArtworkSealer is an optional EncryptedDerivativeReconciler
// extension. On every unseal whose cipher can seal objects, it seals the
// active artwork and kept upload originals of the Library's Media in place
// before the derivative reconcile removes the remaining plaintext, so an
// encrypt transition keeps manager-chosen artwork without a plaintext copy
// (CORE-3761). It must be idempotent: a crash part way through leaves sealed
// and plaintext members side by side, and the next unseal finishes the job.
type EncryptedArtworkSealer interface {
	SealEncryptedArtwork(ctx context.Context, libraryID LibraryID, keys []MediaDerivativeKey, sealer EncryptedObjectSealer) error
}

type encryptedLibraryDB struct {
	restorePending bool
	libraryID      LibraryID
	generation     uint64
	state          string
	writer         *sql.DB
	reader         *sql.DB
	ciphertextPath string
	workingPath    string
	quarantineKind string
	quarantine     string
}

func (s *Store) EncryptedLibraryDBRegistered(libraryID LibraryID) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	db := s.encryptedDBs[libraryID]
	return db != nil && db.state == "unsealed-registered" && db.writer != nil && db.reader != nil
}

func (s *Store) EncryptedLibraryDBLifecycleAvailable() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return !s.closed && !s.encryptedDBStopping && s.encryptedDBLifecycleEnable
}

func (s *Store) EncryptedLibraryDBQuarantine(libraryID LibraryID) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	db := s.encryptedDBs[libraryID]
	if db == nil || db.state != "failed-quarantined" {
		return "", false
	}
	return db.quarantine, true
}

func (s *Store) UnsealEncryptedLibraryDB(ctx context.Context, libraryID LibraryID, cipher EncryptedLibraryDBCipher) error {
	if libraryID == "" {
		return errors.New("library ID is required")
	}
	if cipher == nil {
		return errors.New("encrypted-library DB cipher is required")
	}
	reconciler, proceed, err := func() (EncryptedDerivativeReconciler, bool, error) {
		s.mu.RLock()
		defer s.mu.RUnlock()
		proceed, err := s.encryptedLibraryUnsealNeededLocked(libraryID)
		return s.encDerivativeReconciler, proceed, err
	}()
	if err != nil || !proceed {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Scratch is shared across libraries and needs no catalog snapshot. Run
	// its reconciliation before working files or a registered plane exist.
	if scratch, ok := reconciler.(interface {
		ReconcileEncryptedTranscodeScratch(context.Context, LibraryID) error
	}); ok {
		if err := scratch.ReconcileEncryptedTranscodeScratch(ctx, libraryID); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if proceed, err := s.encryptedLibraryUnsealNeededLocked(libraryID); err != nil || !proceed {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A plane can start sealed after a restart. Invalidate its previous
	// download grants before making it available again.
	if err := s.invalidateOfflinePackDownloadGrantsForLibraryLocked(ctx, libraryID); err != nil {
		return err
	}
	paths := s.encryptedLibraryDBPaths(libraryID)
	if err := os.MkdirAll(filepath.Dir(paths.ciphertext), 0o700); err != nil {
		return err
	}
	// A seal wipes the plaintext once its ciphertext is durable. The directories
	// that name that ciphertext must be durable too.
	for _, parent := range []string{s.encryptedDBRoot, filepath.Dir(s.encryptedDBRoot)} {
		if err := syncPublishedDirectory(parent); err != nil {
			return err
		}
	}
	if err := ensureEncryptedLibraryWorkingRoot(s.encryptedDBWorkingRoot); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(paths.working), 0o700); err != nil {
		return err
	}
	if leftovers, err := encryptedLibraryPlaintextLeftovers(filepath.Dir(paths.working), paths.working); err != nil {
		return err
	} else if len(leftovers) > 0 {
		s.quarantineEncryptedLibraryDBLocked(libraryID, encryptedLibraryLeftoverQuarantine)
		return fmt.Errorf("%w: %s", ErrEncryptedLibraryDBQuarantined, encryptedLibraryLeftoverQuarantine)
	}
	s.encryptedDBs[libraryID] = &encryptedLibraryDB{
		libraryID:      libraryID,
		state:          "unsealing",
		ciphertextPath: paths.ciphertext,
		workingPath:    paths.working,
	}
	if err := cipher.UnsealDBFile(ctx, libraryID, paths.ciphertext, paths.working); err != nil {
		return s.unwindEncryptedLibraryUnsealLocked(libraryID, nil, nil, paths.working, err)
	}
	writer, err := openEncryptedLibrarySQLiteWriter(paths.working, encryptedLibraryHealthName(libraryID), s.health)
	if err != nil {
		return s.unwindEncryptedLibraryUnsealLocked(libraryID, nil, nil, paths.working, err)
	}
	if err := migrateEncryptedLibrary(ctx, s.logger, writer, paths.working, paths.ciphertext, s.encryptedLibraryBackupDir(libraryID)); err != nil {
		return s.unwindEncryptedLibraryUnsealLocked(libraryID, nil, writer, paths.working, err)
	}
	// Only restored catalogs need this inventory pass. Keep the marker
	// until a successful seal has persisted any new paths.
	marker, statErr := os.Lstat(paths.ciphertext + managedRestoreSuffix)
	if statErr == nil {
		if !marker.Mode().IsRegular() {
			return s.unwindEncryptedLibraryUnsealLocked(libraryID, nil, writer, paths.working, errManagedReference)
		}
		if err := s.rebindManagedIngest(ctx, libraryID, writer); err != nil {
			return s.unwindEncryptedLibraryUnsealLocked(libraryID, nil, writer, paths.working, err)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return s.unwindEncryptedLibraryUnsealLocked(libraryID, nil, writer, paths.working, statErr)
	}
	reader, err := openEncryptedLibrarySQLiteReader(paths.working, encryptedLibraryHealthName(libraryID), s.health)
	if err != nil {
		return s.unwindEncryptedLibraryUnsealLocked(libraryID, nil, writer, paths.working, err)
	}
	s.encryptedDBs[libraryID] = &encryptedLibraryDB{
		libraryID:      libraryID,
		restorePending: statErr == nil,
		generation:     s.nextEncryptedLibraryGenerationLocked(),
		state:          "unsealed-registered",
		writer:         writer,
		reader:         reader,
		ciphertextPath: paths.ciphertext,
		workingPath:    paths.working,
	}
	if err := s.replayEntityFieldIndexesForEncryptedDBLocked(ctx, s.encryptedDBs[libraryID]); err != nil {
		return s.unwindEncryptedLibraryUnsealLocked(libraryID, reader, writer, paths.working, err)
	}
	// A rendition run that aborted while this Library was Sealed could not
	// record its failure, and a crash leaves the same residue: fail those rows
	// now so cache health stays honest. Runs still in flight keep their rows
	// (CORE-2054).
	plane := catalogPlane{libraryID: libraryID, encrypted: true, writer: writer, reader: reader}
	if _, err := s.failStalePlaybackRenditionGenerationsLocked(ctx, plane, timeNowUTC()); err != nil {
		return s.unwindEncryptedLibraryUnsealLocked(libraryID, reader, writer, paths.working, err)
	}
	// Snapshot-before-flip derivative reconcile (ADR-0045 §reconcile): the media
	// inventory is enumerable only now that the DB is registered, so this is the
	// exact point at which protected-plane derivative invariants can be
	// re-established. Fail closed — if the reconciler cannot re-protect/purge the
	// orphaned derivatives, unwind the registration (like the replay path above)
	// so the Library stays Sealed until an explicit lifecycle repair succeeds,
	// rather than serving a plane whose derivatives are unaccounted for.
	if reconciler != nil {
		err := s.reconcileArtworkCandidatePreviewsLocked(ctx)
		var keys []MediaDerivativeKey
		if err == nil {
			keys, err = s.snapshotEncryptedLibraryMediaLocked(ctx, s.encryptedDBs[libraryID])
		}
		// Seal kept artwork before the reconcile purges what is left in
		// plaintext. A cipher that cannot seal leaves the purge to remove it.
		if err == nil {
			sealer, canSeal := cipher.(EncryptedObjectSealer)
			artwork, sealsArtwork := reconciler.(EncryptedArtworkSealer)
			if canSeal && sealsArtwork {
				err = artwork.SealEncryptedArtwork(ctx, libraryID, keys, sealer)
			}
		}
		if err == nil {
			err = reconciler.ReconcileEncryptedDerivatives(ctx, libraryID, keys)
		}
		if err != nil {
			return s.unwindEncryptedLibraryUnsealLocked(libraryID, reader, writer, paths.working, err)
		}
	}
	// Last, and in two phases so no failure can unwind rows already removed
	// from catalog.db: every evacuation (CORE-0768 plaintext rows, CORE-0706
	// identification state and Unmatched Records) copies onto this plane first, then one shared
	// transaction deletes them all. A failure in either phase unwinds with
	// catalog.db still holding every row, and the next unseal retries. Profile
	// footprint erasures owed since the last seal apply first; their markers
	// clear in that same shared transaction.
	erasure, err := s.planeErasureEvacuationLocked(ctx, plane)
	if err != nil {
		return s.unwindEncryptedLibraryUnsealLocked(libraryID, reader, writer, paths.working, err)
	}
	plaintext, err := s.copyPlaintextEncryptedLibraryRowsLocked(ctx, plane)
	if err != nil {
		return s.unwindEncryptedLibraryUnsealLocked(libraryID, reader, writer, paths.working, err)
	}
	identification, err := s.copyIdentificationStateLocked(ctx, plane)
	if err != nil {
		return s.unwindEncryptedLibraryUnsealLocked(libraryID, reader, writer, paths.working, err)
	}
	unmatched, err := s.copyUnmatchedReviewStateLocked(ctx, plane)
	if err != nil {
		return s.unwindEncryptedLibraryUnsealLocked(libraryID, reader, writer, paths.working, err)
	}
	if err := s.commitEvacuationPlansLocked(ctx, libraryID, erasure, plaintext, identification, unmatched); err != nil {
		return s.unwindEncryptedLibraryUnsealLocked(libraryID, reader, writer, paths.working, err)
	}
	return nil
}

// BeginEncryptedLibraryShutdown freezes registration and snapshots open and
// quarantined planes. A failed interactive seal may still own a live key.
// Release the store lock before the caller acquires any library key leases.
func (s *Store) BeginEncryptedLibraryShutdown() []LibraryID {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.encryptedDBStopping = true
	var ids []LibraryID
	for id, db := range s.encryptedDBs {
		if db != nil && (db.state == "unsealed-registered" || db.state == "failed-quarantined") {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (s *Store) encryptedLibraryUnsealNeededLocked(libraryID LibraryID) (bool, error) {
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	if !s.encryptedDBLifecycleEnable {
		return false, ErrEncryptedLibraryDBDisabled
	}
	if db := s.encryptedDBs[libraryID]; db != nil {
		switch db.state {
		case "failed-quarantined":
			return false, fmt.Errorf("%w: %s", ErrEncryptedLibraryDBQuarantined, db.quarantine)
		case "unsealed-registered":
			return false, nil
		}
	}
	// Reject only new registration. A duplicate prepared unlock that already
	// holds the lease must keep its registered key for the pending checkpoint.
	// Returning an error for that no-op would make the manager drop the key.
	if s.encryptedDBStopping {
		return false, ErrClosed
	}
	return true, nil
}

func (s *Store) unwindEncryptedLibraryUnsealLocked(libraryID LibraryID, reader, writer *sql.DB, workingPath string, cause error) error {
	joined := cause
	if reader != nil {
		joined = errors.Join(joined, reader.Close())
	}
	if writer != nil {
		joined = errors.Join(joined, writer.Close())
	}
	cleanupErr := cleanupEncryptedLibraryWorkingDir(filepath.Dir(workingPath), workingPath)
	joined = errors.Join(joined, cleanupErr)
	if cleanupErr != nil {
		s.quarantineEncryptedLibraryDBWithKindLocked(libraryID, encryptedLibraryLeftoverQuarantine, cleanupErr.Error())
	} else {
		delete(s.encryptedDBs, libraryID)
	}
	return joined
}

func (s *Store) SealEncryptedLibraryDB(ctx context.Context, libraryID LibraryID, cipher EncryptedLibraryDBCipher) error {
	if libraryID == "" {
		return errors.New("library ID is required")
	}
	if cipher == nil {
		return errors.New("encrypted-library DB cipher is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if !s.encryptedDBLifecycleEnable {
		return ErrEncryptedLibraryDBDisabled
	}
	// Commit invalidation before closing the plane. The same store lock
	// excludes grant creation and consumption until the seal finishes.
	if err := s.invalidateOfflinePackDownloadGrantsForLibraryLocked(ctx, libraryID); err != nil {
		return err
	}
	db := s.encryptedDBs[libraryID]
	if db == nil {
		paths := s.encryptedLibraryDBPaths(libraryID)
		return cleanupEncryptedLibraryWorkingDir(filepath.Dir(paths.working), paths.working)
	}
	if db.state == "sealing" {
		return ErrClosed
	}
	if db.state == "failed-quarantined" {
		return fmt.Errorf("%w: %s", ErrEncryptedLibraryDBQuarantined, db.quarantine)
	}
	// Retry observations while the writer is still open, before the encrypted
	// snapshot and working-file cleanup. A failed retry leaves the DB usable.
	if err := s.flushSourceEndsLocked(ctx, libraryID); err != nil {
		return err
	}
	// Pending audit rows leave the plane before its key is the only way to
	// read them, so destroying a sealed Library keeps its audit (CORE-3792).
	// A failed carry leaves the DB usable and unsealed, like the retry above.
	if err := s.carryEncryptedActivityOutboxLocked(ctx, db); err != nil {
		return err
	}
	db.state = "sealing"
	// Transfer exclusive handle ownership before dropping the lock so
	// Store.Close cannot wait on or close a checkpointing plane twice.
	reader, writer := db.reader, db.writer
	db.reader, db.writer = nil, nil
	var cleanupErr error
	err := func() error {
		// Terminal registration and backups are frozen. The sealing plane
		// cannot obtain grants. Interactive seals retain serialization.
		if s.encryptedDBStopping {
			s.mu.Unlock()
			defer s.mu.Lock()
		}
		var closeErr error
		if reader != nil {
			closeErr = reader.Close()
		}
		if writer != nil {
			checkpointErr := checkpointEncryptedLibraryWAL(ctx, writer)
			closeErr = errors.Join(closeErr, checkpointErr, writer.Close())
		}
		if closeErr != nil {
			return closeErr
		}
		if err := cipher.SealDBFile(ctx, libraryID, db.workingPath, db.ciphertextPath); err != nil {
			return err
		}
		// Failure to retire the marker only repeats validation on next unlock.
		if db.restorePending {
			if err := os.Remove(db.ciphertextPath + managedRestoreSuffix); err != nil && !errors.Is(err, os.ErrNotExist) {
				s.logger.Warn("could not retire managed restore check")
			}
		}
		cleanupErr = cleanupEncryptedLibraryWorkingDir(filepath.Dir(db.workingPath), db.workingPath)
		return nil
	}()
	if err != nil {
		s.quarantineEncryptedLibraryDBLocked(libraryID, err.Error())
		return err
	}
	if cleanupErr != nil {
		s.quarantineEncryptedLibraryDBWithKindLocked(libraryID, encryptedLibraryLeftoverQuarantine, cleanupErr.Error())
		return cleanupErr
	}
	delete(s.encryptedDBs, libraryID)
	return nil
}

func (s *Store) RewrapEncryptedLibraryDB(ctx context.Context, libraryID LibraryID, rewrap func(string) error) error {
	if libraryID == "" {
		return errors.New("library ID is required")
	}
	if rewrap == nil {
		return errors.New("encrypted-library DB rewrap is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if !s.encryptedDBLifecycleEnable {
		return ErrEncryptedLibraryDBDisabled
	}
	if db := s.encryptedDBs[libraryID]; db != nil {
		if db.state == "failed-quarantined" {
			return fmt.Errorf("%w: %s", ErrEncryptedLibraryDBQuarantined, db.quarantine)
		}
		return errors.New("encrypted-library DB must be sealed before rewrap")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	paths := s.encryptedLibraryDBPaths(libraryID)
	if _, err := os.Stat(paths.ciphertext); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := rewrap(paths.ciphertext); err != nil {
		s.quarantineEncryptedLibraryDBLocked(libraryID, err.Error())
		return err
	}
	return nil
}

func (s *Store) RepairEncryptedLibraryDBQuarantine(ctx context.Context, libraryID LibraryID, cipher EncryptedLibraryDBCipher) error {
	if libraryID == "" {
		return errors.New("library ID is required")
	}
	if cipher == nil {
		return errors.New("encrypted-library DB cipher is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if !s.encryptedDBLifecycleEnable {
		return ErrEncryptedLibraryDBDisabled
	}
	db := s.encryptedDBs[libraryID]
	if db == nil {
		return nil
	}
	if db.state != "failed-quarantined" {
		return nil
	}
	if db.quarantineKind != encryptedLibraryLeftoverQuarantine {
		return fmt.Errorf("%w: %s", ErrEncryptedLibraryDBQuarantined, db.quarantine)
	}
	return s.repairEncryptedLibraryPlaintextQuarantineLocked(ctx, libraryID, cipher)
}

func migrateEncryptedLibrary(ctx context.Context, logger *slog.Logger, db *sql.DB, workingPath, ciphertextPath, backupDir string) error {
	if logger == nil {
		logger = slog.Default()
	}
	set, err := loadEncryptedLibraryMigrations()
	if err != nil {
		return err
	}
	_, err = set.migrate(ctx, logger, db, workingPath, encryptedLibraryDBLabel, backupDir,
		func(ctx context.Context, logger *slog.Logger, db *sql.DB, dbPath string, name string, backupDir string) error {
			return backupEncryptedLibraryCiphertext(ctx, logger, ciphertextPath, name, backupDir)
		})
	if err != nil {
		return err
	}
	return migrateLegacyEncryptedLibraryPluginIDs(ctx, db)
}

func backupEncryptedLibraryCiphertext(ctx context.Context, logger *slog.Logger, ciphertextPath, name, backupDir string) error {
	if _, err := os.Stat(ciphertextPath); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return err
	}
	stem := timeNowUTC().Format("20060102T150405.000000000Z") + "-" + name
	backupPath := filepath.Join(backupDir, stem+encryptedLibraryDBCipherExt)
	if err := copyFile0600(ciphertextPath, backupPath); err != nil {
		return err
	}
	// copyFile0600 makes the backup bytes durable before publishing the name.
	// Persist the containing directory entry as well before migration can
	// proceed: without this barrier a crash may lose the rollback copy after we
	// have logged it as written and started changing the working database.
	if err := syncPublishedDirectory(backupDir); err != nil {
		return err
	}
	logger.InfoContext(ctx, "encrypted-library pre-migration ciphertext backup written", "database", name, "path", backupPath)
	return nil
}

// reconcileEncryptedLibraryDBs finishes interrupted seals and quarantines
// plaintext leftovers. It changes the working directory, so never open a data
// directory that another process may be sealing.
func (s *Store) reconcileEncryptedLibraryDBs(ctx context.Context) error {
	if err := os.MkdirAll(s.encryptedDBRoot, 0o700); err != nil {
		return err
	}
	if err := ensureEncryptedLibraryWorkingRoot(s.encryptedDBWorkingRoot); err != nil {
		return err
	}
	entries, err := os.ReadDir(s.encryptedDBWorkingRoot)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == cacheDirTagName {
			continue
		}
		if !entry.IsDir() {
			continue
		}
		libraryID := LibraryID(entry.Name())
		dir := filepath.Join(s.encryptedDBWorkingRoot, entry.Name())
		working := filepath.Join(dir, "working.db")
		// If a failed wipe leaves the file, the scan below quarantines it.
		if err := finishSealedWorkingWipe(encryptedLibraryDBPaths{
			ciphertext: filepath.Join(s.encryptedDBRoot, entry.Name(), "encrypted_library"+encryptedLibraryDBCipherExt),
			working:    working,
		}); err != nil && s.logger != nil {
			s.logger.WarnContext(ctx, "encrypted-library sealed working copy not wiped", "libraryID", libraryID, "error", err)
		}
		leftovers, err := encryptedLibraryPlaintextLeftovers(dir, working)
		if err != nil {
			return err
		}
		if len(leftovers) == 0 {
			// A kill before the last step of a seal leaves an empty directory.
			// Recovery of another library would refuse it as unknown work.
			_ = os.Remove(dir)
			continue
		}
		s.encryptedDBs[libraryID] = &encryptedLibraryDB{
			libraryID:      libraryID,
			state:          "failed-quarantined",
			workingPath:    working,
			quarantineKind: encryptedLibraryLeftoverQuarantine,
			quarantine:     encryptedLibraryLeftoverQuarantine,
		}
		if s.logger != nil {
			s.logger.WarnContext(ctx, "encrypted-library DB quarantined at startup", "libraryID", libraryID, "leftovers", len(leftovers))
		}
	}
	return nil
}

func (s *Store) repairEncryptedLibraryPlaintextQuarantineLocked(ctx context.Context, libraryID LibraryID, cipher EncryptedLibraryDBCipher) error {
	paths := s.encryptedLibraryDBPaths(libraryID)
	switch _, err := os.Stat(paths.working); {
	case err == nil:
		// Recover and checkpoint any committed WAL frames before sealing so a
		// crash between a protected-plane commit and cleanup cannot lose data.
		writer, err := openEncryptedLibrarySQLiteWriter(paths.working, "", nil)
		if err != nil {
			return fmt.Errorf("%w: %s: %v", ErrEncryptedLibraryDBQuarantined, encryptedLibraryLeftoverQuarantine, err)
		}
		checkpointErr := checkpointEncryptedLibraryWAL(ctx, writer)
		closeErr := writer.Close()
		if err := errors.Join(checkpointErr, closeErr); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrEncryptedLibraryDBQuarantined, encryptedLibraryLeftoverQuarantine, err)
		}
	case !os.IsNotExist(err):
		return fmt.Errorf("%w: %s: %v", ErrEncryptedLibraryDBQuarantined, encryptedLibraryLeftoverQuarantine, err)
	}
	if err := cipher.SealDBFile(ctx, libraryID, paths.working, paths.ciphertext); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrEncryptedLibraryDBQuarantined, encryptedLibraryLeftoverQuarantine, err)
	}
	if err := cleanupEncryptedLibraryWorkingDir(filepath.Dir(paths.working), paths.working); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrEncryptedLibraryDBQuarantined, encryptedLibraryLeftoverQuarantine, err)
	}
	delete(s.encryptedDBs, libraryID)
	return nil
}

func checkpointEncryptedLibraryWAL(ctx context.Context, db *sql.DB) error {
	var busy, logFrames, checkpointed int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
		return fmt.Errorf("wal_checkpoint(TRUNCATE): %w", err)
	}
	if busy != 0 || checkpointed != logFrames {
		return fmt.Errorf("incomplete wal_checkpoint(TRUNCATE): busy=%d log=%d checkpointed=%d", busy, logFrames, checkpointed)
	}
	return nil
}

func (s *Store) quarantineEncryptedLibraryDBLocked(libraryID LibraryID, reason string) {
	s.quarantineEncryptedLibraryDBWithKindLocked(libraryID, reason, reason)
}

func (s *Store) quarantineEncryptedLibraryDBWithKindLocked(libraryID LibraryID, kind, detail string) {
	paths := s.encryptedLibraryDBPaths(libraryID)
	s.encryptedDBs[libraryID] = &encryptedLibraryDB{
		libraryID:      libraryID,
		state:          "failed-quarantined",
		ciphertextPath: paths.ciphertext,
		workingPath:    paths.working,
		quarantineKind: kind,
		quarantine:     detail,
	}
}

func (s *Store) nextEncryptedLibraryGenerationLocked() uint64 {
	var max uint64
	for _, db := range s.encryptedDBs {
		if db.generation > max {
			max = db.generation
		}
	}
	return max + 1
}

type encryptedLibraryDBPaths struct {
	ciphertext string
	working    string
}

func (s *Store) encryptedLibraryDBPaths(libraryID LibraryID) encryptedLibraryDBPaths {
	component := safeLibraryPathComponent(libraryID)
	return encryptedLibraryDBPaths{
		ciphertext: filepath.Join(s.encryptedDBRoot, component, "encrypted_library"+encryptedLibraryDBCipherExt),
		working:    filepath.Join(s.encryptedDBWorkingRoot, component, "working.db"),
	}
}

// encryptedLibraryBackupDir holds the Library's pre-migration ciphertext backups.
func (s *Store) encryptedLibraryBackupDir(libraryID LibraryID) string {
	return filepath.Join(s.dataDir, "backups", "pre-migration", "encrypted-library", safeLibraryPathComponent(libraryID))
}

func ensureEncryptedLibraryWorkingRoot(root string) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	tag := filepath.Join(root, cacheDirTagName)
	if _, err := os.Stat(tag); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(tag, []byte(cacheDirTagHeader+"# Beamfall encrypted-library plaintext working area.\n"), 0o600)
}

// openEncryptedLibrarySQLiteWriter opens an unsealed working copy's writer.
// With health set, a corruption error latches the store's health exactly as
// on the catalog and events databases, and writes are refused (CORE-0483).
func openEncryptedLibrarySQLiteWriter(path, name string, health *sqliteHealth) (*sql.DB, error) {
	return openSQLiteWriterHandle(path, encryptedLibrarySQLiteTempPragmas(filepath.Dir(path)), name, health)
}

func openEncryptedLibrarySQLiteReader(path, name string, health *sqliteHealth) (*sql.DB, error) {
	return openSQLiteReaderHandle(path, encryptedLibrarySQLiteTempPragmas(filepath.Dir(path)), name, health)
}

// encryptedLibraryHealthName names an encrypted library's database in
// corruption reports without exposing the Library name.
func encryptedLibraryHealthName(libraryID LibraryID) string {
	return "encrypted-library " + string(libraryID)
}

func encryptedLibrarySQLiteTempPragmas(dir string) []string {
	return []string{
		"temp_store(FILE)",
		"temp_store_directory(" + sqliteQuote(dir) + ")",
	}
}

func sqliteQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// sealedWorkingSuffix marks a working copy that the cipher renamed after its
// ciphertext became durable. Keep it in step with internal/libencrypt.
const sealedWorkingSuffix = ".sealed"

// finishSealedWorkingWipe completes a wipe that a kill interrupted. The
// published ciphertext already holds every change, so the renamed plaintext is
// not evidence of unsealed work. Without a ciphertext, leave it for quarantine.
func finishSealedWorkingWipe(paths encryptedLibraryDBPaths) error {
	sealed := paths.working + sealedWorkingSuffix
	if info, err := os.Lstat(sealed); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return nil
	}
	if info, err := os.Stat(paths.ciphertext); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil
	}
	if err := wipeOrRemoveFile(sealed); err != nil {
		return err
	}
	// A finished seal leaves no directory. Any other file here keeps it.
	_ = os.Remove(filepath.Dir(sealed))
	return nil
}

func encryptedLibraryPlaintextLeftovers(dir, workingPath string) ([]string, error) {
	var leftovers []string
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dir {
			return nil
		}
		if entry.Name() == cacheDirTagName {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		leftovers = append(leftovers, path)
		return nil
	})
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return leftovers, nil
}

var cleanupEncryptedLibraryWorkingDir = cleanupEncryptedLibraryWorkingDirDefault

func cleanupEncryptedLibraryWorkingDirDefault(dir, workingPath string) error {
	leftovers, err := encryptedLibraryPlaintextLeftovers(dir, workingPath)
	if err != nil {
		return err
	}
	var joined error
	for _, path := range leftovers {
		joined = errors.Join(joined, wipeOrRemoveFile(path))
	}
	if joined != nil {
		return joined
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return os.Remove(dir)
	}
	return nil
}

func wipeOrRemoveFile(path string) error {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return os.RemoveAll(path)
	}
	var wipeErr error
	f, err := os.OpenFile(path, os.O_WRONLY, 0o600) //nolint:gosec // server-owned plaintext leftover in the encrypted-library working or partial backup directory
	if err != nil {
		wipeErr = fmt.Errorf("wipe %s: %w", path, err)
	} else {
		zeros := make([]byte, 32*1024)
		remaining := info.Size()
		for remaining > 0 {
			n := int64(len(zeros))
			if n > remaining {
				n = remaining
			}
			if _, writeErr := f.Write(zeros[:n]); writeErr != nil {
				err = writeErr
				break
			}
			remaining -= n
		}
		if syncErr := f.Sync(); err == nil {
			err = syncErr
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			wipeErr = fmt.Errorf("wipe %s: %w", path, err)
		}
	}
	return errors.Join(wipeErr, os.Remove(path))
}

func copyFile0600(src, dst string) error {
	in, err := os.Open(src) //nolint:gosec // server-owned database, encrypted-library or operational file, or a source confined to a verified backup set
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, tmpName, err := createPrivateStagingFile(filepath.Dir(dst))
	if err != nil {
		return err
	}
	// Every failure after creation, including the final rename, must remove the
	// private staging file. Stop owning the temporary name once rename publishes
	// it, so cleanup can never race a later creation that happens to reuse it.
	published := false
	defer func() {
		if !published {
			removePrivateStagingFile(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := publishPrivateFile(tmpName, dst); err != nil {
		return err
	}
	published = true
	return nil
}

// removePrivateStagingFile removes only the named entry through its parent
// directory descriptor. The private staging-file creator supplied the name,
// and Root keeps cleanup confined to that directory even if the path is
// replaced concurrently.
func removePrivateStagingFile(path string) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.Remove(filepath.Base(path))
}

func safeLibraryPathComponent(libraryID LibraryID) string {
	var b strings.Builder
	for _, r := range string(libraryID) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func timeNowUTC() time.Time {
	return time.Now().UTC()
}
