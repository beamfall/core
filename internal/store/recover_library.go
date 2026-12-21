package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

var errUnsafeRecovery = errors.New("ambiguous encrypted catalog recovery")

// CheckLibraryRecoverySource refuses pending restore transactions under the
// offline server lock, before copying any portion of the data directory.
func CheckLibraryRecoverySource(source string) error {
	return refuseInterruptedRestorePublish(source)
}

// RecoverStagedLibrary is only for an offline private clone. Never promote
// unauthenticated working bytes over an operator's original ciphertext.
func (s *Store) RecoverStagedLibrary(ctx context.Context, id LibraryID, cipher EncryptedLibraryDBCipher) error {
	s.mu.RLock()
	single := len(s.encryptedDBs) == 1
	s.mu.RUnlock()
	if id == "" || safeLibraryPathComponent(id) != string(id) || !single {
		return errUnsafeRecovery
	}
	if _, ok := s.EncryptedLibraryDBQuarantine(id); !ok {
		return errUnsafeRecovery
	}
	paths := s.encryptedLibraryDBPaths(id)
	entries, err := os.ReadDir(s.encryptedDBWorkingRoot)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == cacheDirTagName && entry.Type().IsRegular() {
			continue
		}
		if entry.Name() != string(id) || !entry.IsDir() {
			return errUnsafeRecovery
		}
	}
	files, err := os.ReadDir(filepath.Dir(paths.working))
	if err != nil {
		return err
	}
	for _, file := range files {
		switch file.Name() {
		case "working.db", "working.db-wal", "working.db-shm":
		default:
			return errUnsafeRecovery
		}
		if !file.Type().IsRegular() {
			return errUnsafeRecovery
		}
	}
	if info, e := os.Stat(paths.working); e != nil || info.Size() == 0 {
		return errUnsafeRecovery
	}
	// The old seal may be absent before a library's first checkpoint.
	if _, e := os.Stat(paths.ciphertext); e == nil {
		if _, err = verifyCatalogSeal(ctx, id, paths.ciphertext, cipher); err != nil {
			return err
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if err = s.validateWorkingCatalog(ctx, paths.working, id); err != nil {
		return err
	}
	_, digest, err := fileSizeAndSHA256(paths.working)
	if err != nil {
		return err
	}
	if err = s.RepairEncryptedLibraryDBQuarantine(ctx, id, cipher); err != nil {
		return err
	}
	got, err := verifyCatalogSeal(ctx, id, paths.ciphertext, cipher)
	if err != nil || got != digest {
		return errUnsafeRecovery
	}
	return nil
}

// CheckStagedRecoveryLogs must run before opening a staged store. Otherwise
// SQLite could ignore an unreadable privilege change before authentication.
func CheckStagedRecoveryLogs(ctx context.Context, stage string) error {
	for _, name := range []string{"catalog.db", "events.db"} {
		path := filepath.Join(stage, "db", name)
		if info, e := os.Stat(path); e != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return errUnsafeRecovery
		}
		if err := checkpointRecoveryLog(ctx, path); err != nil {
			return err
		}
	}
	return nil
}

func checkpointRecoveryLog(ctx context.Context, path string) (err error) {
	// Record the physical log before SQLite can discard a damaged tail.
	// Rebuild the transient WAL index only in this private offline copy.
	var logBytes int64
	if info, e := os.Stat(path + "-wal"); e == nil {
		logBytes = info.Size()
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if e := os.Remove(path + "-shm"); e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	db, err := openEncryptedLibrarySQLiteWriter(path, "", nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if logBytes != 0 {
		var pageSize, busy, frames, applied int64
		if err = db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
			return err
		}
		if err = db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(FULL)").Scan(&busy, &frames, &applied); err != nil {
			return err
		}
		// SQLite WAL format has a 32-byte header and a 24-byte frame header.
		// An uncommitted or recycled tail is ambiguous too. Keep the original.
		if busy != 0 || frames < 1 || frames != applied || logBytes != 32+frames*(24+pageSize) {
			return errUnsafeRecovery
		}
	}
	return checkpointEncryptedLibraryWAL(ctx, db)
}

func (s *Store) validateWorkingCatalog(ctx context.Context, path string, id LibraryID) (err error) {
	if err = checkpointRecoveryLog(ctx, path); err != nil {
		return err
	}
	db, err := openEncryptedLibrarySQLiteWriter(path, "", nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var check string
	if err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&check); err != nil || check != "ok" {
		return errUnsafeRecovery
	}
	// Use the normal checksum-verified migrations on the private copy before
	// querying ownership columns added by later versions.
	if err = migrateEncryptedLibrary(ctx, s.logger, db, path, s.encryptedLibraryDBPaths(id).ciphertext, s.encryptedLibraryBackupDir(id)); err != nil {
		return err
	}
	if err = checkDatabaseIntegrity(ctx, db); err != nil {
		return errUnsafeRecovery
	}
	// Empty or mixed ownership is insufficient evidence for offline repair.
	var owned bool
	err = db.QueryRowContext(ctx, `
 SELECT EXISTS(SELECT 1 FROM media WHERE library_id=?1)
 AND NOT EXISTS (
   SELECT 1 FROM (
     SELECT library_id FROM media
     UNION ALL SELECT library_id FROM entity
     UNION ALL SELECT library_id FROM collection
     UNION ALL SELECT library_id FROM smart_collection
     UNION ALL SELECT library_id FROM saved_filter
     UNION ALL SELECT library_id FROM saved_station
     UNION ALL SELECT library_id FROM channel
     UNION ALL SELECT library_id FROM subscription
     UNION ALL SELECT library_id FROM unmatched_record WHERE library_id IS NOT NULL
     UNION ALL SELECT owner_library_id FROM media_artwork_action WHERE owner_library_id != ''
     UNION ALL SELECT managed_library_id FROM media_file_sidecar_caption WHERE managed_library_id != ''
   ) WHERE library_id IS NOT ?1
 )`, id).Scan(&owned)
	if err != nil || !owned {
		return errUnsafeRecovery
	}
	return checkpointEncryptedLibraryWAL(ctx, db)
}

func verifyCatalogSeal(ctx context.Context, id LibraryID, path string, cipher EncryptedLibraryDBCipher) (string, error) {
	dir, err := os.MkdirTemp(filepath.Dir(path), ".verify-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	verified := filepath.Join(dir, "catalog")
	if err = cipher.UnsealDBFile(ctx, id, path, verified); err != nil {
		return "", err
	}
	_, digest, err := fileSizeAndSHA256(verified)
	return digest, err
}

// SyncLibraryRecovery flushes the complete copy and its directory entries
// bottom-up, including newly written path relocation markers, before rename.
func SyncLibraryRecovery(stage string) error { return syncTree(stage) }

// FinishLibraryRecovery applies the same authority reset and first-unlock
// relocation markers as backup restore, only after closing the staged store.
func FinishLibraryRecovery(ctx context.Context, stage string) error {
	db := filepath.Join(stage, "db")
	if err := clearRestoredTemporaryAccess(ctx, filepath.Join(db, "catalog.db")); err != nil {
		return err
	}
	if err := refreshRestoredHistoryTokens(ctx, filepath.Join(db, "events.db")); err != nil {
		return err
	}
	root := filepath.Join(db, "encrypted-library")
	dirs, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		path := filepath.Join(root, dir.Name(), "encrypted_library"+encryptedLibraryDBCipherExt)
		if _, e := os.Stat(path); errors.Is(e, os.ErrNotExist) {
			continue
		} else if e != nil {
			return e
		}
		if err = writeFileSync0600(path+managedRestoreSuffix, nil); err != nil {
			return err
		}
	}
	return nil
}
