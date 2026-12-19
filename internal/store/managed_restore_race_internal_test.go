package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// restoreRaceFixture trashes root/sub/clip.mkv and returns the trash record and
// a directory outside the Library holding a decoy "entry" file.
func restoreRaceFixture(t *testing.T) (*Store, ManagedTrash, string, string) {
	t.Helper()
	ctx := context.Background()
	st := openSeeded(t)
	base := t.TempDir()
	root := filepath.Join(base, "library")
	outsideDir := filepath.Join(base, "outside")
	for _, dir := range []string{filepath.Join(root, "sub"), outsideDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(root, "sub", "clip.mkv")
	if err := os.WriteFile(original, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, managedTrashEntryName), []byte("outside the library"), 0o600); err != nil {
		t.Fatal(err)
	}
	trash, err := st.DeleteManagedPath(ctx, "library-local", original, LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0).UTC())
	if err != nil {
		t.Fatalf("DeleteManagedPath: %v", err)
	}
	return st, trash, original, outsideDir
}

// setRestoreBeforeMove installs hook in the window between validation and the
// move, and fails the test at cleanup if restore never reached that window, so
// an earlier refusal cannot pass for a refused race.
func setRestoreBeforeMove(t *testing.T, hook func()) {
	t.Helper()
	ran := false
	managedRestoreBeforeMove = func() {
		ran = true
		hook()
	}
	t.Cleanup(func() {
		managedRestoreBeforeMove = nil
		if !ran {
			t.Error("restore never reached the window between validation and the move")
		}
	})
}

// requireSymlinks skips where the platform or account cannot create symlinks.
func requireSymlinks(t *testing.T) {
	t.Helper()
	probe := filepath.Join(t.TempDir(), "probe")
	if err := os.Symlink(t.TempDir(), probe); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func restoreForRace(st *Store, trash ManagedTrash) error {
	_, err := st.RestoreManagedPath(context.Background(), "library-local", trash.TrashID, LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0).UTC())
	return err
}

// CORE-4770: a trash entry directory swapped for a symlink to an outside folder
// after validation must not let restore pull the outside file into the Library.
func TestRestoreManagedPathRaceSwappedTrashDirStaysInRoot(t *testing.T) {
	requireSymlinks(t)
	st, trash, original, outsideDir := restoreRaceFixture(t)
	entryDir := filepath.Dir(trash.TrashPath)
	setRestoreBeforeMove(t, func() {
		if err := os.Rename(entryDir, entryDir+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDir, entryDir); err != nil {
			t.Fatal(err)
		}
	})
	if err := restoreForRace(st, trash); err == nil {
		t.Fatal("restore followed a trash directory swapped out of the Library, want refusal")
	}
	if data, err := os.ReadFile(filepath.Join(outsideDir, managedTrashEntryName)); err != nil || string(data) != "outside the library" {
		t.Fatalf("restore disturbed the file outside the Library: %q, %v", data, err)
	}
	if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore wrote the Library path from outside: %v", err)
	}
}

// CORE-4770: a target parent swapped for a symlink to an outside folder after
// validation must not let restore push the media out of the Library.
func TestRestoreManagedPathRaceSwappedTargetParentStaysInRoot(t *testing.T) {
	requireSymlinks(t)
	st, trash, original, outsideDir := restoreRaceFixture(t)
	parent := filepath.Dir(original)
	setRestoreBeforeMove(t, func() {
		if err := os.Remove(parent); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDir, parent); err != nil {
			t.Fatal(err)
		}
	})
	if err := restoreForRace(st, trash); err == nil {
		t.Fatal("restore followed a target parent swapped out of the Library, want refusal")
	}
	if _, err := os.Lstat(filepath.Join(outsideDir, filepath.Base(original))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore wrote the media outside the Library: %v", err)
	}
	if data, err := os.ReadFile(trash.TrashPath); err != nil || string(data) != "media" {
		t.Fatalf("refused restore lost the trashed media: %q, %v", data, err)
	}
}

// CORE-4770: an entry swapped for a symlink to an outside file after validation
// must not be published at the restored path.
func TestRestoreManagedPathRaceSwappedEntrySymlinkNotPublished(t *testing.T) {
	requireSymlinks(t)
	st, trash, original, outsideDir := restoreRaceFixture(t)
	setRestoreBeforeMove(t, func() {
		if err := os.Rename(trash.TrashPath, trash.TrashPath+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outsideDir, managedTrashEntryName), trash.TrashPath); err != nil {
			t.Fatal(err)
		}
	})
	if err := restoreForRace(st, trash); err == nil {
		t.Fatal("restore published a swapped-in symlink entry, want refusal")
	}
	if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused restore left something at the Library path: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(outsideDir, managedTrashEntryName)); err != nil || string(data) != "outside the library" {
		t.Fatalf("restore disturbed the file outside the Library: %q, %v", data, err)
	}
}

// CORE-4770: the rooted verified copy keeps temporary names as short as
// os.CreateTemp's, so long Library file names still fit one path component.
func TestRootManagedMoveCreateTempKeepsShortToken(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	file, name, err := rootManagedMoveFS{root: root}.CreateTemp(".", ".clip.mkv.move-*")
	if err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	token, ok := strings.CutPrefix(name, ".clip.mkv.move-")
	if !ok || len(token) == 0 || len(token) > 10 || strings.Trim(token, "0123456789") != "" {
		t.Fatalf("temporary name %q has token %q, want 1-10 digits like os.CreateTemp", name, token)
	}
	if _, err := root.Lstat(name); err != nil {
		t.Fatalf("temporary file %q was not created in the root: %v", name, err)
	}
}

// CORE-4770: a Library root renamed and replaced after validation must not let
// restore commit a catalog row for a path that no longer holds the media.
func TestRestoreManagedPathRaceReplacedRootRefused(t *testing.T) {
	st, trash, original, _ := restoreRaceFixture(t)
	root := filepath.Dir(filepath.Dir(original))
	moved := root + ".moved"
	setRestoreBeforeMove(t, func() {
		if err := os.Rename(root, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
	})
	if err := restoreForRace(st, trash); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("restore into a replaced Library root = %v, want errManagedPathIdentity", err)
	}
	if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore wrote into the replacement root: %v", err)
	}
	movedTrash := filepath.Join(managedTrashRoot(moved), trash.TrashID, managedTrashEntryName)
	if data, err := os.ReadFile(movedTrash); err != nil || string(data) != "media" {
		t.Fatalf("refused restore did not return the media to the trash: %q, %v", data, err)
	}
}

// CORE-4770: when putting a refused restore back fails, the error reports both
// the refusal and the failed rollback instead of dropping the rollback error.
func TestRestoreManagedPathRollbackFailureReported(t *testing.T) {
	st, trash, original, _ := restoreRaceFixture(t)
	root := filepath.Dir(filepath.Dir(original))
	rollbackErr := errors.New("injected rollback failure")
	managedRestoreRollbackMove = func(managedMove, *os.Root, string, string) error { return rollbackErr }
	t.Cleanup(func() { managedRestoreRollbackMove = executeManagedMoveInRoot })
	setRestoreBeforeMove(t, func() {
		if err := os.Rename(root, root+".moved"); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
	})
	err := restoreForRace(st, trash)
	if !errors.Is(err, errManagedPathIdentity) || !errors.Is(err, rollbackErr) {
		t.Fatalf("restore with a failed rollback = %v, want both the refusal and the rollback error", err)
	}
	if !strings.Contains(err.Error(), "rollback failed") {
		t.Fatalf("error %q does not say the rollback failed", err)
	}
}
