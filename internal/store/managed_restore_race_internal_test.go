package store

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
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
	if data, err := os.ReadFile(filepath.Join(outsideDir, managedTrashEntryName)); err != nil || string(data) != "outside the library" { //nolint:gosec // G304: test-owned temp directory.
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
	if data, err := os.ReadFile(trash.TrashPath); err != nil || string(data) != "media" { //nolint:gosec // G304: test-owned temp directory.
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
	if data, err := os.ReadFile(filepath.Join(outsideDir, managedTrashEntryName)); err != nil || string(data) != "outside the library" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("restore disturbed the file outside the Library: %q, %v", data, err)
	}
}

// CORE-4770: the rooted verified copy keeps temporary names as short as
// os.CreateTemp's, so long Library file names still fit one path component.
func TestRootManagedMoveCreateTempKeepsShortToken(t *testing.T) {
	t.Parallel()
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
	if data, err := os.ReadFile(movedTrash); err != nil || string(data) != "media" { //nolint:gosec // G304: test-owned temp directory.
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

// CORE-4770: a target parent swapped for a relative symlink into the entry's own
// trash directory must be refused, not restored into the trash and then removed
// with it by the cleanup.
func TestRestoreManagedPathRaceParentIntoTrashRefused(t *testing.T) {
	requireSymlinks(t)
	st, trash, original, _ := restoreRaceFixture(t)
	parent := filepath.Dir(original)
	// Built from the Library root as the test spells it, so the relative link
	// stays inside even where the temp dir resolves elsewhere (macOS /private).
	entryDir := filepath.Join(managedTrashRoot(filepath.Dir(parent)), trash.TrashID)
	setRestoreBeforeMove(t, func() {
		link, err := filepath.Rel(filepath.Dir(parent), entryDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(parent); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(link, parent); err != nil {
			t.Fatal(err)
		}
	})
	if err := restoreForRace(st, trash); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("restore through a parent redirected into the trash = %v, want errManagedPathIdentity", err)
	}
	if data, err := os.ReadFile(trash.TrashPath); err != nil || string(data) != "media" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("refused restore lost the trashed media: %q, %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(entryDir, "manifest.json")); err != nil {
		t.Fatalf("refused restore removed the trash manifest: %v", err)
	}
}

// CORE-4770: the cleanup after a restore removes only the manifest and an empty
// entry directory, never other contents of what the trash path now names.
func TestRestoreManagedPathCleanupRemovesOnlyManifest(t *testing.T) {
	st, trash, original, _ := restoreRaceFixture(t)
	entryDir := filepath.Dir(trash.TrashPath)
	stray := filepath.Join(entryDir, "stray")
	setRestoreBeforeMove(t, func() {
		if err := os.WriteFile(stray, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if err := restoreForRace(st, trash); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if data, err := os.ReadFile(original); err != nil || string(data) != "media" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("restore did not put the media back: %q, %v", data, err)
	}
	if data, err := os.ReadFile(stray); err != nil || string(data) != "keep" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("restore cleanup removed an unexpected file: %q, %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(entryDir, "manifest.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore cleanup left the manifest: %v", err)
	}
}

// verifiedCopyFixture prepares a cross-mount verified-copy move of root/entry,
// beside a decoy file, and returns the move and the root handle.
func verifiedCopyFixture(t *testing.T) (managedMove, *os.Root, string) {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	for name, data := range map[string]string{"entry": "real", "decoy": "decoy"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	info, err := root.Lstat("entry")
	if err != nil {
		t.Fatal(err)
	}
	move, err := prepareManagedMoveForCapabilities("entry", "clip", info,
		MountCapabilities{Mount: "a"},
		MountCapabilities{Mount: "b", AtomicRename: CapabilitySupported, PermissionPreservation: CapabilitySupported})
	if err != nil {
		t.Fatal(err)
	}
	if move.strategy != managedMoveVerifiedCopy {
		t.Fatalf("strategy = %v, want verified copy", move.strategy)
	}
	return move, root, dir
}

// publishHookFS runs beforePublish just before the verified copy renames its
// temporary file into place.
type publishHookFS struct {
	rootManagedMoveFS
	beforePublish func()
}

func (fsys publishHookFS) Rename(oldname, newname string) error {
	if fsys.beforePublish != nil {
		fsys.beforePublish()
	}
	return fsys.rootManagedMoveFS.Rename(oldname, newname)
}

// CORE-4770: a verified-copy source swapped for a symlink must not have the
// link target's contents published in its place.
func TestVerifiedCopyRefusesSymlinkSource(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	move, root, dir := verifiedCopyFixture(t)
	if err := os.Rename(filepath.Join(dir, "entry"), filepath.Join(dir, "saved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("decoy", filepath.Join(dir, "entry")); err != nil {
		t.Fatal(err)
	}
	published := false
	fsys := publishHookFS{rootManagedMoveFS: rootManagedMoveFS{root: root}, beforePublish: func() { published = true }}
	if err := executeManagedMoveOn(fsys, move, "entry", "clip"); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("verified copy of a symlink source = %v, want errManagedPathIdentity", err)
	}
	if published {
		t.Fatal("verified copy published before refusing the symlink source, want refusal when opening it")
	}
	if _, err := os.Lstat(filepath.Join(dir, "clip")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verified copy published something for a symlink source: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "decoy")); err != nil || string(data) != "decoy" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("verified copy disturbed the link target: %q, %v", data, err)
	}
}

// CORE-4770: a source replaced during the copy is not removed in place of the
// file that was copied, and the copy is withdrawn.
func TestVerifiedCopyKeepsReplacedSource(t *testing.T) {
	t.Parallel()
	move, root, dir := verifiedCopyFixture(t)
	fsys := publishHookFS{rootManagedMoveFS: rootManagedMoveFS{root: root}, beforePublish: func() {
		if err := os.Rename(filepath.Join(dir, "entry"), filepath.Join(dir, "saved")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "entry"), []byte("replacement"), 0o600); err != nil {
			t.Fatal(err)
		}
	}}
	if err := executeManagedMoveOn(fsys, move, "entry", "clip"); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("verified copy with a replaced source = %v, want errManagedPathIdentity", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "entry")); err != nil || string(data) != "replacement" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("verified copy removed the replacement source: %q, %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "clip")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verified copy left its published copy after refusing: %v", err)
	}
}

// CORE-4770: a trash entry directory swapped after validation for a relative
// symlink to another folder INSIDE the Library must not let restore move that
// folder's file to the original path, nor let cleanup remove its manifest.
func TestRestoreManagedPathRaceSwappedTrashDirInsideRootRefused(t *testing.T) {
	requireSymlinks(t)
	st, trash, original, _ := restoreRaceFixture(t)
	entryDir := filepath.Dir(trash.TrashPath)
	// A sibling folder in the trash directory needs no ".." in the link, so the
	// rooted move follows it rather than refusing an escape.
	decoyDir := filepath.Join(filepath.Dir(entryDir), "decoy")
	if err := os.MkdirAll(decoyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	decoyEntry := filepath.Join(decoyDir, managedTrashEntryName)
	decoyManifest := filepath.Join(decoyDir, "manifest.json")
	for _, path := range []string{decoyEntry, decoyManifest} {
		if err := os.WriteFile(path, []byte("unrelated"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	setRestoreBeforeMove(t, func() {
		if err := os.Rename(entryDir, entryDir+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Base(decoyDir), entryDir); err != nil {
			t.Fatal(err)
		}
	})
	if err := restoreForRace(st, trash); err == nil {
		t.Fatal("restore moved a file reached through a swapped in-Library trash directory, want refusal")
	}
	for _, path := range []string{decoyEntry, decoyManifest} {
		if data, err := os.ReadFile(path); err != nil || string(data) != "unrelated" { //nolint:gosec // G304: test-owned temp directory.
			t.Fatalf("restore disturbed the unrelated folder at %s: %q, %v", path, data, err)
		}
	}
	if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore published an unrelated file at the original path: %v", err)
	}
}

// CORE-4770: a verified copy bound to the validated entry refuses a regular
// file that replaced it under the same name, and copies nothing.
func TestVerifiedCopyRefusesReplacedPinnedSource(t *testing.T) {
	t.Parallel()
	move, root, dir := verifiedCopyFixture(t)
	validated, err := root.Lstat("entry")
	if err != nil {
		t.Fatal(err)
	}
	move.source = validated
	if err := os.Rename(filepath.Join(dir, "entry"), filepath.Join(dir, "saved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "decoy"), filepath.Join(dir, "entry")); err != nil {
		t.Fatal(err)
	}
	if err := executeManagedMoveOn(rootManagedMoveFS{root: root}, move, "entry", "clip"); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("verified copy of a replaced source = %v, want errManagedPathIdentity", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "clip")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verified copy published a replaced source: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "entry")); err != nil || string(data) != "decoy" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("verified copy disturbed the replacement: %q, %v", data, err)
	}
}

// linkHookFS runs afterLink just after a hard-link move links its target.
type linkHookFS struct {
	rootManagedMoveFS
	afterLink func()
}

func (fsys linkHookFS) Link(oldname, newname string) error {
	err := fsys.rootManagedMoveFS.Link(oldname, newname)
	if err == nil && fsys.afterLink != nil {
		fsys.afterLink()
	}
	return err
}

// pinnedMoveFixture lays out trash/id/entry and a sibling trash/decoy/entry in
// a fresh root and returns the root, its directory and a move of strategy
// bound to the pinned trash/id directory and its validated entry.
func pinnedMoveFixture(t *testing.T, strategy managedMoveStrategy) (*os.Root, string, managedMove) {
	t.Helper()
	dir := t.TempDir()
	for name, data := range map[string]string{"trash/id/entry": "real", "trash/decoy/entry": "decoy"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	pinnedDir, err := root.OpenRoot("trash/id")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pinnedDir.Close() })
	entry, err := pinnedDir.Lstat("entry")
	if err != nil {
		t.Fatal(err)
	}
	return root, dir, managedMove{strategy: strategy, source: entry, sourceDir: pinnedDir, sourceName: "entry"}
}

// swapTrashDirForDecoy replaces trash/id with a relative symlink to the
// sibling trash/decoy, which the rooted handle follows.
func swapTrashDirForDecoy(t *testing.T, dir string) {
	t.Helper()
	if err := os.Rename(filepath.Join(dir, "trash/id"), filepath.Join(dir, "trash/id.real")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("decoy", filepath.Join(dir, "trash/id")); err != nil {
		t.Fatal(err)
	}
}

// CORE-4770: a trash directory swapped for an in-Library link after the hard
// link is made must not cost the link target's folder its entry: the source is
// removed through the pinned directory, so the validated entry is the one moved.
func TestHardlinkMoveRemovesSourceThroughPinnedDir(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	root, dir, move := pinnedMoveFixture(t, managedMoveHardlink)
	fsys := linkHookFS{rootManagedMoveFS: rootManagedMoveFS{root: root}, afterLink: func() { swapTrashDirForDecoy(t, dir) }}
	if err := executeManagedMoveOn(fsys, move, "trash/id/entry", "clip"); err != nil {
		t.Fatalf("hard-link move = %v, want success through the pinned directory", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "trash/decoy/entry")); err != nil || string(data) != "decoy" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("hard-link move removed the redirected source: %q, %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "trash/id.real/entry")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("hard-link move left the validated source in place: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "clip")); err != nil || string(data) != "real" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("hard-link move published %q, %v, want the validated entry", data, err)
	}
}

// CORE-4770: a hard link made through a source redirected before the move is
// refused, and nothing is removed.
func TestHardlinkMoveRefusesRedirectedSource(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	root, dir, move := pinnedMoveFixture(t, managedMoveHardlink)
	swapTrashDirForDecoy(t, dir)
	if err := executeManagedMoveOn(rootManagedMoveFS{root: root}, move, "trash/id/entry", "clip"); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("hard-link move of a redirected source = %v, want errManagedPathIdentity", err)
	}
	// The link's identity is not one the move can vouch for, so it is left in
	// place rather than removed by name; nothing is lost.
	for _, name := range []string{"clip", "trash/decoy/entry", "trash/id.real/entry"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("hard-link move removed %s: %v", name, err)
		}
	}
}

// CORE-4770: a file swapped in at the verified copy's temporary name after
// verification is refused, preserved rather than deleted, and the source kept.
func TestVerifiedCopyRefusesSwappedTemporary(t *testing.T) {
	t.Parallel()
	root, dir, move := pinnedMoveFixture(t, managedMoveVerifiedCopy)
	fsys := publishHookFS{rootManagedMoveFS: rootManagedMoveFS{root: root}, beforePublish: func() {
		matches, err := filepath.Glob(filepath.Join(dir, ".clip.move-*"))
		if err != nil || len(matches) != 1 {
			t.Fatalf("temporary copy = %v, %v", matches, err)
		}
		if err := os.Remove(matches[0]); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(matches[0], []byte("substituted"), 0o600); err != nil {
			t.Fatal(err)
		}
	}}
	if err := executeManagedMoveOn(fsys, move, "trash/id/entry", "clip"); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("verified copy with a swapped temporary = %v, want errManagedPathIdentity", err)
	}
	// The swapped-in file is not the move's own, so it is preserved, not
	// deleted, and the source is kept.
	if data, err := os.ReadFile(filepath.Join(dir, "clip")); err != nil || string(data) != "substituted" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("verified copy disturbed the swapped-in file: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "trash/id/entry")); err != nil || string(data) != "real" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("verified copy removed its source after refusing: %q, %v", data, err)
	}
}

// CORE-4770: a verified copy whose trash directory is swapped for an
// in-Library link after publishing removes the validated source through the
// pinned directory, not the link target's entry.
func TestVerifiedCopyRemovesSourceThroughPinnedDir(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	root, dir, move := pinnedMoveFixture(t, managedMoveVerifiedCopy)
	fsys := publishHookFS{rootManagedMoveFS: rootManagedMoveFS{root: root}, beforePublish: func() { swapTrashDirForDecoy(t, dir) }}
	if err := executeManagedMoveOn(fsys, move, "trash/id/entry", "clip"); err != nil {
		t.Fatalf("verified copy = %v, want success through the pinned directory", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "trash/decoy/entry")); err != nil || string(data) != "decoy" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("verified copy removed the redirected source: %q, %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "trash/id.real/entry")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verified copy left the validated source in place: %v", err)
	}
}

// afterPublishFS runs afterPublish just after the verified copy renames its
// temporary file into place.
type afterPublishFS struct {
	rootManagedMoveFS
	afterPublish func()
}

func (fsys afterPublishFS) Rename(oldname, newname string) error {
	err := fsys.rootManagedMoveFS.Rename(oldname, newname)
	if err == nil && fsys.afterPublish != nil {
		fsys.afterPublish()
	}
	return err
}

// CORE-4770: a published copy whose contents change before the source is
// removed is withdrawn, and the source is kept.
func TestVerifiedCopyRefusesChangedPublishedCopy(t *testing.T) {
	t.Parallel()
	root, dir, move := pinnedMoveFixture(t, managedMoveVerifiedCopy)
	fsys := afterPublishFS{rootManagedMoveFS: rootManagedMoveFS{root: root}, afterPublish: func() {
		if err := os.WriteFile(filepath.Join(dir, "clip"), []byte("changed"), 0o600); err != nil {
			t.Fatal(err)
		}
	}}
	if err := executeManagedMoveOn(fsys, move, "trash/id/entry", "clip"); err == nil {
		t.Fatal("verified copy of a changed published copy succeeded, want refusal")
	}
	if _, err := os.Lstat(filepath.Join(dir, "clip")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verified copy left a changed copy published: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "trash/id/entry")); err != nil || string(data) != "real" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("verified copy removed its source after a changed copy: %q, %v", data, err)
	}
}

// CORE-4770: a hard-link target replaced right after the link is made is not
// removed, though its identity is what the cleanup would otherwise trust.
func TestHardlinkMovePreservesReplacedTarget(t *testing.T) {
	t.Parallel()
	root, dir, move := pinnedMoveFixture(t, managedMoveHardlink)
	fsys := linkHookFS{rootManagedMoveFS: rootManagedMoveFS{root: root}, afterLink: func() {
		if err := os.Remove(filepath.Join(dir, "clip")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "clip"), []byte("unrelated"), 0o600); err != nil {
			t.Fatal(err)
		}
	}}
	if err := executeManagedMoveOn(fsys, move, "trash/id/entry", "clip"); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("hard-link move with a replaced target = %v, want errManagedPathIdentity", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "clip")); err != nil || string(data) != "unrelated" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("hard-link move disturbed the replacement: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "trash/id/entry")); err != nil || string(data) != "real" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("hard-link move removed its source: %q, %v", data, err)
	}
}

// sourceRemoveHookFS runs beforeRemove just before a move removes source by
// name through the filesystem (a move with no pinned source directory).
type sourceRemoveHookFS struct {
	rootManagedMoveFS
	source       string
	beforeRemove func()
}

func (fsys sourceRemoveHookFS) Remove(name string) error {
	if name == fsys.source && fsys.beforeRemove != nil {
		fsys.beforeRemove()
	}
	return fsys.rootManagedMoveFS.Remove(name)
}

// CORE-4770: a verified-copy target replaced after the final check, as the
// source is removed, does not lose the media: it is written back at the
// source name from the open copy, and the replacement is kept.
func TestVerifiedCopyRecoversSourceWhenTargetLost(t *testing.T) {
	t.Parallel()
	root, dir, move := pinnedMoveFixture(t, managedMoveVerifiedCopy)
	move.sourceDir, move.sourceName = nil, ""
	fsys := sourceRemoveHookFS{rootManagedMoveFS: rootManagedMoveFS{root: root}, source: "trash/id/entry", beforeRemove: func() {
		if err := os.Remove(filepath.Join(dir, "clip")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "clip"), []byte("decoy"), 0o600); err != nil {
			t.Fatal(err)
		}
	}}
	if err := executeManagedMoveOn(fsys, move, "trash/id/entry", "clip"); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("verified copy with a lost target = %v, want errManagedPathIdentity", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "trash/id/entry")); err != nil || string(data) != "real" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("verified copy lost the media: source %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "clip")); err != nil || string(data) != "decoy" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("verified copy disturbed the replacement: %q, %v", data, err)
	}
}

// CORE-4770: a manifest replaced after validation is not the restore's to
// remove, so cleanup keeps it.
func TestRestoreManagedPathCleanupKeepsReplacedManifest(t *testing.T) {
	st, trash, original, _ := restoreRaceFixture(t)
	manifest := filepath.Join(filepath.Dir(trash.TrashPath), "manifest.json")
	setRestoreBeforeMove(t, func() {
		if err := os.Remove(manifest); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifest, []byte("unrelated"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if err := restoreForRace(st, trash); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if data, err := os.ReadFile(original); err != nil || string(data) != "media" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("restore did not put the media back: %q, %v", data, err)
	}
	if data, err := os.ReadFile(manifest); err != nil || string(data) != "unrelated" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("restore cleanup removed a replaced manifest: %q, %v", data, err)
	}
}

// CORE-4770: a file swapped in at the restored name after the move is not what
// the restore published, so the rollback refuses to move it into the trash,
// where the sweep would eventually delete it.
func TestRestoreManagedPathRollbackRefusesReplacement(t *testing.T) {
	st, trash, original, _ := restoreRaceFixture(t)
	setRestoreBeforeMove(t, func() {})
	managedRestoreAfterMove = func() {
		if err := os.Rename(original, original+".moved"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(original, []byte("unrelated"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { managedRestoreAfterMove = nil })
	if err := restoreForRace(st, trash); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("restore over a replaced target = %v, want errManagedPathIdentity", err)
	}
	if data, err := os.ReadFile(original); err != nil || string(data) != "unrelated" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("rollback moved the replacement: %q, %v", data, err)
	}
	if data, err := os.ReadFile(original + ".moved"); err != nil || string(data) != "media" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("restored media lost: %q, %v", data, err)
	}
	if _, err := os.Lstat(trash.TrashPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rollback put something in the trash: %v", err)
	}
}

// targetLstatHookFS runs afterCheck once, right after the nth Lstat of target
// returns, so a test can replace target just after a move checks it.
type targetLstatHookFS struct {
	rootManagedMoveFS
	target     string
	n          int
	calls      *int
	afterCheck func()
}

func (fsys targetLstatHookFS) Lstat(name string) (fs.FileInfo, error) {
	info, err := fsys.rootManagedMoveFS.Lstat(name)
	if name == fsys.target {
		*fsys.calls++
		if *fsys.calls == fsys.n {
			fsys.afterCheck()
		}
	}
	return info, err
}

// CORE-4770: when a verified copy's target is replaced right after its final
// check, the source removed through the pinned directory is written back
// there from the open copy, and the replacement is kept.
func TestVerifiedCopyRecoversPinnedSourceWhenTargetLost(t *testing.T) {
	t.Parallel()
	root, dir, move := pinnedMoveFixture(t, managedMoveVerifiedCopy)
	calls := 0
	// Lstat(target): before the move, before publishing, then the final check.
	fsys := targetLstatHookFS{rootManagedMoveFS: rootManagedMoveFS{root: root}, target: "clip", n: 3, calls: &calls, afterCheck: func() {
		if err := os.Remove(filepath.Join(dir, "clip")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "clip"), []byte("decoy"), 0o600); err != nil {
			t.Fatal(err)
		}
	}}
	if err := executeManagedMoveOn(fsys, move, "trash/id/entry", "clip"); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("verified copy with a lost target = %v, want errManagedPathIdentity", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "trash/id/entry")); err != nil || string(data) != "real" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("verified copy lost the media: source %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "clip")); err != nil || string(data) != "decoy" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("verified copy disturbed the replacement: %q, %v", data, err)
	}
}

// CORE-4770: a rollback puts the restored entry back only into the validated
// trash entry directory. One swapped for a link to another trash entry
// directory would hand the media to that entry's expiry sweep.
func TestRestoreManagedPathRollbackRefusesSwappedEntryDir(t *testing.T) {
	requireSymlinks(t)
	st, trash, original, _ := restoreRaceFixture(t)
	entryDir := filepath.Dir(trash.TrashPath)
	decoy := filepath.Join(filepath.Dir(entryDir), "decoy")
	if err := os.Mkdir(decoy, 0o700); err != nil {
		t.Fatal(err)
	}
	library := filepath.Dir(filepath.Dir(original))
	moved := library + ".moved"
	setRestoreBeforeMove(t, func() {})
	managedRestoreAfterMove = func() {
		if err := os.Rename(entryDir, entryDir+".aside"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("decoy", entryDir); err != nil {
			t.Fatal(err)
		}
		// A renamed Library root makes the restore roll back.
		if err := os.Rename(library, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(library, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { managedRestoreAfterMove = nil })
	if err := restoreForRace(st, trash); err == nil {
		t.Fatal("restore under a renamed Library root succeeded")
	}
	// The trash path is recorded with symlinks resolved, original as given.
	resolvedLibrary, err := filepath.EvalSymlinks(moved)
	if err != nil {
		t.Fatal(err)
	}
	movedDecoy := filepath.Join(resolvedLibrary, mustRel(t, strings.TrimSuffix(resolvedLibrary, ".moved"), decoy))
	if _, err := os.Lstat(filepath.Join(movedDecoy, managedTrashEntryName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rollback moved the media into another trash entry: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(moved, mustRel(t, library, original))); err != nil || string(data) != "media" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("restored media lost: %q, %v", data, err)
	}
}

func mustRel(t *testing.T, base, target string) string {
	t.Helper()
	rel, err := filepath.Rel(base, target)
	if err != nil {
		t.Fatal(err)
	}
	return rel
}

// CORE-4770: the sweep removes only the entry directory whose expiry it read;
// a directory swapped in under that name afterwards is kept.
func TestPurgeExpiredManagedTrashKeepsSwappedDirectory(t *testing.T) {
	trashRoot := t.TempDir()
	entryDir := filepath.Join(trashRoot, "expired")
	if err := os.Mkdir(entryDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(managedTrashManifest{ID: "expired", OriginalPath: "clip", TrashPath: "expired/entry", Kind: "file", DeletedAt: time.Unix(1, 0).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entryDir, "manifest.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	managedTrashSweepBeforeRemove = func(string) {
		if err := os.Rename(entryDir, entryDir+".aside"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(entryDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(entryDir, "keep"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { managedTrashSweepBeforeRemove = nil })
	purged, err := purgeExpiredManagedTrash(trashRoot, time.Unix(1700000000, 0).UTC())
	if err != nil || purged != 0 {
		t.Fatalf("purge = %d, %v; want 0, nil", purged, err)
	}
	if _, err := os.Stat(filepath.Join(entryDir, "keep")); err != nil {
		t.Fatalf("sweep removed the swapped-in directory: %v", err)
	}
}

// CORE-4770: validation keeps the entry it checked open, so its identity cannot
// be reused by a replacement before the restore finishes.
func TestOpenManagedTrashEntryHoldsEntry(t *testing.T) {
	t.Parallel()
	_, trash, _, _ := restoreRaceFixture(t)
	pinned, err := openManagedTrashEntry(filepath.Dir(trash.TrashPath))
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.close()
	if pinned.entryFile == nil {
		t.Fatal("validated entry is not held open")
	}
	held, err := pinned.entryFile.Stat()
	if err != nil || !os.SameFile(held, pinned.entry) {
		t.Fatalf("held entry differs from the validated one: %v", err)
	}
}

// CORE-4770: the sweep applies restore's manifest ID check, so a manifest
// naming another entry is not Core's and its directory is not purged.
func TestPurgeExpiredManagedTrashKeepsMismatchedID(t *testing.T) {
	t.Parallel()
	trashRoot := t.TempDir()
	entryDir := filepath.Join(trashRoot, "expired")
	if err := os.Mkdir(entryDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(managedTrashManifest{ID: "other", OriginalPath: "clip", TrashPath: "expired/entry", Kind: "file", DeletedAt: time.Unix(1, 0).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entryDir, "manifest.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	purged, err := purgeExpiredManagedTrash(trashRoot, time.Unix(1700000000, 0).UTC())
	if err != nil || purged != 0 {
		t.Fatalf("purge = %d, %v; want 0, nil", purged, err)
	}
	if _, err := os.Stat(filepath.Join(entryDir, "manifest.json")); err != nil {
		t.Fatalf("sweep purged an entry whose manifest names another: %v", err)
	}
}

// CORE-4770: the sweep refuses a trash directory replaced by a symlink rather
// than removing expired-looking folders wherever it points.
func TestPurgeExpiredManagedTrashRefusesSymlinkedTrashRoot(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	base := t.TempDir()
	elsewhere := filepath.Join(base, "elsewhere")
	victim := filepath.Join(elsewhere, "victim")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(managedTrashManifest{ID: "victim", OriginalPath: "clip", TrashPath: "victim/entry", Kind: "file", DeletedAt: time.Unix(1, 0).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victim, "manifest.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	trashRoot := managedTrashRoot(filepath.Join(base, "library"))
	if err := os.MkdirAll(filepath.Dir(trashRoot), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, trashRoot); err != nil {
		t.Fatal(err)
	}
	if purged, err := purgeExpiredManagedTrash(trashRoot, time.Unix(1700000000, 0).UTC()); err != nil || purged != 0 {
		t.Fatalf("purge = %d, %v; want the linked trash skipped", purged, err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("sweep followed a symlinked trash root: %v", err)
	}
}

// CORE-4770: a trash root swapped for a symlink between the sweep's check and
// its open is skipped; the folder the link names keeps its expired entries.
func TestPurgeExpiredManagedTrashSkipsTrashRootSwappedBeforeOpen(t *testing.T) {
	requireSymlinks(t)
	base := t.TempDir()
	elsewhere := filepath.Join(base, "elsewhere")
	victim := filepath.Join(elsewhere, "victim")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(managedTrashManifest{ID: "victim", OriginalPath: "clip", TrashPath: "victim/entry", Kind: "file", DeletedAt: time.Unix(1, 0).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victim, "manifest.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	trashRoot := managedTrashRoot(filepath.Join(base, "library"))
	if err := os.MkdirAll(trashRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	ran := false
	managedTrashSweepBeforeOpen = func() {
		ran = true
		if err := os.Rename(trashRoot, trashRoot+".moved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, trashRoot); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { managedTrashSweepBeforeOpen = nil })
	if purged, err := purgeExpiredManagedTrash(trashRoot, time.Unix(1700000000, 0).UTC()); err != nil || purged != 0 {
		t.Fatalf("purge = %d, %v; want the swapped trash skipped", purged, err)
	}
	if !ran {
		t.Fatal("sweep did not reach its open")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("sweep followed a trash root swapped before its open: %v", err)
	}
}
