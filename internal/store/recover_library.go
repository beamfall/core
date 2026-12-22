package store

import (
	"context"
	"encoding/binary"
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
		if busy != 0 || frames < 1 || frames != applied {
			return errUnsafeRecovery
		}
		if err = checkRecoveryLogTail(path+"-wal", logBytes, pageSize, frames); err != nil {
			return err
		}
	}
	return checkpointEncryptedLibraryWAL(ctx, db)
}

// SQLite WAL format: a 32-byte header, then frames of a 24-byte header and a page.
const (
	walHeaderBytes      = 32
	walFrameHeaderBytes = 24
)

// checkRecoveryLogTail accounts for every byte after the last committed frame.
// SQLite restarts a checkpointed log in place without shrinking it, so frames
// from an earlier generation, which carry other salts, are normal there. A
// tail that could belong to the current generation is damaged or uncommitted.
func checkRecoveryLogTail(path string, logBytes, pageSize, frames int64) (err error) {
	frameBytes := walFrameHeaderBytes + pageSize
	tail := walHeaderBytes + frames*frameBytes
	if logBytes == tail {
		return nil
	}
	// The first tail frame must be whole to prove where it came from.
	if logBytes < tail+frameBytes {
		return errUnsafeRecovery
	}
	log, err := os.Open(path) //nolint:gosec // WAL sibling of a server-owned database in the private staging copy
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, log.Close()) }()
	header := make([]byte, walHeaderBytes)
	last := make([]byte, walFrameHeaderBytes)
	first := make([]byte, frameBytes)
	for _, read := range []struct {
		buf []byte
		at  int64
	}{{header, 0}, {last, tail - frameBytes}, {first, tail}} {
		if _, err = log.ReadAt(read.buf, read.at); err != nil {
			return err
		}
	}
	// Frame checksums chain within a generation but do not cover the salts.
	// A frame that continues the chain is current even if its salts are damaged.
	if walFrameContinues(header, last, first) {
		return errUnsafeRecovery
	}
	// SQLite adds one to the first salt at each restart and overwrites from the
	// front, so a genuine tail is older than the header and only gets older. A
	// current, zeroed or out-of-order frame means a write was lost or damaged.
	current := binary.BigEndian.Uint32(header[16:])
	age := int32(1)
	frame := make([]byte, walFrameHeaderBytes)
	for at := tail; at+walFrameHeaderBytes <= logBytes; at += frameBytes {
		if _, err = log.ReadAt(frame, at); err != nil {
			return err
		}
		// Subtract as unsigned: the salt starts at a random value and can wrap.
		older := int32(current - binary.BigEndian.Uint32(frame[8:])) //nolint:gosec // serial-number comparison
		if older < age || [8]byte(frame[8:16]) == [8]byte{} {
			return errUnsafeRecovery
		}
		age = older
	}
	return nil
}

// walFrameContinues reports whether frame carries the checksum SQLite would
// have written for it directly after the frame that starts with last.
func walFrameContinues(header, last, frame []byte) bool {
	var order binary.ByteOrder = binary.LittleEndian
	if header[3]&1 != 0 {
		order = binary.BigEndian
	}
	s0, s1 := binary.BigEndian.Uint32(last[16:]), binary.BigEndian.Uint32(last[20:])
	for _, part := range [][]byte{frame[:8], frame[walFrameHeaderBytes:]} {
		for i := 0; i+8 <= len(part); i += 8 {
			s0 += order.Uint32(part[i:]) + s1
			s1 += order.Uint32(part[i+4:]) + s0
		}
	}
	return s0 == binary.BigEndian.Uint32(frame[16:]) && s1 == binary.BigEndian.Uint32(frame[20:])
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
