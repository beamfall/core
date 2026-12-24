package store

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

// replaceFile puts another file at path, as a new download would.
func replaceFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writeAt(t, path, "another file")
}

// swapForEmpty puts an empty folder where dir was, as an unplugged drive leaves
// its mount point, and returns the way back.
func swapForEmpty(t *testing.T, dir string) (restore func()) {
	t.Helper()
	if err := os.Rename(dir, dir+"-away"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Remove(dir); err != nil {
			t.Fatalf("the empty mount point was written to: %v", err)
		}
		if err := os.Rename(dir+"-away", dir); err != nil {
			t.Fatal(err)
		}
	}
}

func dedicatedFolderSpec() *sdk.FileManagementSpec {
	spec := companionSpec()
	spec.FolderUnitMode = "dedicated-media-dir"
	spec.CompanionSidecars = append(spec.CompanionSidecars, sdk.CompanionSidecarSpec{
		Kind: "subtitle", MatchMode: "stem-suffix", Suffixes: []string{""}, Extensions: []string{"srt"}, RenameWithMedia: true})
	return spec
}

// Whatever a plan moves or trashes is what its preview showed (CORE-5042).
func TestFilePlanStopsWhenWhatItTakesAlongChanged(t *testing.T) {
	change := map[string]func(t *testing.T, folder string){
		"file replaced":      func(t *testing.T, folder string) { replaceFile(t, filepath.Join(folder, "a.mp4")) },
		"companion replaced": func(t *testing.T, folder string) { replaceFile(t, filepath.Join(folder, "a.srt")) },
	}
	anything := maps.Clone(change)
	anything["other cataloged file replaced"] = func(t *testing.T, folder string) { replaceFile(t, filepath.Join(folder, "more", "b.mp4")) }
	anything["file added"] = func(t *testing.T, folder string) { writeAt(t, filepath.Join(folder, "more", "new.txt"), "new") }
	anything["folder added"] = func(t *testing.T, folder string) { writeAt(t, filepath.Join(folder, "extra", "new.txt"), "new") }
	anything["file removed"] = func(t *testing.T, folder string) {
		if err := os.Remove(filepath.Join(folder, "a.srt")); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		kind    FilePlanKind
		ask     string
		spec    *sdk.FileManagementSpec
		more    bool
		changes map[string]func(*testing.T, string)
	}{
		{"trash a file", FilePlanTrash, "Film/a.mp4", companionSpec(), true, change},
		{"trash a file with its folder", FilePlanTrash, "Film/a.mp4", dedicatedFolderSpec(), false, change},
		{"move a file with its folder", FilePlanMove, "Film/a.mp4", dedicatedFolderSpec(), false, change},
		{"trash a folder", FilePlanTrash, "Film", companionSpec(), true, anything},
		{"move a folder", FilePlanMove, "Film", companionSpec(), true, anything},
		{"rename a folder", FilePlanRename, "Film", companionSpec(), true, anything},
	} {
		for name, change := range tc.changes {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				st, root := namingLibrary(t)
				folder := filepath.Join(root, "Film")
				importFileOnDisk(t, st, "library-local", filepath.Join(folder, "a.mp4"), "a", "a")
				writeAt(t, filepath.Join(folder, "a.srt"), "words")
				if tc.more {
					importFileOnDisk(t, st, "library-local", filepath.Join(folder, "more", "b.mp4"), "b", "b")
				}
				if err := os.Mkdir(filepath.Join(root, "Dest"), 0o750); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(root, tc.ask)
				req := FilePlanRequest{LibraryID: "library-local", Kind: tc.kind, Paths: []string{path},
					Renames: []ManagedPathRename{{Path: path, Name: "Renamed"}}, DestinationFolder: filepath.Join(root, "Dest")}
				plan := previewPlan(t, st, req, tc.spec)
				if !strings.HasSuffix(tc.ask, ".mp4") || tc.spec.FolderUnitMode != "" {
					if len(plan.Actions) != 1 || plan.Actions[0].SourcePath != folder {
						t.Fatalf("planned %+v, want the folder", plan.Actions)
					}
				}
				change(t, folder)
				before := tree(t, root)
				if _, err := applyPlan(st, req, tc.spec, plan); err == nil {
					t.Error("applied to files the preview did not list")
				}
				if got := tree(t, root); !maps.Equal(got, before) {
					t.Errorf("files = %q, want %q", got, before)
				}
			})
		}
	}
}

// changeOnce is a context that runs change as soon as when is true. The apply
// asks its context at every statement, so this is a change between two steps.
// database/sql also asks from its own goroutines, so mu guards change.
type changeOnce struct {
	context.Context
	mu     sync.Mutex
	when   func() bool
	change func()
}

func (c *changeOnce) Done() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.change != nil && c.when() {
		change := c.change
		c.change = nil
		change()
	}
	return c.Context.Done()
}

// The disk can change while a plan runs. Each step looks again, and the steps
// before it are taken back.
func TestFilePlanStopsWhenAFileChangesMidway(t *testing.T) {
	for _, tc := range []struct{ name, second, changed string }{
		{"file", "b.mp4", "b.mp4"},
		{"companion", "b.mp4", "b-cover.jpg"},
		{"in a folder", "Set", "Set/c.mp4"},
	} {
		for _, kind := range []FilePlanKind{FilePlanMove, FilePlanTrash} {
			t.Run(tc.name+"/"+string(kind), func(t *testing.T) {
				st, root := namingLibrary(t)
				for _, name := range []string{"a", "b", "Set/c"} {
					importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", name+".mp4"), name, name)
				}
				writeAt(t, filepath.Join(root, "in", "b-cover.jpg"), "cover")
				if err := os.Mkdir(filepath.Join(root, "Dest"), 0o750); err != nil {
					t.Fatal(err)
				}
				first := filepath.Join(root, "in", "a.mp4")
				req := FilePlanRequest{LibraryID: "library-local", Kind: kind, DestinationFolder: filepath.Join(root, "Dest"),
					Paths: []string{first, filepath.Join(root, "in", tc.second)}}
				plan := previewPlan(t, st, req, companionSpec())
				req.ExpectedPlanHash = plan.PlanHash
				want := tree(t, root)
				want["in/"+tc.changed] = "another file"
				ctx := &changeOnce{Context: context.Background(),
					when:   func() bool { _, err := os.Lstat(first); return err != nil },
					change: func() { replaceFile(t, filepath.Join(root, "in", tc.changed)) }}
				_, _, err := st.FilePlanApply(ctx, req, companionSpec(), LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0))
				if ctx.change != nil {
					t.Fatal("the change never ran")
				}
				if err == nil || !strings.Contains(err.Error(), "since the plan was made") {
					t.Errorf("apply error = %v, want a refusal", err)
				}
				if got := tree(t, root); !maps.Equal(got, want) {
					t.Errorf("files = %q, want %q", got, want)
				}
			})
		}
	}
}

// A plan may change a folder it moves later, however the catalog spells its path.
func TestFilePlanMovesAFolderItChangedUnderAnotherSpelling(t *testing.T) {
	const composed, split = "\u00e9.mp4", "e\u0301.mp4"
	for _, linked := range []bool{true, false} {
		name := map[bool]string{true: "linked root", false: "unicode"}[linked]
		t.Run(name, func(t *testing.T) {
			st, real := namingLibrary(t)
			root, file := real, "a.mp4"
			if linked {
				root = filepath.Join(t.TempDir(), "link")
				if err := os.Symlink(real, root); err != nil {
					t.Fatal(err)
				}
				if err := st.SetLibraryRoots(context.Background(), "library-local", []string{root}); err != nil {
					t.Fatal(err)
				}
			} else {
				needFolding(t, root, false, true)
				writeAt(t, filepath.Join(root, "in", split), "")
				file = composed
			}
			path := filepath.Join(root, "in", file)
			importFileOnDisk(t, st, "library-local", path, "a", "a")
			req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanRename, Renames: []ManagedPathRename{
				{Path: path, Name: "c.mp4"}, {Path: filepath.Join(root, "in"), Name: "out"}}}
			if _, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil)); err != nil {
				t.Fatal(err)
			}
			if got := tree(t, real); !maps.Equal(got, map[string]string{"out/c.mp4": "a bytes"}) {
				t.Errorf("files = %q", got)
			}
		})
	}
}

// A folder that cannot be read refuses its own row, and names itself.
func TestFilePlanRefusesOnlyTheUnreadableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	for _, kind := range []FilePlanKind{FilePlanTrash, FilePlanMove, FilePlanRename} {
		t.Run(string(kind), func(t *testing.T) {
			st, root := namingLibrary(t)
			good, bad, closed := filepath.Join(root, "good"), filepath.Join(root, "bad"), filepath.Join(root, "bad", "closed")
			importFileOnDisk(t, st, "library-local", filepath.Join(good, "a.mp4"), "a", "a")
			importFileOnDisk(t, st, "library-local", filepath.Join(closed, "b.mp4"), "b", "b")
			if err := errors.Join(os.Mkdir(filepath.Join(root, "Dest"), 0o750), os.Chmod(closed, 0)); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(closed, 0o700) }) //nolint:gosec // a folder needs its execute bit.
			req := FilePlanRequest{LibraryID: "library-local", Kind: kind, Paths: []string{good, bad}, DestinationFolder: filepath.Join(root, "Dest"),
				Renames: []ManagedPathRename{{Path: good, Name: "good2"}, {Path: bad, Name: "bad2"}}}
			plan := previewPlan(t, st, req, nil)
			if len(plan.Actions) != 2 || !plan.HasConflicts || plan.Actions[0].Conflict || !plan.Actions[1].Conflict ||
				!strings.Contains(plan.Actions[1].ConflictMsg, "cannot be read: "+closed) {
				t.Fatalf("plan = %+v, want only the unreadable folder refused", plan.Actions)
			}
			if _, err := applyPlan(st, req, nil, plan); err == nil {
				t.Error("applied to a folder that cannot be read")
			}
			req.ExcludedIndices = []int{1}
			if _, err := applyPlan(st, req, nil, plan); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(good); err == nil {
				t.Error("the other folder stayed")
			}
			if _, err := os.Lstat(closed); err != nil {
				t.Errorf("the unreadable folder left: %v", err)
			}
		})
	}
}

// A plan may change a folder and then move it.
func TestFilePlanMovesAFolderItChanged(t *testing.T) {
	st, root := namingLibrary(t)
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "a.mp4"), "a", "a")
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "more", "b.mp4"), "b", "b")
	before := tree(t, root)
	req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanRename, Renames: []ManagedPathRename{
		{Path: filepath.Join(root, "in", "a.mp4"), Name: "c.mp4"},
		{Path: filepath.Join(root, "in", "more"), Name: "less"},
		{Path: filepath.Join(root, "in"), Name: "out"}}}
	if _, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil)); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"out/c.mp4": before["in/a.mp4"], "out/less/b.mp4": before["in/more/b.mp4"]}
	if got := tree(t, root); !maps.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
}

// An unplugged drive may leave its empty mount point. The undo waits for it.
func TestUndoWaitsForItsDrive(t *testing.T) {
	type library struct {
		batch BulkOpBatch
		away  string
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, st *Store, root string) library
	}{
		{"organized", func(t *testing.T, st *Store, root string) library {
			importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "x.mp4"), "A", "a")
			req := organizeRequest("{title}.{ext}", "")
			req.Organize.PruneEmptyDirs = true
			batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
			if err != nil {
				t.Fatal(err)
			}
			return library{batch, root}
		}},
		{"trashed", func(t *testing.T, st *Store, root string) library {
			importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "x.mp4"), "A", "a")
			req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanTrash, Paths: []string{filepath.Join(root, "in", "x.mp4")}}
			batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
			if err != nil {
				t.Fatal(err)
			}
			return library{batch, root}
		}},
		{"moved to another root", func(t *testing.T, st *Store, root string) library {
			second := filepath.Join(t.TempDir(), "second")
			writeAt(t, filepath.Join(second, "Dest", "other.txt"), "other")
			if err := st.SetLibraryRoots(context.Background(), "library-local", []string{root, second}); err != nil {
				t.Fatal(err)
			}
			importFileOnDisk(t, st, "library-local", filepath.Join(root, "x.mp4"), "A", "a")
			req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanMove, Paths: []string{filepath.Join(root, "x.mp4")}, DestinationFolder: filepath.Join(second, "Dest")}
			batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
			if err != nil {
				t.Fatal(err)
			}
			return library{batch, root}
		}},
		{"mounted below the root", func(t *testing.T, st *Store, root string) library {
			mount := filepath.Join(root, "drive")
			importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "x.mp4"), "A", "a")
			importFileOnDisk(t, st, "library-local", filepath.Join(mount, "y.mp4"), "B", "b")
			req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanRename, Renames: []ManagedPathRename{
				{Path: filepath.Join(root, "in", "x.mp4"), Name: "x2.mp4"}, {Path: filepath.Join(mount, "y.mp4"), Name: "y2.mp4"}}}
			batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
			if err != nil {
				t.Fatal(err)
			}
			setJournaledMount(t, st, batch, "y2.mp4", mount, mount)
			return library{batch, mount}
		}},
		{"moved off a drive below the root", func(t *testing.T, st *Store, root string) library {
			mount := filepath.Join(root, "drive")
			importFileOnDisk(t, st, "library-local", filepath.Join(mount, "y.mp4"), "B", "b")
			if err := os.Mkdir(filepath.Join(root, "Dest"), 0o750); err != nil {
				t.Fatal(err)
			}
			req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanMove, Paths: []string{filepath.Join(mount, "y.mp4")}, DestinationFolder: filepath.Join(root, "Dest")}
			batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
			if err != nil {
				t.Fatal(err)
			}
			setJournaledMount(t, st, batch, "Dest", mount, "")
			return library{batch, mount}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, root := namingLibrary(t)
			lib := tc.setup(t, st, root)
			cataloged, files := catalogPaths(t, st), tree(t, root)
			plugIn := swapForEmpty(t, lib.away)
			litter := filepath.Join(lib.away, ".DS_Store")
			if lib.away != root {
				litter = filepath.Join(lib.away, "leftover.txt") // Not empty, yet no mount.
			}
			writeAt(t, litter, "left in the mount point")
			refuseUndo(t, st, lib.batch)
			if err := os.Remove(litter); err != nil {
				t.Fatal(err)
			}
			if got := catalogPaths(t, st); !slices.Equal(got, cataloged) {
				t.Errorf("cataloged at %q, want %q", got, cataloged)
			}
			plugIn()
			if got := tree(t, root); !maps.Equal(got, files) {
				t.Errorf("files = %q, want %q", got, files)
			}
			if lib.away != root {
				// A folder the test cannot mount: whatever it holds, its drive is away.
				refuseUndo(t, st, lib.batch)
				return
			}
			if left := undoPlan(t, st, lib.batch); len(left) != 0 {
				t.Errorf("with the drive back, undo left %v", left)
			}
		})
	}
}

func refuseUndo(t *testing.T, st *Store, batch BulkOpBatch) {
	t.Helper()
	_, err := st.UndoBatch(context.Background(), batch.ID, everyLibrary, time.Unix(1700000060, 0))
	if err == nil || !strings.Contains(err.Error(), "drive") {
		t.Errorf("undo while the drive is away = %v, want a refusal", err)
	}
}

// A file that was deleted holds nothing up: the root it was in is there.
func TestUndoGoesOnWithoutADeletedFile(t *testing.T) {
	for _, kind := range []FilePlanKind{FilePlanRename, FilePlanTrash} {
		t.Run(string(kind), func(t *testing.T) {
			st, first := namingLibrary(t)
			second, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := st.SetLibraryRoots(context.Background(), "library-local", []string{first, second}); err != nil {
				t.Fatal(err)
			}
			a, b := filepath.Join(first, "a.mp4"), filepath.Join(second, "b.mp4")
			importFileOnDisk(t, st, "library-local", a, "a", "a")
			importFileOnDisk(t, st, "library-local", b, "b", "b")
			writeAt(t, filepath.Join(second, "other.txt"), "other")
			req := FilePlanRequest{LibraryID: "library-local", Kind: kind, Paths: []string{a, b},
				Renames: []ManagedPathRename{{Path: a, Name: "a2.mp4"}, {Path: b, Name: "b2.mp4"}}}
			batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
			if err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(os.RemoveAll(filepath.Join(second, "b2.mp4")), os.RemoveAll(filepath.Join(second, managedFileTrashDir))); err != nil {
				t.Fatal(err)
			}
			if left := undoPlan(t, st, batch); len(left) != 1 || left["b.mp4"] == "" {
				t.Errorf("reported %q, want b.mp4", left)
			}
			if got := filesByName(t, first); !maps.Equal(got, map[string]string{"a.mp4": "a bytes"}) {
				t.Errorf("first root = %q", got)
			}
		})
	}
}

// Moving the last file out empties a root. That is no missing drive.
func TestUndoFillsARootItEmptied(t *testing.T) {
	st, first := namingLibrary(t)
	second, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{first, second}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(second, "Dest"), 0o750); err != nil {
		t.Fatal(err)
	}
	importFileOnDisk(t, st, "library-local", filepath.Join(first, "a.mp4"), "a", "a")
	req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanMove, Paths: []string{filepath.Join(first, "a.mp4")}, DestinationFolder: filepath.Join(second, "Dest")}
	batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
	if err != nil {
		t.Fatal(err)
	}
	if left := undoPlan(t, st, batch); len(left) != 0 || len(tree(t, first)) != 1 {
		t.Errorf("undo left %q, first root %q", left, tree(t, first))
	}
}

// So does an organize without a plan, from a root that is a link.
func TestUndoFillsALinkedRootItEmptied(t *testing.T) {
	for _, prune := range []bool{false, true} {
		st, real := namingLibrary(t)
		first := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(real, first); err != nil {
			t.Fatal(err)
		}
		second, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetLibraryRoots(context.Background(), "library-local", []string{first, second}); err != nil {
			t.Fatal(err)
		}
		old := "a.mp4"
		if prune {
			old = "in/a.mp4"
		}
		importFileOnDisk(t, st, "library-local", filepath.Join(first, old), "a", "a")
		batch, err := st.OrganizeApplyWithOptions(context.Background(), "library-local",
			OrganizeOptions{Template: "{title}.{ext}", TargetRoot: second, PruneEmptyDirs: prune},
			LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}, time.Unix(1700000000, 0))
		if err != nil {
			t.Fatal(err)
		}
		if entries, err := os.ReadDir(real); err != nil || len(entries) != 0 {
			t.Fatalf("the root holds %v, %v, want nothing", entries, err)
		}
		if left := undoPlan(t, st, batch); len(left) != 0 || tree(t, real)[old] == "" {
			t.Errorf("prune %v: undo left %q, first root %q", prune, left, tree(t, real))
		}
	}
}

// A share may make up a creation date that changes, which would refuse an undo
// for good.
func TestOnlyLocalDrivesAreToldByTheirDate(t *testing.T) {
	for _, tc := range []struct {
		name  string
		magic int64
		want  bool
	}{
		{"apfs", 0, true},
		{"hfs", 0, true},
		{"", 0xEF53, true},     // ext4
		{"", 0x58465342, true}, // XFS
		{"", 0x9123683E, true}, // Btrfs
		{"", 0x2FC12FC1, true}, // ZFS
		{"", 0xF2F52010, true}, // F2FS
		{"smbfs", 0, false},
		{"nfs", 0, false},
		{"afpfs", 0, false},
		{"webdav", 0, false},
		{"macfuse", 0, false},
		{"", 0xFF534D42, false}, // CIFS
		{"", 0xFE534D42, false}, // SMB2
		{"", 0x517B, false},     // SMB
		{"", 0x6969, false},     // NFS
		{"", 0x65735546, false}, // FUSE
		{"", 0x01021997, false}, // 9P
		{"", 0x00C36400, false}, // Ceph
		{"", 0, false},
	} {
		if got := classifyDataDirFilesystem(tc.name, tc.magic).keepsCreationDate(); got != tc.want {
			t.Errorf("%q %#x: keeps its date = %v, want %v", tc.name, tc.magic, got, tc.want)
		}
	}
	if got := folderBirth("/dev"); got != "" { // Never on a drive.
		t.Errorf("/dev is dated %s", got)
	}
}

// Another drive in the place of the recorded one is not that drive.
func TestUndoKnowsTheDrive(t *testing.T) {
	const mount = "/" // The one folder that is a mount point wherever this runs.
	if folderBirth(mount) == "" {
		t.Skip("this file system does not date its folders")
	}
	for id, waits := range map[string]bool{"1": true, folderBirth(mount): false} {
		st, root := namingLibrary(t)
		importFileOnDisk(t, st, "library-local", filepath.Join(root, "x.mp4"), "A", "a")
		req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: filepath.Join(root, "x.mp4"), Name: "y.mp4"}}}
		batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
		if err != nil {
			t.Fatal(err)
		}
		// Whatever drive the test runs on, the journal tells it from others.
		moved := movedState(root, filepath.Join(root, "x.mp4"), filepath.Join(root, "y.mp4"))
		if moved.OldMountID != moved.NewMountID || moved.NewMount != "" && moved.NewMountID != folderBirth(moved.NewMount) {
			t.Errorf("journaled drive = %+v", moved)
		}
		setJournaledMount(t, st, batch, "y.mp4", mount, mount)
		if _, err := st.catalogW.ExecContext(context.Background(),
			`UPDATE op_batch_item SET prior_state = json_set(prior_state, '$.oldMountId', ?, '$.newMountId', ?)`, id, id); err != nil {
			t.Fatal(err)
		}
		if waits {
			refuseUndo(t, st, batch)
		} else if left := undoPlan(t, st, batch); len(left) != 0 {
			t.Errorf("undo left %q", left)
		}
	}
}

// setJournaledMount records a mount that the test cannot make.
func setJournaledMount(t *testing.T, st *Store, batch BulkOpBatch, moved, old, now string) {
	t.Helper()
	result, err := st.catalogW.ExecContext(context.Background(),
		`UPDATE op_batch_item SET prior_state = json_set(prior_state, '$.oldMount', ?, '$.newMount', ?)
		 WHERE batch_id = ? AND json_extract(prior_state, '$.newPath') LIKE ?`, old, now, batch.ID, "%"+moved+"%")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("changed %d journal rows: %v", n, err)
	}
}

// A file at the old place counts as put back only if it is the one that moved.
func TestUndoKnowsTheFileItMoved(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, now, old string)
		left   bool
	}{
		{"put back by hand", func(t *testing.T, now, old string) {
			if err := os.Rename(now, old); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"another file", func(t *testing.T, now, old string) {
			if err := os.Remove(now); err != nil {
				t.Fatal(err)
			}
			writeAt(t, old, "another file")
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, root := namingLibrary(t)
			old, now := filepath.Join(root, "in", "x.mp4"), filepath.Join(root, "in", "A.mp4")
			importFileOnDisk(t, st, "library-local", old, "A", "a")
			writeAt(t, filepath.Join(root, "in", "x-cover.jpg"), "cover")
			req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: old, Name: "A.mp4"}}}
			batch, err := applyPlan(st, req, companionSpec(), previewPlan(t, st, req, companionSpec()))
			if err != nil {
				t.Fatal(err)
			}
			tc.change(t, now, old)
			left := undoPlan(t, st, batch)
			wantAt, wantCover := old, "in/x-cover.jpg"
			if tc.left {
				wantAt, wantCover = now, "in/A-cover.jpg"
			}
			if got := left["x.mp4"] != "" && left["x-cover.jpg"] != ""; got != tc.left {
				t.Errorf("reported %q", left)
			}
			if got := catalogPaths(t, st); !slices.Equal(got, []string{wantAt}) {
				t.Errorf("cataloged at %q, want %q", got, wantAt)
			}
			if got := filesByName(t, root)[wantCover]; got != "cover" {
				t.Errorf("%s = %q in %q", wantCover, got, filesByName(t, root))
			}
		})
	}
	t.Run("folder", func(t *testing.T) {
		st, root := namingLibrary(t)
		importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "x.mp4"), "A", "a")
		req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: filepath.Join(root, "in"), Name: "out"}}}
		batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(root, "out"), filepath.Join(t.TempDir(), "out")); err != nil {
			t.Fatal(err)
		}
		writeAt(t, filepath.Join(root, "in", "x.mp4"), "another file")
		if left := undoPlan(t, st, batch); left["in"] == "" {
			t.Errorf("reported %q, want the folder", left)
		}
		if got := catalogPaths(t, st); !slices.Equal(got, []string{filepath.Join(root, "out", "x.mp4")}) {
			t.Errorf("cataloged at %q", got)
		}
	})
	t.Run("trash", func(t *testing.T) {
		st, root := namingLibrary(t)
		path := filepath.Join(root, "in", "x.mp4")
		importFileOnDisk(t, st, "library-local", path, "A", "a")
		req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanTrash, Paths: []string{path}}
		batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(managedTrashRoot(root)); err != nil {
			t.Fatal(err)
		}
		writeAt(t, path, "another file")
		if left := undoPlan(t, st, batch); left["x.mp4"] == "" {
			t.Errorf("reported %q, want the file", left)
		}
	})
}

// A file whose old name is taken keeps its companions beside it.
func TestUndoKeepsCompanionsWithTheirFile(t *testing.T) {
	for _, kind := range []FilePlanKind{FilePlanRename, FilePlanTrash} {
		t.Run(string(kind), func(t *testing.T) {
			st, root := namingLibrary(t)
			old := filepath.Join(root, "in", "x.mp4")
			importFileOnDisk(t, st, "library-local", old, "A", "a")
			writeAt(t, filepath.Join(root, "in", "x-cover.jpg"), "cover")
			req := FilePlanRequest{LibraryID: "library-local", Kind: kind, Paths: []string{old},
				Renames: []ManagedPathRename{{Path: old, Name: "A.mp4"}}}
			batch, err := applyPlan(st, req, companionSpec(), previewPlan(t, st, req, companionSpec()))
			if err != nil {
				t.Fatal(err)
			}
			writeAt(t, old, "another file")
			want := tree(t, root)
			if left := undoPlan(t, st, batch); left["x.mp4"] == "" || left["x-cover.jpg"] == "" {
				t.Errorf("reported %q, want both files", left)
			}
			if got := tree(t, root); !maps.Equal(got, want) {
				t.Errorf("files = %q, want %q", got, want)
			}
		})
	}
}

// The journal row of a moved file goes with its Media, but undo still names it.
func TestUndoReportsAFileWithNoMedia(t *testing.T) {
	st, root := namingLibrary(t)
	gone := importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "a.mp4"), "A", "a")
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "b.mp4"), "B", "b")
	req := organizeRequest("{title}.{ext}", "")
	batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TrashMedia(context.Background(), gone, everyLibrary); err != nil {
		t.Fatal(err)
	}
	if purged, err := st.PurgeTrashedBefore(context.Background(), time.Now().Add(time.Hour)); err != nil || purged != 1 {
		t.Fatalf("purged %d Media: %v", purged, err)
	}
	if left := undoPlan(t, st, batch); len(left) != 1 || left["a.mp4"] == "" {
		t.Errorf("reported %q, want a.mp4", left)
	}
	if got, want := slices.Sorted(maps.Keys(tree(t, root))), []string{"A.mp4", "in/b.mp4"}; !slices.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
}

// Companions that cannot leave the trash stay there with their folder.
func TestUndoKeepsWhatStaysInTheTrash(t *testing.T) {
	st, root := namingLibrary(t)
	path, cover := filepath.Join(root, "in", "x.mp4"), filepath.Join(root, "in", "x-cover.jpg")
	importFileOnDisk(t, st, "library-local", path, "A", "a")
	writeAt(t, cover, "cover")
	req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanTrash, Paths: []string{path}}
	batch, err := applyPlan(st, req, companionSpec(), previewPlan(t, st, req, companionSpec()))
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, cover, "another cover")
	if left := undoPlan(t, st, batch); len(left) != 1 || left["x-cover.jpg"] == "" {
		t.Errorf("reported %q, want the cover", left)
	}
	if got := filesByName(t, root); got["in/x.mp4"] == "" || got["in/x-cover.jpg"] != "another cover" {
		t.Errorf("files = %q", got)
	}
	kept, err := filepath.Glob(filepath.Join(managedTrashRoot(root), "*", "companions", "*x-cover.jpg"))
	if err != nil || len(kept) != 1 {
		t.Fatalf("in the trash = %q, %v, want the cover", kept, err)
	}
	if raw, err := os.ReadFile(kept[0]); err != nil || string(raw) != "cover" {
		t.Errorf("trashed cover = %q, %v", raw, err)
	}
}

// Nothing is put where a file that could not go back stays, even a second link
// to that file, which the system would take for the same one.
func TestUndoLeavesAPlaceThatStaysTaken(t *testing.T) {
	st, root := namingLibrary(t)
	old, target := filepath.Join(root, "in", "x.mp4"), filepath.Join(root, "A.mp4")
	importFileOnDisk(t, st, "library-local", old, "A", "a")
	writeAt(t, target, "replaced")
	req := organizeRequest("{title}.{ext}", OrganizeCollisionTrashExisting)
	batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
	if err != nil {
		t.Fatal(err)
	}
	trashed, err := filepath.Glob(filepath.Join(managedTrashRoot(root), "*", managedTrashEntryName))
	if err != nil || len(trashed) != 1 {
		t.Fatalf("trash = %q, %v", trashed, err)
	}
	if err := errors.Join(os.Remove(trashed[0]), os.Link(target, trashed[0])); err != nil {
		t.Fatal(err)
	}
	writeAt(t, old, "in the way")
	left := undoPlan(t, st, batch)
	if left["x.mp4"] == "" || left["A.mp4"] == "" {
		t.Errorf("reported %q, want both files", left)
	}
	if _, err := os.Lstat(trashed[0]); err != nil {
		t.Errorf("the trashed file is gone: %v", err)
	}
}

// Each rule that keeps a path inside its Library root, on its own.
func TestLibraryPlacesRefusals(t *testing.T) {
	st, root := namingLibrary(t)
	second := filepath.Join(root, "second")
	away := filepath.Join(root, "away")
	if err := os.Mkdir(second, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{root, second}); err != nil {
		t.Fatal(err)
	}
	addLibrary(t, st, "Other", away)
	if err := os.Remove(away); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	places, err := st.newLibraryPlaces(context.Background(), st.catalogR)
	if err != nil {
		t.Fatal(err)
	}
	owner := func(path string) error { _, err := places.owner("library-local", path); return err }
	_, wrongRoot := places.inRoot("library-local", root, filepath.Join(second, "a.mp4"))
	_, _, moveRoot := places.checkAction("library-local", "library-local",
		FilePlanAction{Op: "move", SourcePath: second, TargetPath: filepath.Join(root, "third"), destRoot: root})
	for _, tc := range []struct {
		name, want string
		err        error
	}{
		{"link leading outside", "outside the library roots", owner(filepath.Join(root, "link", "a.mp4"))},
		{"another Library's missing root", "inside another Library", owner(away)},
		{"below it", "inside another Library", owner(filepath.Join(away, "a.mp4"))},
		{"another root of the Library", "another root of its Library", wrongRoot},
		{"a root itself", "a library root cannot be moved", moveRoot},
	} {
		if tc.err == nil || !strings.Contains(tc.err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", tc.name, tc.err, tc.want)
		}
	}
	if err := owner(filepath.Join(second, "a.mp4")); err != nil {
		t.Errorf("a path in the second root is refused: %v", err)
	}
}

// A root reached through a link is one root, whichever way a path spells it.
func TestUndoFindsFilesUnderALinkedRoot(t *testing.T) {
	st, real := namingLibrary(t)
	root := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, root); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "x.mp4"), "A", "a")
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "y.mp4"), "B", "b")
	writeAt(t, filepath.Join(root, "A.mp4"), "replaced")
	req := organizeRequest("{title}.{ext}", OrganizeCollisionTrashExisting)
	batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.RemoveAll(managedTrashRoot(real)), os.Remove(filepath.Join(real, "A.mp4"))); err != nil {
		t.Fatal(err)
	}
	if left := undoPlan(t, st, batch); len(left) != 2 || left["A.mp4"] == "" || left["x.mp4"] == "" {
		t.Errorf("reported %q, want the two files that are gone", left)
	}
	if got, want := slices.Sorted(maps.Keys(tree(t, real))), []string{"in/y.mp4"}; !slices.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
}
