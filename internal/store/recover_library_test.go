package store

import (
	"context"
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
