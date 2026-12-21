package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

var errUnsafeRecovery = errors.New("ambiguous encrypted catalog recovery")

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
		if entry.Name() != cacheDirTagName && entry.Name() != string(id) {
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
	if err = validateWorkingCatalog(ctx, paths.working, id); err != nil {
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

func validateWorkingCatalog(ctx context.Context, path string, id LibraryID) (err error) {
	db, err := openEncryptedLibrarySQLiteWriter(path, "", nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var check string
	if err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&check); err != nil || check != "ok" {
		return errUnsafeRecovery
	}
	// Empty or mixed ownership is insufficient evidence for offline repair.
	var owned bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM media WHERE library_id=?)
 AND NOT EXISTS(SELECT 1 FROM media WHERE library_id IS NOT ?)
 AND NOT EXISTS(SELECT 1 FROM entity WHERE library_id IS NOT ?)
 AND NOT EXISTS(SELECT 1 FROM subscription WHERE library_id IS NOT ?)
 AND NOT EXISTS(SELECT 1 FROM unmatched_record WHERE library_id IS NOT NULL AND library_id != ?)`, id, id, id, id, id).Scan(&owned)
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
