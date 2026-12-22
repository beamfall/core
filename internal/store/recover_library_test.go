package store

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecoverLibraryMixedOwnership(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	must(err)
	const id LibraryID = "library-local"
	must(s.SetLibraryBacking(ctx, id, false, true))
	must(s.UnsealEncryptedLibraryDB(ctx, id, copyEncryptedLibraryDBCipher{}))
	_, _, err = s.ImportMediaFile(ctx, encryptedImport(id, "sha256:4941", "/test/fixture.mkv"))
	must(err)
	album, err := s.CreateCollection(ctx, Collection{LibraryID: id, Name: "test"}, time.Now())
	must(err)
	path := s.encryptedLibraryDBPaths(id).working
	must(s.Close())
	must(s.validateWorkingCatalog(ctx, path, id))
	db, err := openEncryptedLibrarySQLiteWriter(path, "", nil)
	must(err)
	// Freeze a committed change while the WAL still owns the update.
	_, err = db.ExecContext(ctx, "UPDATE collection SET name=? WHERE id=?", "committed", album.ID)
	must(err)
	frozen := t.TempDir()
	valid := filepath.Join(frozen, "valid")
	damaged := filepath.Join(frozen, "damaged")
	for _, target := range []string{valid, damaged} {
		must(copyFile0600(path, target))
		must(copyFile0600(path+"-wal", target+"-wal"))
	}
	must(s.validateWorkingCatalog(ctx, valid, id))
	orphan, err := openEncryptedLibrarySQLiteWriter(valid, "", nil)
	must(err)
	conn, err := orphan.Conn(ctx)
	must(err)
	_, err = conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF")
	must(err)
	_, err = conn.ExecContext(ctx, "INSERT INTO media_field_int(media_id,field,field_type,value) VALUES('missing','fixture','int',1)")
	must(err)
	must(conn.Close())
	must(orphan.Close())
	if err = s.validateWorkingCatalog(ctx, valid, id); !errors.Is(err, errUnsafeRecovery) {
		t.Fatalf("orphan accepted: %v", err)
	}
	log, err := os.OpenRoot(frozen)
	must(err)
	defer log.Close()
	b, err := log.ReadFile("damaged-wal")
	must(err)
	if len(b) < 56 {
		t.Fatal("missing WAL frame")
	}
	b[len(b)-1] ^= 1
	must(log.WriteFile("damaged-wal", b, 0600))
	if err = s.validateWorkingCatalog(ctx, damaged, id); !errors.Is(err, errUnsafeRecovery) {
		t.Fatalf("damaged WAL accepted: %v", err)
	}
	result, err := db.ExecContext(ctx, "UPDATE collection SET library_id=? WHERE id=?", "other", album.ID)
	must(err)
	n, err := result.RowsAffected()
	must(err)
	must(db.Close())
	if n != 1 {
		t.Fatal("fixture did not change")
	}
	if err = s.validateWorkingCatalog(ctx, path, id); !errors.Is(err, errUnsafeRecovery) {
		t.Fatalf("mixed ownership accepted: %v", err)
	}
}

func TestRecoverLibraryRejectsDamagedAuthorityWAL(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	source := migratedDataDir(t)
	st, err := Open(ctx, source, Options{})
	must(err)
	defer st.Close()
	must(st.SetAdminPassword(ctx, "prior-password-fixture", time.Now()))
	must(checkpointEncryptedLibraryWAL(ctx, st.catalogW))
	must(st.SetAdminPassword(ctx, "rotated-password-fixture", time.Now()))
	must(st.VerifyAdminPassword(ctx, "rotated-password-fixture"))
	for _, damage := range []bool{false, true} {
		stage := t.TempDir()
		dir := filepath.Join(stage, "db")
		must(os.Mkdir(dir, 0700))
		for _, file := range []string{"catalog.db", "events.db", "catalog.db-wal"} {
			must(copyFile0600(filepath.Join(source, "db", file), filepath.Join(dir, file)))
		}
		if damage {
			root, err := os.OpenRoot(dir)
			must(err)
			b, err := root.ReadFile("catalog.db-wal")
			must(err)
			if len(b) < 56 {
				t.Fatal("missing credential transaction")
			}
			b[len(b)-1] ^= 1
			must(root.WriteFile("catalog.db-wal", b, 0600))
			must(root.Close())
			if err = CheckStagedRecoveryLogs(ctx, stage); !errors.Is(err, errUnsafeRecovery) {
				t.Fatalf("damaged authority log accepted: %v", err)
			}
		} else {
			must(CheckStagedRecoveryLogs(ctx, stage))
			check, err := OpenCatalogForInspection(ctx, stage)
			must(err)
			must(check.VerifyAdminPassword(ctx, "rotated-password-fixture"))
			must(check.Close())
		}
	}
}

func TestRecoverLibraryPreManagedSidecarSchema(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(ctx, migratedDataDir(t), Options{EnableEncryptedLibraryDBLifecycle: true})
	must(err)
	defer s.Close()
	const id = "library-local"
	path := s.encryptedLibraryDBPaths(id).working
	must(os.MkdirAll(filepath.Dir(path), 0700))
	db, err := openEncryptedLibrarySQLiteWriter(path, "", nil)
	must(err)
	set, err := loadEncryptedLibraryMigrations()
	must(err)
	set.files = set.files[:40]
	_, err = set.migrate(ctx, s.logger, db, path, encryptedLibraryDBLabel, s.encryptedLibraryBackupDir(id), backupDatabase)
	must(err)
	_, err = db.ExecContext(ctx, "INSERT INTO media(id,library_id,title,duration_seconds,container,codec) VALUES('test',?,'Legacy',60,'mkv','h264')", id)
	must(err)
	must(db.Close())
	must(s.validateWorkingCatalog(ctx, path, id))
}

// SQLite reuses a checkpointed log from the front without shrinking it. Older
// frames then follow the committed ones in a healthy catalog.
func TestRecoveryLogAcceptsOnlyAnOlderTail(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "working.db")
	db, err := openEncryptedLibrarySQLiteWriter(path, "", nil)
	must(err)
	defer db.Close()
	_, err = db.ExecContext(ctx, "CREATE TABLE fixture(id INTEGER PRIMARY KEY, body BLOB)")
	must(err)
	var pageSize int64
	must(db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize))
	frameBytes := walFrameHeaderBytes + pageSize
	// Pass the automatic checkpoint twice, so the tail spans generations.
	last := 0
	insert := func(pages int) {
		last++
		_, err := db.ExecContext(ctx, "INSERT INTO fixture VALUES(?, randomblob(?))", last, int64(pages)*pageSize)
		must(err)
	}
	insert(1200)
	insert(1100)
	insert(3)
	// End on a one-frame transaction. Damage to it leaves a valid commit before
	// it, so only the tail check can refuse the log.
	insert(0)
	wal, err := os.ReadFile(path + "-wal") // #nosec G304 -- test-owned temporary path
	must(err)
	current := binary.BigEndian.Uint32(wal[16:])
	saltAt := func(frame int64) uint32 { return binary.BigEndian.Uint32(wal[walHeaderBytes+frame*frameBytes+8:]) }
	var frames int64
	for saltAt(frames) == current {
		frames++
	}
	if frames < 2 || int64(len(wal)) < walHeaderBytes+(frames+3)*frameBytes {
		t.Fatalf("log did not wrap: %d current frames in %d bytes", frames, len(wal))
	}
	tail := walHeaderBytes + frames*frameBytes

	for name, test := range map[string]struct {
		edit func([]byte) []byte
		safe bool
	}{
		"healthy":        {func(b []byte) []byte { return b }, true},
		"size limit cut": {func(b []byte) []byte { return b[:tail+frameBytes+100] }, true},
		"damaged last frame": {func(b []byte) []byte {
			b[tail-1] ^= 1
			return b
		}, false},
		"damaged last frame and salts": {func(b []byte) []byte {
			b[tail-frameBytes+8] ^= 1
			return b
		}, false},
		"damaged last frame with an older salt": {func(b []byte) []byte {
			binary.BigEndian.PutUint32(b[tail-frameBytes+8:], current-1)
			return b[:tail]
		}, false},
		"damaged earlier frame": {func(b []byte) []byte {
			b[walHeaderBytes+walFrameHeaderBytes] ^= 1
			return b
		}, false},
		"uncommitted": {func(b []byte) []byte {
			clear(b[tail-frameBytes+4 : tail-frameBytes+8])
			return b
		}, false},
		"current frame in tail": {func(b []byte) []byte {
			copy(b[tail+frameBytes+8:], b[16:24])
			return b
		}, false},
		"zeroed tail": {func(b []byte) []byte {
			clear(b[tail:])
			return b
		}, false},
		"short tail": {func(b []byte) []byte { return b[:tail+frameBytes-1] }, false},
		"newer tail": {func(b []byte) []byte {
			binary.BigEndian.PutUint32(b[tail+8:], current+1)
			return b
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			copied := filepath.Join(t.TempDir(), "working.db")
			if err := copyFile0600(path, copied); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(copied+"-wal", test.edit(append([]byte(nil), wal...)), 0600); err != nil {
				t.Fatal(err)
			}
			err := checkpointRecoveryLog(ctx, copied)
			if !test.safe {
				if !errors.Is(err, errUnsafeRecovery) {
					t.Fatalf("unsafe log accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("healthy log refused: %v", err)
			}
			check, err := openEncryptedLibrarySQLiteWriter(copied, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer check.Close()
			var got int
			if err := check.QueryRowContext(ctx, "SELECT max(id) FROM fixture").Scan(&got); err != nil || got != last {
				t.Fatalf("latest row = %d, want %d: %v", got, last, err)
			}
		})
	}
}

// A kill during the wipe leaves a renamed, partly zeroed copy beside a complete
// seal. That is a finished seal, so startup must not quarantine it.
func TestStartupFinishesInterruptedPlaintextWipe(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dataDir := migratedDataDir(t)
	open := func() *Store {
		t.Helper()
		s, err := Open(ctx, dataDir, Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
		must(err)
		return s
	}
	const id LibraryID = "library-local"
	s := open()
	must(s.SetLibraryBacking(ctx, id, false, true))
	must(s.UnsealEncryptedLibraryDB(ctx, id, copyEncryptedLibraryDBCipher{}))
	album, err := s.CreateCollection(ctx, Collection{LibraryID: id, Name: "kept"}, time.Now())
	must(err)
	must(s.SealEncryptedLibraryDB(ctx, id, copyEncryptedLibraryDBCipher{}))
	paths := s.encryptedLibraryDBPaths(id)
	must(s.Close())

	// internal/libencrypt creates this name. Its own test pins the same literal.
	sealed := paths.working + ".sealed"
	empty := filepath.Join(filepath.Dir(filepath.Dir(paths.working)), "library-other")
	must(os.MkdirAll(empty, 0700))
	leave := func() {
		must(os.MkdirAll(filepath.Dir(sealed), 0700))
		must(os.WriteFile(sealed, make([]byte, 8192), 0600))
	}
	leave()
	s = open()
	if reason, ok := s.EncryptedLibraryDBQuarantine(id); ok {
		t.Fatalf("finished seal quarantined: %v", reason)
	}
	if _, err := os.Stat(filepath.Dir(sealed)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("working directory remains: %v", err)
	}
	if _, err := os.Stat(empty); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty working directory remains: %v", err)
	}
	must(s.UnsealEncryptedLibraryDB(ctx, id, copyEncryptedLibraryDBCipher{}))
	var name string
	must(s.encryptedDBs[id].reader.QueryRowContext(ctx, "SELECT name FROM collection WHERE id=?", album.ID).Scan(&name))
	if name != "kept" {
		t.Fatalf("sealed change lost: %q", name)
	}
	must(s.SealEncryptedLibraryDB(ctx, id, copyEncryptedLibraryDBCipher{}))
	must(s.Close())

	// Without a seal the renamed copy may be the only one. Keep it.
	must(os.Remove(paths.ciphertext))
	leave()
	s = open()
	defer s.Close()
	if _, ok := s.EncryptedLibraryDBQuarantine(id); !ok {
		t.Fatal("copy without a seal was not quarantined")
	}
	if _, err := os.Stat(sealed); err != nil {
		t.Fatalf("copy without a seal was removed: %v", err)
	}
}
