package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

func setRestoreBeforeMove(t *testing.T, hook func()) {
	t.Helper()
	managedRestoreBeforeMove = hook
	t.Cleanup(func() { managedRestoreBeforeMove = nil })
}

func restoreForRace(st *Store, trash ManagedTrash) error {
	_, err := st.RestoreManagedPath(context.Background(), "library-local", trash.TrashID, LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0).UTC())
	return err
}

// CORE-4770: a trash entry directory swapped for a symlink to an outside folder
// after validation must not let restore pull the outside file into the Library.
func TestRestoreManagedPathRaceSwappedTrashDirStaysInRoot(t *testing.T) {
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
