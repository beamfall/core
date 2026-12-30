package store_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func importManagedFile(t *testing.T, st *store.Store, libraryID store.LibraryID, path, title, oshash string) store.MediaID {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(title), 0o644); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(context.Background(), store.ImportMediaFile{
		LibraryID:          libraryID,
		Path:               path,
		Title:              title,
		Container:          "mp4",
		Codec:              "h264",
		Class:              store.MediaClassVideo,
		ContentFingerprint: store.HashMediaFilePath(path),
		OSHash:             oshash,
	})
	if err != nil {
		t.Fatalf("ImportMediaFile(%s): %v", path, err)
	}
	return media.ID
}

// convertLeaseSeq disambiguates job IDs when one test claims several leases.
var convertLeaseSeq atomic.Int64

// claimConvertLease enqueues and claims a convert-kind job so a direct store
// test holds a REAL live lease: ConvertManagedFile is fenced on the job lease
// (ADR-0174 ownership succession) and has no unfenced call path. The claimed
// job carries a very high priority so a seeded queue can never win the claim.
func claimConvertLease(t *testing.T, st *store.Store) store.ConvertOwnerLease {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	id := store.JobID(fmt.Sprintf("%s-convert-lease-%d", t.Name(), convertLeaseSeq.Add(1)))
	if _, err := st.EnqueueJob(ctx, store.Job{ID: id, Kind: "convert-managed-file", Priority: 1 << 20, CreatedAt: now}); err != nil {
		t.Fatalf("claimConvertLease enqueue: %v", err)
	}
	claimed, err := st.ClaimNextJob(ctx, "convert-test-worker", nil, now)
	if err != nil {
		t.Fatalf("claimConvertLease claim: %v", err)
	}
	if claimed.ID != id {
		t.Fatalf("claimConvertLease claimed %q, want %q", claimed.ID, id)
	}
	return store.ConvertOwnerLease{JobID: claimed.ID, Owner: claimed.LeaseOwner}
}

func TestManagedFolderFileOpsCreateMoveDeleteRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}

	created, err := st.CreateManagedFolder(ctx, "library-local", root, "incoming", filter)
	if err != nil {
		t.Fatalf("CreateManagedFolder: %v", err)
	}
	if created.Kind != "folder" || created.Path != filepath.Join(canonicalRoot, "incoming") {
		t.Fatalf("created = %#v", created)
	}
	if err := os.WriteFile(filepath.Join(created.Path, "item.txt"), []byte("media"), 0o644); err != nil {
		t.Fatal(err)
	}
	moved, err := st.RenameManagedPath(ctx, "library-local", filepath.Join(created.Path, "item.txt"), "renamed.txt", filter)
	if err != nil {
		t.Fatalf("RenameManagedPath: %v", err)
	}
	if moved.Path != filepath.Join(canonicalRoot, "incoming", "renamed.txt") || moved.Kind != "file" {
		t.Fatalf("renamed = %#v", moved)
	}
	destination, err := st.CreateManagedFolder(ctx, "library-local", root, "organized", filter)
	if err != nil {
		t.Fatalf("CreateManagedFolder destination: %v", err)
	}
	moved, err = st.MoveManagedPath(ctx, "library-local", moved.Path, destination.Path, filter)
	if err != nil {
		t.Fatalf("MoveManagedPath: %v", err)
	}
	if moved.Path != filepath.Join(canonicalRoot, "organized", "renamed.txt") || moved.Kind != "file" {
		t.Fatalf("moved = %#v", moved)
	}
	trash, err := st.DeleteManagedPath(ctx, "library-local", moved.Path, filter, time.Unix(1700000000, 0))
	if err != nil {
		t.Fatalf("DeleteManagedPath: %v", err)
	}
	if trash.TrashID == "" || trash.OriginalPath != moved.Path || trash.Kind != "file" {
		t.Fatalf("trash = %#v", trash)
	}
	if _, err := os.Stat(moved.Path); !os.IsNotExist(err) {
		t.Fatalf("deleted path still exists: %v", err)
	}
	restored, err := st.RestoreManagedPath(ctx, "library-local", trash.TrashID, filter, time.Unix(1700000001, 0))
	if err != nil {
		t.Fatalf("RestoreManagedPath: %v", err)
	}
	if restored.Path != moved.Path || restored.Kind != "file" {
		t.Fatalf("restored = %#v", restored)
	}
	if data, err := os.ReadFile(moved.Path); err != nil || string(data) != "media" {
		t.Fatalf("restored file = %q, err=%v", data, err)
	}
}

func TestSweepManagedFileTrashPurgesOnlyExpiredEntries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}

	if err := os.WriteFile(filepath.Join(root, "expired.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "fresh.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Unix(1700000000, 0).UTC()
	// Expired: deleted well outside the retention window.
	expiredDeletedAt := now.Add(-store.TrashRetention).Add(-time.Hour)
	expired, err := st.DeleteManagedPath(ctx, "library-local", filepath.Join(root, "expired.txt"), filter, expiredDeletedAt)
	if err != nil {
		t.Fatalf("DeleteManagedPath(expired): %v", err)
	}
	// In-window: deleted just under one retention window ago (not yet expired).
	freshDeletedAt := now.Add(-store.TrashRetention).Add(time.Hour)
	fresh, err := st.DeleteManagedPath(ctx, "library-local", filepath.Join(root, "fresh.txt"), filter, freshDeletedAt)
	if err != nil {
		t.Fatalf("DeleteManagedPath(fresh): %v", err)
	}

	purged, skipped, err := st.SweepManagedFileTrash(ctx, now)
	if err != nil {
		t.Fatalf("SweepManagedFileTrash: %v", err)
	}
	if skipped {
		t.Fatal("SweepManagedFileTrash unexpectedly skipped")
	}
	if purged != 1 {
		t.Fatalf("purged = %d, want 1 (only the expired entry)", purged)
	}

	// The expired entry's on-disk trash directory is gone.
	expiredDir := filepath.Dir(expired.TrashPath)
	if _, err := os.Stat(expiredDir); !os.IsNotExist(err) {
		t.Fatalf("expired trash dir still present: %v", err)
	}
	// The in-window entry is preserved and still restorable.
	freshDir := filepath.Dir(fresh.TrashPath)
	if _, err := os.Stat(freshDir); err != nil {
		t.Fatalf("in-window trash dir missing: %v", err)
	}
	restored, err := st.RestoreManagedPath(ctx, "library-local", fresh.TrashID, filter, now)
	if err != nil {
		t.Fatalf("RestoreManagedPath(fresh): %v", err)
	}
	if data, err := os.ReadFile(restored.Path); err != nil || string(data) != "new" {
		t.Fatalf("restored in-window file = %q, err=%v", data, err)
	}
}

func TestSweepManagedFileTrashTrashDisabledRequiresConfirmation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.MigratedDataDir(t), store.Options{SeedDevelopmentData: true, TrashDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	purged, skipped, err := st.SweepManagedFileTrash(ctx, time.Now().UTC())
	if !errors.Is(err, store.ErrTrashDisabledConfirmationRequired) || !skipped || purged != 0 {
		t.Fatalf("SweepManagedFileTrash trash disabled purged=%d skipped=%v err=%v", purged, skipped, err)
	}
	if got := st.TrashDisabledSweepSkips(); got != 1 {
		t.Fatalf("TrashDisabledSweepSkips = %d, want 1", got)
	}
}

func TestBatchRenameManagedPathsAppliesAndUndoRestores(t *testing.T) {
	t.Parallel()
	// Single-item batch renames use this same apply/UndoBatch path. Direct
	// RenameManagedPath and MoveManagedPath do not create undo batches.
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	oldA := filepath.Join(canonicalRoot, "a.mp4")
	oldB := filepath.Join(canonicalRoot, "b.mp4")
	mediaA := importManagedFile(t, st, "library-local", oldA, "Alpha", "00000000dddd0001")
	mediaB := importManagedFile(t, st, "library-local", oldB, "Beta", "00000000dddd0002")
	newA := filepath.Join(canonicalRoot, "alpha-renamed.mp4")
	newB := filepath.Join(canonicalRoot, "beta-renamed.mp4")

	batch, err := st.BatchRenameManagedPaths(ctx, "library-local", []store.ManagedPathRename{
		{Path: oldA, Name: filepath.Base(newA)},
		{Path: oldB, Name: filepath.Base(newB)},
	}, store.LibraryFilter{AllLibraries: true}, time.Unix(1700000100, 0))
	if err != nil {
		t.Fatalf("BatchRenameManagedPaths: %v", err)
	}
	if batch.ID == "" || batch.Kind != "move" || batch.Affected != 2 {
		t.Fatalf("batch = %#v, want move batch affecting 2", batch)
	}
	for path, wantContent := range map[string]string{newA: "Alpha", newB: "Beta"} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("renamed file missing at %s: %v", path, err)
		}
		assertManagedFileContent(t, path, wantContent)
	}
	for mediaID, want := range map[store.MediaID]string{mediaA: newA, mediaB: newB} {
		file, err := st.PrimaryMediaFile(ctx, mediaID, store.LibraryFilter{AllLibraries: true})
		if err != nil {
			t.Fatal(err)
		}
		if file.Path != want {
			t.Fatalf("media %s path = %q, want %q", mediaID, file.Path, want)
		}
	}

	undo, err := st.UndoBatch(ctx, batch.ID, store.LibraryFilter{AllLibraries: true}, time.Unix(1700000101, 0))
	if err != nil {
		t.Fatalf("UndoBatch: %v", err)
	}
	if undo.Affected != 2 {
		t.Fatalf("undo = %#v, want 2 affected", undo)
	}
	for path, wantContent := range map[string]string{oldA: "Alpha", oldB: "Beta"} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("restored file missing at %s: %v", path, err)
		}
		assertManagedFileContent(t, path, wantContent)
	}
}

func assertManagedFileContent(t *testing.T, path, want string) {
	t.Helper()
	// #nosec G304 -- path is constructed beneath a test-owned temporary directory.
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("content at %s = %q, want %q", path, got, want)
	}
}

func TestBatchRenameManagedPathsCollisionRollsBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	oldA := filepath.Join(canonicalRoot, "a.mp4")
	oldB := filepath.Join(canonicalRoot, "b.mp4")
	mediaA := importManagedFile(t, st, "library-local", oldA, "Alpha", "00000000dddd0003")
	mediaB := importManagedFile(t, st, "library-local", oldB, "Beta", "00000000dddd0004")
	target := filepath.Join(canonicalRoot, "same.mp4")

	if _, err := st.BatchRenameManagedPaths(ctx, "library-local", []store.ManagedPathRename{
		{Path: oldA, Name: filepath.Base(target)},
		{Path: oldB, Name: filepath.Base(target)},
	}, store.LibraryFilter{AllLibraries: true}, time.Unix(1700000102, 0)); err == nil {
		t.Fatal("BatchRenameManagedPaths collision unexpectedly succeeded")
	}
	for _, path := range []string{oldA, oldB} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("original file missing after collision rollback at %s: %v", path, err)
		}
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("collision target exists after rollback: %v", err)
	}
	for mediaID, want := range map[store.MediaID]string{mediaA: oldA, mediaB: oldB} {
		file, err := st.PrimaryMediaFile(ctx, mediaID, store.LibraryFilter{AllLibraries: true})
		if err != nil {
			t.Fatal(err)
		}
		if file.Path != want {
			t.Fatalf("media %s path after rollback = %q, want %q", mediaID, file.Path, want)
		}
	}
}

// TestManagedMediaPathsSQLFilterIsolation verifies that the SQL-level path
// filter in managedMediaPaths touches only the rows that match the target path
// or its sub-tree prefix, not unrelated rows in the same library.
func TestManagedMediaPathsSQLFilterIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}

	// Import two files in the same library — only one will be the rename target.
	targetPath := filepath.Join(canonicalRoot, "target.mp4")
	bystanderPath := filepath.Join(canonicalRoot, "bystander.mp4")
	targetID := importManagedFile(t, st, "library-local", targetPath, "Target", "cafecafe00000001")
	importManagedFile(t, st, "library-local", bystanderPath, "Bystander", "cafecafe00000002")

	newName := "renamed-target.mp4"
	moved, err := st.RenameManagedPath(ctx, "library-local", targetPath, newName, filter)
	if err != nil {
		t.Fatalf("RenameManagedPath: %v", err)
	}
	renamedPath := filepath.Join(canonicalRoot, newName)
	if moved.Path != renamedPath {
		t.Fatalf("moved.Path = %q, want %q", moved.Path, renamedPath)
	}

	// The renamed media's DB path must reflect the new path.
	renamedFile, err := st.PrimaryMediaFile(ctx, targetID, filter)
	if err != nil {
		t.Fatal(err)
	}
	if renamedFile.Path != renamedPath {
		t.Fatalf("renamed media path = %q, want %q", renamedFile.Path, renamedPath)
	}

	// The bystander's path must be unchanged — SQL filter must not have touched it.
	bystanders, err := st.SearchMedia(ctx, filter, "Bystander", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(bystanders) != 1 {
		t.Fatalf("bystander search = %d items, want 1", len(bystanders))
	}
	bystanderFile, err := st.PrimaryMediaFile(ctx, bystanders[0].ID, filter)
	if err != nil {
		t.Fatal(err)
	}
	if bystanderFile.Path != bystanderPath {
		t.Fatalf("bystander path = %q, want unchanged %q", bystanderFile.Path, bystanderPath)
	}

	// Also test folder-kind prefix match: import a file under a sub-folder, then
	// delete the folder and verify only the folder-rooted file is marked missing.
	subdir, err := st.CreateManagedFolder(ctx, "library-local", canonicalRoot, "subdir", filter)
	if err != nil {
		t.Fatalf("CreateManagedFolder: %v", err)
	}
	subdirFilePath := filepath.Join(subdir.Path, "inside.mp4")
	importManagedFile(t, st, "library-local", subdirFilePath, "Inside", "cafecafe00000003")

	trash, err := st.DeleteManagedPath(ctx, "library-local", subdir.Path, filter, time.Unix(1700010000, 0))
	if err != nil {
		t.Fatalf("DeleteManagedPath folder: %v", err)
	}
	if trash.Kind != "folder" {
		t.Fatalf("trash.Kind = %q, want folder", trash.Kind)
	}

	// After delete, the bystander and renamed file must still be available.
	renamedFile2, err := st.PrimaryMediaFile(ctx, targetID, filter)
	if err != nil {
		t.Fatal(err)
	}
	if renamedFile2.Path != renamedPath {
		t.Fatalf("renamed path after folder delete = %q, want %q", renamedFile2.Path, renamedPath)
	}
}

// TestAuditManagedFolderCaseIsolation proves a folder rename, move or delete
// rewrites or marks missing only its own descendants as the volume names them.
// SQLite LIKE folds ASCII case, so /Photos/% also matched /photos/x; on a
// case-sensitive volume those are independent folders and the lower-case rows
// must stay put. On a case-insensitive volume both spellings name one folder,
// so those rows are descendants and follow it. The case-distinct rows are
// catalog-only (no bytes on disk); percent and underscore names pin the LIKE
// wildcard escaping.
func TestAuditManagedFolderCaseIsolation(t *testing.T) {
	t.Parallel()
	for _, folder := range []string{"Photos", "Pct%Dir", "Under_Dir"} {
		for _, op := range []string{"rename", "move", "delete"} {
			t.Run(folder+"/"+op, func(t *testing.T) {
				ctx := context.Background()
				st := storetest.Open(t)
				root := t.TempDir()
				canonicalRoot, err := filepath.EvalSymlinks(root)
				if err != nil {
					t.Fatal(err)
				}
				if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
					t.Fatal(err)
				}
				filter := store.LibraryFilter{AllLibraries: true}

				target := filepath.Join(canonicalRoot, folder)
				inside := filepath.Join(target, "inside.mp4")
				importManagedFile(t, st, "library-local", inside, "Inside", "cafecafe00000010")

				caps, err := st.MountCapabilities(canonicalRoot)
				if err != nil {
					t.Fatal(err)
				}
				foldsCase := caps.CaseSensitive == store.CapabilityUnsupported
				lower := filepath.Join(canonicalRoot, strings.ToLower(folder))
				caseVariants := []string{
					filepath.Join(lower, "sibling.mp4"),
					filepath.Join(lower, "nested", "deep.mp4"),
				}
				bystanders := []string{lower + "-suffix.mp4"}
				if !foldsCase {
					bystanders = append(bystanders, caseVariants...)
				}
				// A sibling a wildcard would match if the folder name were unescaped.
				wild := strings.NewReplacer("%", "X", "_", "Y").Replace(folder)
				if wild != folder {
					bystanders = append(bystanders, filepath.Join(canonicalRoot, wild, "wild.mp4"))
				}
				for i, path := range append(append([]string(nil), bystanders...), caseVariants...) {
					if _, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
						LibraryID:          "library-local",
						Path:               path,
						Title:              fmt.Sprintf("Bystander %d", i),
						Container:          "mp4",
						Codec:              "h264",
						Class:              store.MediaClassVideo,
						ContentFingerprint: store.HashMediaFilePath(path),
						OSHash:             fmt.Sprintf("cafecafe000001%02d", i),
					}); err != nil {
						t.Fatalf("ImportMediaFile(%s): %v", path, err)
					}
				}

				var wantInside, newFolder string
				switch op {
				case "rename":
					renamed, err := st.RenameManagedPath(ctx, "library-local", target, "Album", filter)
					if err != nil {
						t.Fatalf("RenameManagedPath: %v", err)
					}
					newFolder = renamed.Path
				case "move":
					dest, err := st.CreateManagedFolder(ctx, "library-local", canonicalRoot, "archive", filter)
					if err != nil {
						t.Fatalf("CreateManagedFolder: %v", err)
					}
					moved, err := st.MoveManagedPath(ctx, "library-local", target, dest.Path, filter)
					if err != nil {
						t.Fatalf("MoveManagedPath: %v", err)
					}
					newFolder = moved.Path
				case "delete":
					if _, err := st.DeleteManagedPath(ctx, "library-local", target, filter, time.Unix(1700020000, 0)); err != nil {
						t.Fatalf("DeleteManagedPath: %v", err)
					}
				}

				var followers []string
				if newFolder != "" {
					wantInside = filepath.Join(newFolder, "inside.mp4")
					if foldsCase {
						for _, path := range caseVariants {
							followers = append(followers, filepath.Join(newFolder, path[len(lower)+1:]))
						}
					}
				}

				files, err := st.MediaFilesForLibrary(ctx, "library-local")
				if err != nil {
					t.Fatal(err)
				}
				live := map[string]bool{}
				for _, file := range files {
					live[file.Path] = true
				}
				for _, path := range bystanders {
					if !live[path] {
						t.Errorf("bystander %q was rewritten or marked missing; live paths = %v", path, live)
					}
				}
				if live[inside] {
					t.Errorf("source descendant %q is still live after %s", inside, op)
				}
				if wantInside != "" && !live[wantInside] {
					t.Errorf("descendant %q not rewritten to %q; live paths = %v", inside, wantInside, live)
				}
				if foldsCase {
					for _, path := range caseVariants {
						if live[path] {
							t.Errorf("case-variant descendant %q is still live after %s on a case-insensitive volume", path, op)
						}
					}
				}
				for _, path := range followers {
					if !live[path] {
						t.Errorf("case-variant descendant not rewritten to %q; live paths = %v", path, live)
					}
				}
				wantLive := len(bystanders) + len(followers)
				if wantInside != "" {
					wantLive++
				}
				if len(live) != wantLive {
					t.Errorf("live paths = %v, want %d", live, wantLive)
				}
			})
		}
	}
}

// TestManagedFolderOpsFollowExternalCaseRename covers a folder renamed outside
// Beamfall by case only on a case-insensitive volume: its saved paths keep the
// old spelling, and a delete, restore or rename of the folder under its new
// spelling must still reach them instead of stranding them at dead paths.
func TestManagedFolderOpsFollowExternalCaseRename(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"delete", "rename"} {
		t.Run(op, func(t *testing.T) {
			ctx := context.Background()
			st := storetest.Open(t)
			root := t.TempDir()
			canonicalRoot, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			caps, err := st.MountCapabilities(canonicalRoot)
			if err != nil {
				t.Fatal(err)
			}
			if caps.CaseSensitive != store.CapabilityUnsupported {
				t.Skipf("volume at %s is not case-insensitive (caseSensitive=%s)", canonicalRoot, caps.CaseSensitive)
			}
			if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
				t.Fatal(err)
			}
			filter := store.LibraryFilter{AllLibraries: true}
			saved := filepath.Join(canonicalRoot, "Photos", "inside.mp4")
			importManagedFile(t, st, "library-local", saved, "Inside", "cafecafe00000020")
			current := filepath.Join(canonicalRoot, "photos")
			if err := os.Rename(filepath.Join(canonicalRoot, "Photos"), current); err != nil {
				t.Fatal(err)
			}

			livePaths := func() map[string]bool {
				t.Helper()
				files, err := st.MediaFilesForLibrary(ctx, "library-local")
				if err != nil {
					t.Fatal(err)
				}
				live := map[string]bool{}
				for _, file := range files {
					live[file.Path] = true
				}
				return live
			}

			switch op {
			case "delete":
				trash, err := st.DeleteManagedPath(ctx, "library-local", current, filter, time.Unix(1700030000, 0))
				if err != nil {
					t.Fatalf("DeleteManagedPath: %v", err)
				}
				if live := livePaths(); len(live) != 0 {
					t.Fatalf("saved path stayed available after deleting %q: %v", current, live)
				}
				if _, err := st.RestoreManagedPath(ctx, "library-local", trash.TrashID, filter, time.Unix(1700030100, 0)); err != nil {
					t.Fatalf("RestoreManagedPath: %v", err)
				}
				if live := livePaths(); !live[saved] {
					t.Fatalf("saved path %q not restored; live = %v", saved, live)
				}
			case "rename":
				renamed, err := st.RenameManagedPath(ctx, "library-local", current, "Album", filter)
				if err != nil {
					t.Fatalf("RenameManagedPath: %v", err)
				}
				want := filepath.Join(renamed.Path, "inside.mp4")
				if live := livePaths(); !live[want] || len(live) != 1 {
					t.Fatalf("live = %v, want only %q", live, want)
				}
			}
		})
	}
}

// TestManagedOpsFollowSymlinkedRootSpelling saves a Library root through a
// symlink and catalogs its files under that saved spelling, as the scanner
// does. Managed ops resolve paths with EvalSymlinks, so without matching the
// saved spelling a rename or move moved the file and left its row at the old
// path, and delete/restore touched no row (CORE-4439).
func TestManagedOpsFollowSymlinkedRootSpelling(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"rename", "move", "delete"} {
		t.Run(op, func(t *testing.T) {
			ctx := context.Background()
			st := storetest.Open(t)
			real := t.TempDir()
			root := filepath.Join(t.TempDir(), "media")
			if err := os.Symlink(real, root); err != nil {
				t.Fatal(err)
			}
			if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
				t.Fatal(err)
			}
			filter := store.LibraryFilter{AllLibraries: true}
			saved := filepath.Join(root, "Show", "ep.mp4")
			importManagedFile(t, st, "library-local", saved, "Ep", "cafecafe00000040")
			// A row already under the resolved spelling (a managed import) must
			// follow the same op.
			resolvedRoot, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			imported := filepath.Join(resolvedRoot, "Show", "extra.mp4")
			importManagedFile(t, st, "library-local", imported, "Extra", "cafecafe00000041")

			livePaths := func() map[string]bool {
				t.Helper()
				files, err := st.MediaFilesForLibrary(ctx, "library-local")
				if err != nil {
					t.Fatal(err)
				}
				live := map[string]bool{}
				for _, file := range files {
					if file.MissingAt.IsZero() {
						live[file.Path] = true
					}
				}
				return live
			}
			wantLive := func(want ...string) {
				t.Helper()
				live := livePaths()
				for _, path := range want {
					if !live[path] {
						t.Fatalf("live = %v, want %v", live, want)
					}
				}
				if len(live) != len(want) {
					t.Fatalf("live = %v, want %v", live, want)
				}
			}

			switch op {
			case "rename":
				if _, err := st.RenameManagedPath(ctx, "library-local", filepath.Join(root, "Show"), "Series", filter); err != nil {
					t.Fatalf("RenameManagedPath: %v", err)
				}
				wantLive(filepath.Join(root, "Series", "ep.mp4"), filepath.Join(resolvedRoot, "Series", "extra.mp4"))
			case "move":
				if _, err := st.CreateManagedFolder(ctx, "library-local", root, "Archive", filter); err != nil {
					t.Fatalf("CreateManagedFolder: %v", err)
				}
				if _, err := st.MoveManagedPath(ctx, "library-local", saved, filepath.Join(root, "Archive"), filter); err != nil {
					t.Fatalf("MoveManagedPath: %v", err)
				}
				wantLive(filepath.Join(root, "Archive", "ep.mp4"), imported)
			case "delete":
				trash, err := st.DeleteManagedPath(ctx, "library-local", filepath.Join(root, "Show"), filter, time.Unix(1700040000, 0))
				if err != nil {
					t.Fatalf("DeleteManagedPath: %v", err)
				}
				wantLive()
				if _, err := st.RestoreManagedPath(ctx, "library-local", trash.TrashID, filter, time.Unix(1700040100, 0)); err != nil {
					t.Fatalf("RestoreManagedPath: %v", err)
				}
				wantLive(saved, imported)
			}
		})
	}
}

func TestManagedPathOpsRejectTraversalAndRootEscape(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	outside := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}

	if _, err := st.CreateManagedFolder(ctx, "library-local", root, "../escape", filter); err == nil {
		t.Fatal("CreateManagedFolder accepted traversal name")
	}
	if _, err := st.CreateManagedFolder(ctx, "library-local", outside, "x", filter); err == nil {
		t.Fatal("CreateManagedFolder accepted parent outside root")
	}
	inside := filepath.Join(root, "inside")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MoveManagedPath(ctx, "library-local", inside, outside, filter); err == nil {
		t.Fatal("MoveManagedPath accepted destination outside root")
	}
}

// TestDeleteManagedPathRenameFailureLeavesNoTrashResidue proves the manifest
// DeleteManagedPath records BEFORE the trash rename never leaks: when the rename
// itself fails, the whole trash entry (manifest included) is discarded and the
// source file is left untouched at its original path.
func TestDeleteManagedPathRenameFailureLeavesNoTrashResidue(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("running as root: directory permissions do not deny renames")
	}
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}

	parent := filepath.Join(root, "locked")
	if err := os.Mkdir(parent, 0o750); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(parent, "item.txt")
	if err := os.WriteFile(target, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A read-only parent makes the trash rename fail: the move needs write
	// permission on the source's directory to unlink the name.
	//nolint:gosec // G302 does not distinguish directories: a dir needs its
	// execute bit, and 0555 is exactly the read-only-parent state under test.
	if err := os.Chmod(parent, 0o555); err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // G302: restoring owner rwx on a directory, not a file mode.
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

	if _, err := st.DeleteManagedPath(ctx, "library-local", target, filter, time.Unix(1700000000, 0)); err == nil {
		t.Fatal("DeleteManagedPath with an unrenameable source: want error")
	}
	//nolint:gosec // G304: path is built from t.TempDir(), not external input.
	if data, err := os.ReadFile(target); err != nil || string(data) != "media" {
		t.Fatalf("source = %q, err=%v; want it untouched", data, err)
	}
	entries, err := os.ReadDir(filepath.Join(root, ".beamfall-trash", "managed-fileops"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("trash root has %d entries, want none (the pre-rename manifest must not leak)", len(entries))
	}
}

// TestDeleteManagedPathDanglingManifestIsRecoverable exercises the only crash
// window the manifest-before-rename ordering leaves open: the manifest is durable
// but the entry is still at its original path. That state must be benign —
// restore refuses it without destroying anything, and the sweep reclaims the
// dangling record once expired while leaving the original file alone. (The
// reverse ordering's window — a trashed entry with no manifest — is invisible to
// both, i.e. an unrecoverable orphan.)
func TestDeleteManagedPathDanglingManifestIsRecoverable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}

	original := filepath.Join(root, "item.txt")
	if err := os.WriteFile(original, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	deletedAt := time.Unix(1700000000, 0).UTC()
	trash, err := st.DeleteManagedPath(ctx, "library-local", original, filter, deletedAt)
	if err != nil {
		t.Fatalf("DeleteManagedPath: %v", err)
	}
	// Simulate a crash between the durable manifest and the rename: the record is
	// on disk, the entry is not.
	if err := os.Rename(trash.TrashPath, original); err != nil {
		t.Fatal(err)
	}

	if _, err := st.RestoreManagedPath(ctx, "library-local", trash.TrashID, filter, deletedAt); err == nil {
		t.Fatal("RestoreManagedPath over a live original: want error")
	}
	//nolint:gosec // G304: path is built from t.TempDir(), not external input.
	if data, err := os.ReadFile(original); err != nil || string(data) != "media" {
		t.Fatalf("original after refused restore = %q, err=%v; want it untouched", data, err)
	}
	purged, skipped, err := st.SweepManagedFileTrash(ctx, deletedAt.Add(store.TrashRetention).Add(time.Hour))
	if err != nil {
		t.Fatalf("SweepManagedFileTrash: %v", err)
	}
	if skipped {
		t.Fatal("SweepManagedFileTrash unexpectedly skipped")
	}
	if purged != 1 {
		t.Fatalf("purged = %d, want 1 (the dangling record)", purged)
	}
	//nolint:gosec // G304: path is built from t.TempDir(), not external input.
	if data, err := os.ReadFile(original); err != nil || string(data) != "media" {
		t.Fatalf("original after sweep = %q, err=%v; want it untouched", data, err)
	}
	if _, err := os.Stat(filepath.Dir(trash.TrashPath)); !os.IsNotExist(err) {
		t.Fatalf("dangling trash dir still present: %v", err)
	}
}

// swappingConverter stands in for an FFmpeg engine whose staging artifact is
// replaced between the run and the admission — the post-check swap. Instead of a
// real output it leaves a symlink at the staging path aimed at a file outside
// every Library root, which is what an admission that re-walks the staging NAME
// would copy in and catalog as managed media.
type swappingConverter struct {
	target string
}

func (c *swappingConverter) ConvertFile(_ context.Context, _, dst, _ string) (string, string, store.MediaClass, error) {
	if err := os.Symlink(c.target, dst); err != nil {
		return "", "", "", err
	}
	return "mp4", "h264", store.MediaClassVideo, nil
}

// A staging artifact whose final component became a symlink is refused, and the
// refusal is a clean rollback: nothing is admitted into the Library root and the
// original is still in place, untrashed.
func TestConvertManagedFileRefusesSwappedStagingArtifact(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(canonicalRoot, "clip.mkv")
	importManagedFile(t, st, "library-local", src, "clip", "oshash-swap")

	outside := filepath.Join(t.TempDir(), "out-of-library.bin")
	if err := os.WriteFile(outside, []byte("never-admitted"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = st.ConvertManagedFile(ctx, "library-local", src, "h264-mp4",
		&swappingConverter{target: outside}, store.LibraryFilter{AllLibraries: true}, claimConvertLease(t, st), time.Unix(1700000000, 0))
	if err == nil {
		t.Fatal("ConvertManagedFile admitted a swapped staging artifact, want refusal")
	}
	// The refusal must come from the identity check itself, not from a later step
	// tripping over the consequences: the admission is where a swapped artifact
	// has to stop, before anything downstream reasons about it as managed media.
	if !strings.Contains(err.Error(), "changed identity") {
		t.Fatalf("ConvertManagedFile err = %v, want the admission identity refusal", err)
	}

	admitted := filepath.Join(canonicalRoot, "clip-h264-mp4.mp4")
	if _, statErr := os.Lstat(admitted); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("converted output exists after a refused admission: %v", statErr)
	}
	//nolint:gosec // G304: path is built from t.TempDir(), not external input.
	if data, readErr := os.ReadFile(src); readErr != nil || string(data) != "clip" {
		t.Fatalf("original after refused conversion = %q, err=%v; want it untouched", data, readErr)
	}
}

// The manifest is the ONLY proof a trash entry has expired, so a purge must
// refuse to read one it cannot resolve directly. Here an in-window entry's
// manifest name is re-pointed — with an ordinary same-directory symlink, the
// kind a root-scoped read would otherwise follow — at a planted record claiming
// the retention window closed. Following it turns the most destructive step in
// the managed-file path into an attacker-triggered early delete of live media.
func TestSweepManagedFileTrashRefusesSymlinkedManifest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}
	original := filepath.Join(root, "clip.mkv")
	if err := os.WriteFile(original, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0).UTC()
	// Deleted just now: the entry is well inside its retention window.
	trash, err := st.DeleteManagedPath(ctx, "library-local", original, filter, now)
	if err != nil {
		t.Fatalf("DeleteManagedPath: %v", err)
	}
	entryDir := filepath.Dir(trash.TrashPath)

	//nolint:gosec // G304: path is built from t.TempDir(), not external input.
	genuine, err := os.ReadFile(filepath.Join(entryDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read genuine manifest: %v", err)
	}
	expiredClaim := strings.Replace(string(genuine),
		now.Format(time.RFC3339Nano),
		now.Add(-store.TrashRetention).Add(-time.Hour).Format(time.RFC3339Nano), 1)
	if expiredClaim == string(genuine) {
		t.Fatalf("could not rewrite the manifest timestamp in %q", genuine)
	}
	planted := filepath.Join(entryDir, "manifest.planted.json")
	// The taint gosec tracks here is expiredClaim, not the destination: it is the
	// genuine manifest's bytes read back from disk, so the analysis treats them as
	// untrusted. Planting exactly those rewritten bytes IS the test — the sweep must
	// refuse to follow a symlinked manifest name however convincing the record it
	// points at. The destination is a fixed literal joined onto entryDir, which the
	// store derived from a t.TempDir() library root; neither is external input.
	//nolint:gosec // G703: content is this test's own rewritten manifest; path is a literal under t.TempDir().
	if err := os.WriteFile(planted, []byte(expiredClaim), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(entryDir, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	// A RELATIVE, same-directory link: nothing about it escapes the entry, so only
	// the refusal to follow a non-regular manifest name keeps it from being read.
	if err := os.Symlink("manifest.planted.json", filepath.Join(entryDir, "manifest.json")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	purged, skipped, err := st.SweepManagedFileTrash(ctx, now)
	if err != nil {
		t.Fatalf("SweepManagedFileTrash: %v", err)
	}
	if skipped {
		t.Fatal("SweepManagedFileTrash unexpectedly skipped")
	}
	if purged != 0 {
		t.Fatalf("purged = %d, want 0 (an entry whose expiry cannot be proved is never purged)", purged)
	}
	if _, err := os.Stat(trash.TrashPath); err != nil {
		t.Fatalf("in-window entry destroyed on a planted expiry claim: %v", err)
	}
}

// A trash manifest whose name became a symlink is refused rather than read. The
// manifest names the path a restore moves the entry back to, so following a
// substituted one would let a planted record redirect the restore.
func TestRestoreManagedPathRefusesSymlinkedManifest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}
	original := filepath.Join(root, "clip.mkv")
	if err := os.WriteFile(original, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0).UTC()
	trash, err := st.DeleteManagedPath(ctx, "library-local", original, filter, now)
	if err != nil {
		t.Fatalf("DeleteManagedPath: %v", err)
	}
	entryDir := filepath.Dir(trash.TrashPath)
	manifest := filepath.Join(entryDir, "manifest.json")
	if err := os.Rename(manifest, filepath.Join(entryDir, "manifest.aside.json")); err != nil {
		t.Fatalf("move manifest aside: %v", err)
	}
	// Relative and inside the entry directory: a root-scoped read would happily
	// follow it, so the refusal has to come from rejecting a non-regular name.
	if err := os.Symlink("manifest.aside.json", manifest); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, err := st.RestoreManagedPath(ctx, "library-local", trash.TrashID, filter, now); err == nil {
		t.Fatal("RestoreManagedPath read a symlinked manifest, want refusal")
	}
	if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused restore moved the entry back: %v", err)
	}
}

// restoreTrashFixture deletes one Library file into managed trash and returns
// what the CORE-4770 tests need: the store, the trash record, the restored
// original path and a server-readable file outside every Library root.
func restoreTrashFixture(t *testing.T) (*store.Store, store.ManagedTrash, string, string) {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t)
	base := t.TempDir()
	root := filepath.Join(base, "library")
	outsideDir := filepath.Join(base, "outside")
	for _, dir := range []string{root, outsideDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(root, "clip.mkv")
	if err := os.WriteFile(original, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outside, []byte("outside the library"), 0o600); err != nil {
		t.Fatal(err)
	}
	trash, err := st.DeleteManagedPath(ctx, "library-local", original, store.LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0).UTC())
	if err != nil {
		t.Fatalf("DeleteManagedPath: %v", err)
	}
	return st, trash, original, outside
}

// writeForgedTrashManifest overwrites a trash entry's manifest with a record
// Core did not write, as someone with write access to the Library folder could.
func writeForgedTrashManifest(t *testing.T, trash store.ManagedTrash, id, trashPath string) {
	t.Helper()
	manifest := fmt.Sprintf(`{"id":%q,"originalPath":%q,"trashPath":%q,"kind":%q,"deletedAt":"2023-11-14T22:13:20Z"}`,
		id, trash.OriginalPath, trashPath, trash.Kind)
	if err := os.WriteFile(filepath.Join(filepath.Dir(trash.TrashPath), "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
}

// assertRestoreRefusedKeepsOutside checks a refused restore left both the
// Library path empty and the outside file in place.
func assertRestoreRefusedKeepsOutside(t *testing.T, st *store.Store, trash store.ManagedTrash, original, outside string) {
	t.Helper()
	_, err := st.RestoreManagedPath(context.Background(), "library-local", trash.TrashID, store.LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0).UTC())
	if err == nil {
		t.Fatal("RestoreManagedPath accepted a trash entry Core did not write, want refusal")
	}
	if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused restore wrote the Library path: %v", err)
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "outside the library" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("refused restore disturbed the file outside the Library: %q, %v", data, err)
	}
}

// CORE-4770: a planted manifest whose trashPath names a file outside the trash
// entry must not move that file into the Library.
func TestRestoreManagedPathRefusesForgedTrashPath(t *testing.T) {
	t.Parallel()
	st, trash, original, outside := restoreTrashFixture(t)
	writeForgedTrashManifest(t, trash, trash.TrashID, outside)
	assertRestoreRefusedKeepsOutside(t, st, trash, original, outside)
}

// CORE-4770: a manifest is only valid in the entry directory it names.
func TestRestoreManagedPathRefusesMismatchedTrashID(t *testing.T) {
	t.Parallel()
	st, trash, original, outside := restoreTrashFixture(t)
	writeForgedTrashManifest(t, trash, "someotherentry", trash.TrashPath)
	assertRestoreRefusedKeepsOutside(t, st, trash, original, outside)
}

// CORE-4770: an entry replaced by a symlink must not be followed into the Library.
func TestRestoreManagedPathRefusesSymlinkedEntry(t *testing.T) {
	t.Parallel()
	st, trash, original, outside := restoreTrashFixture(t)
	if err := os.Remove(trash.TrashPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, trash.TrashPath); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	assertRestoreRefusedKeepsOutside(t, st, trash, original, outside)
}

// CORE-4770: a trashPath that only matches after cleaning (<dir>/link/../entry)
// resolves through link, so it must be refused rather than moved.
func TestRestoreManagedPathRefusesUncleanTrashPath(t *testing.T) {
	t.Parallel()
	st, trash, original, _ := restoreTrashFixture(t)
	entryDir := filepath.Dir(trash.TrashPath)
	outsideDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(outsideDir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(outsideDir, "entry")
	if err := os.WriteFile(outside, []byte("outside the library"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outsideDir, "sub"), filepath.Join(entryDir, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	writeForgedTrashManifest(t, trash, trash.TrashID, strings.Join([]string{entryDir, "link", "..", "entry"}, string(filepath.Separator)))
	assertRestoreRefusedKeepsOutside(t, st, trash, original, outside)
}

// CORE-4770: an entry directory replaced by a symlink to an outside directory
// holding a self-consistent manifest must not be read or restored from.
func TestRestoreManagedPathRefusesSymlinkedEntryDir(t *testing.T) {
	t.Parallel()
	st, trash, original, _ := restoreTrashFixture(t)
	entryDir := filepath.Dir(trash.TrashPath)
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "entry")
	if err := os.WriteFile(outside, []byte("outside the library"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"id":%q,"originalPath":%q,"trashPath":%q,"kind":%q,"deletedAt":"2023-11-14T22:13:20Z"}`,
		trash.TrashID, trash.OriginalPath, trash.TrashPath, trash.Kind)
	if err := os.WriteFile(filepath.Join(outsideDir, "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(entryDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, entryDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	assertRestoreRefusedKeepsOutside(t, st, trash, original, outside)
}

// CORE-4770: "." joins to the trash root itself; restoring it must be refused
// and must leave every other entry in place.
func TestRestoreManagedPathRefusesDotTrashID(t *testing.T) {
	t.Parallel()
	st, trash, _, _ := restoreTrashFixture(t)
	trashRoot := filepath.Dir(filepath.Dir(trash.TrashPath))
	planted := filepath.Join(filepath.Dir(filepath.Dir(trashRoot)), "planted.mkv")
	if err := os.WriteFile(filepath.Join(trashRoot, "entry"), []byte("planted"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"id":%q,"originalPath":%q,"trashPath":%q,"kind":%q,"deletedAt":"2023-11-14T22:13:20Z"}`,
		filepath.Base(trashRoot), planted, filepath.Join(trashRoot, "entry"), trash.Kind)
	if err := os.WriteFile(filepath.Join(trashRoot, "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RestoreManagedPath(context.Background(), "library-local", ".", store.LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0).UTC()); err == nil {
		t.Fatal(`RestoreManagedPath accepted trashID ".", want refusal`)
	}
	if _, err := os.Lstat(trash.TrashPath); err != nil {
		t.Fatalf("refused restore removed another trash entry: %v", err)
	}
}

// CORE-4770: delete must refuse a trash directory reached through a symlink,
// since restore and the sweep would refuse the entry it created there.
func TestDeleteManagedPathRefusesSymlinkedTrashDir(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	base := t.TempDir()
	root := filepath.Join(base, "library")
	outsideDir := filepath.Join(base, "outside")
	for _, dir := range []string{root, outsideDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(root, ".beamfall-trash")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	original := filepath.Join(root, "clip.mkv")
	if err := os.WriteFile(original, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteManagedPath(ctx, "library-local", original, store.LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0).UTC()); err == nil {
		t.Fatal("DeleteManagedPath accepted a symlinked trash directory, want refusal")
	}
	if data, err := os.ReadFile(original); err != nil || string(data) != "media" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("refused delete disturbed the original: %q, %v", data, err)
	}
	if entries, err := os.ReadDir(outsideDir); err != nil || len(entries) != 0 {
		t.Fatalf("refused delete wrote outside the Library: %v, %v", entries, err)
	}
}

// CORE-4770: an unsafe trash directory in one Library root must not block
// restoring a real entry from another root.
func TestRestoreManagedPathSkipsUnsafeTrashInOtherRoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	base := t.TempDir()
	first := filepath.Join(base, "first")
	second := filepath.Join(base, "second")
	outsideDir := filepath.Join(base, "outside")
	for _, dir := range []string{first, second, outsideDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{first, second}); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(second, "clip.mkv")
	if err := os.WriteFile(original, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	trash, err := st.DeleteManagedPath(ctx, "library-local", original, store.LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0).UTC())
	if err != nil {
		t.Fatalf("DeleteManagedPath: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(first, ".beamfall-trash")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := st.RestoreManagedPath(ctx, "library-local", trash.TrashID, store.LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0).UTC()); err != nil {
		t.Fatalf("RestoreManagedPath from the second root: %v", err)
	}
	if data, err := os.ReadFile(original); err != nil || string(data) != "media" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("restored file: %q, %v", data, err)
	}
}

// CORE-4770: the sweep needs only when an entry was deleted, not a restorable
// entry, so expired trash still goes after its Library folder moves (its
// manifest names the old path) or when its entry is one restore would refuse.
func TestSweepManagedFileTrashPurgesUnrestorableExpiredEntries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	base := t.TempDir()
	oldRoot, newRoot := filepath.Join(base, "old"), filepath.Join(base, "new")
	if err := os.MkdirAll(oldRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{oldRoot}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}
	now := time.Unix(1700000000, 0).UTC()
	deletedAt := now.Add(-store.TrashRetention).Add(-time.Hour)
	var trashDirs []string
	for _, name := range []string{"moved.txt", "irregular.txt"} {
		if err := os.WriteFile(filepath.Join(oldRoot, name), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		trash, err := st.DeleteManagedPath(ctx, "library-local", filepath.Join(oldRoot, name), filter, deletedAt)
		if err != nil {
			t.Fatalf("DeleteManagedPath(%s): %v", name, err)
		}
		trashDirs = append(trashDirs, filepath.Dir(trash.TrashPath))
	}
	// One entry becomes a symlink, which restore refuses.
	entry := filepath.Join(trashDirs[1], "entry")
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nowhere", entry); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Rename(oldRoot, newRoot); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{newRoot}); err != nil {
		t.Fatal(err)
	}
	purged, _, err := st.SweepManagedFileTrash(ctx, now)
	if err != nil {
		t.Fatalf("SweepManagedFileTrash: %v", err)
	}
	if purged != 2 {
		t.Fatalf("purged = %d, want 2", purged)
	}
	for _, dir := range trashDirs {
		moved := filepath.Join(newRoot, strings.TrimPrefix(dir, oldRoot))
		if _, err := os.Lstat(moved); !os.IsNotExist(err) {
			t.Fatalf("expired trash dir %s still present: %v", moved, err)
		}
	}
}

// TestRestoreManagedPathRestoresUnreadableFile proves holding the trash entry
// open for its identity does not cost restore a file the server can move but
// not read (CORE-4770).
func TestRestoreManagedPathRestoresUnreadableFile(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("running as root: file permissions do not deny reads")
	}
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}
	target := filepath.Join(root, "locked.txt")
	if err := os.WriteFile(target, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o000); err != nil {
		t.Fatal(err)
	}
	trash, err := st.DeleteManagedPath(ctx, "library-local", target, filter, time.Unix(1700000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RestoreManagedPath(ctx, "library-local", trash.TrashID, filter, time.Unix(1700000001, 0)); err != nil {
		t.Fatalf("restore of an unreadable file: %v", err)
	}
	if info, err := os.Lstat(target); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("restored file = %v, %v; want a regular file", info, err)
	}
}

// CORE-4770: a malformed manifest in one Library root is refused like a forged
// one, so it does not block restoring the real entry from another root.
func TestRestoreManagedPathSkipsMalformedManifestInOtherRoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	base := t.TempDir()
	first := filepath.Join(base, "first")
	second := filepath.Join(base, "second")
	for _, dir := range []string{first, second} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{first, second}); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(second, "clip.mkv")
	if err := os.WriteFile(original, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	trash, err := st.DeleteManagedPath(ctx, "library-local", original, store.LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0).UTC())
	if err != nil {
		t.Fatalf("DeleteManagedPath: %v", err)
	}
	planted := filepath.Join(first, ".beamfall-trash", "managed-fileops", trash.TrashID)
	if err := os.MkdirAll(planted, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(planted, "manifest.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RestoreManagedPath(ctx, "library-local", trash.TrashID, store.LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0).UTC()); err != nil {
		t.Fatalf("RestoreManagedPath from the second root: %v", err)
	}
	if data, err := os.ReadFile(original); err != nil || string(data) != "media" { //nolint:gosec // G304: test-owned temp directory.
		t.Fatalf("restored file: %q, %v", data, err)
	}
}

// CORE-4770: files a share client leaves in a trash entry directory do not
// keep it, manifest-less, where the sweep would never reclaim it.
func TestRestoreManagedPathRemovesClientLeftovers(t *testing.T) {
	t.Parallel()
	st, trash, original, _ := restoreTrashFixture(t)
	entryDir := filepath.Dir(trash.TrashPath)
	if err := os.WriteFile(filepath.Join(entryDir, ".DS_Store"), []byte("finder"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RestoreManagedPath(context.Background(), "library-local", trash.TrashID, store.LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0).UTC()); err != nil {
		t.Fatalf("RestoreManagedPath: %v", err)
	}
	if _, err := os.Stat(original); err != nil {
		t.Fatalf("restored file: %v", err)
	}
	if _, err := os.Lstat(entryDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore left its trash entry directory: %v", err)
	}
}
