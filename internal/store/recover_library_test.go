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
	must(validateWorkingCatalog(ctx, path, id))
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
	must(validateWorkingCatalog(ctx, valid, id))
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
	if err = validateWorkingCatalog(ctx, damaged, id); !errors.Is(err, errUnsafeRecovery) {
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
	if err = validateWorkingCatalog(ctx, path, id); !errors.Is(err, errUnsafeRecovery) {
		t.Fatalf("mixed ownership accepted: %v", err)
	}
}
