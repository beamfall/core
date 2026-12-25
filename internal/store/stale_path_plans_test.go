package store

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeStaleTestFile(t *testing.T, st *Store, path, title string) ImportMediaFile {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(title), 0o600); err != nil {
		t.Fatal(err)
	}
	imp := versionImport("library-local", path, title)
	imp.ContentFingerprint = HashMediaFilePath(path + "#" + title)
	if _, _, err := st.ImportMediaFile(t.Context(), imp); err != nil {
		t.Fatal(err)
	}
	return imp
}

// staleTestFile lists a file at path that something else has deleted since.
func staleTestFile(t *testing.T, st *Store, path, title string) ImportMediaFile {
	t.Helper()
	imp := writeStaleTestFile(t, st, path, title)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	return imp
}

func applyStaleTestPlan(t *testing.T, st *Store, req FilePlanRequest, filter LibraryFilter) BulkOpBatch {
	t.Helper()
	req.LibraryID = "library-local"
	plan, err := st.FilePlanPreview(t.Context(), req, nil, filter)
	if err != nil {
		t.Fatal(err)
	}
	req.ExpectedPlanHash = plan.PlanHash
	batch, _, err := st.FilePlanApply(t.Context(), req, nil, filter, time.Now().UTC())
	if err != nil {
		t.Fatalf("FilePlanApply(%+v): %v", plan.Actions, err)
	}
	return batch
}

// TestPlanAndUndoOntoExternallyDeletedPath covers plan apply and undo, both of
// which move files past the managed operations.
func TestPlanAndUndoOntoExternallyDeletedPath(t *testing.T) {
	for _, kind := range []string{"file", "folder"} {
		t.Run("move "+kind, func(t *testing.T) {
			st, root, filter := setupManagedStalePathTest(t)
			source, target := filepath.Join(root, "in", "set", "a.mkv"), filepath.Join(root, "out", "set", "a.mkv")
			moving := writeStaleTestFile(t, st, source, "Moving")
			extraPath := filepath.Join(filepath.Dir(target), "b.mkv")
			atTarget, extra := staleTestFile(t, st, target, "Target"), staleTestFile(t, st, extraPath, "Extra")
			req := FilePlanRequest{Kind: FilePlanMove, Paths: []string{source}, DestinationFolder: filepath.Dir(target)}
			if kind == "folder" {
				if err := os.Remove(filepath.Dir(target)); err != nil {
					t.Fatal(err)
				}
				req.Paths, req.DestinationFolder = []string{filepath.Dir(source)}, filepath.Join(root, "out")
			}
			batch := applyStaleTestPlan(t, st, req, filter)
			assertMediaFileState(t, st, moving.ContentFingerprint, target, false)
			assertMediaFileState(t, st, atTarget.ContentFingerprint, target, true)
			assertMediaFileState(t, st, extra.ContentFingerprint, extraPath, kind == "folder")

			atSource := staleTestFile(t, st, source, "Source")
			if kind == "folder" {
				if err := os.Remove(filepath.Dir(source)); err != nil {
					t.Fatal(err)
				}
			}
			undone, err := st.UndoBatch(t.Context(), batch.ID, filter, time.Now().UTC())
			if err != nil {
				t.Fatalf("UndoBatch: %v", err)
			}
			if len(undone.NotRestored) != 0 {
				t.Errorf("not restored: %+v", undone.NotRestored)
			}
			if _, err := os.Stat(source); err != nil {
				t.Error(err)
			}
			assertMediaFileState(t, st, moving.ContentFingerprint, source, false)
			assertMediaFileState(t, st, atSource.ContentFingerprint, source, true)
		})
		t.Run("trash "+kind, func(t *testing.T) {
			st, root, filter := setupManagedStalePathTest(t)
			path := filepath.Join(root, "set", "a.mkv")
			trashed := writeStaleTestFile(t, st, path, "Trashed")
			req := FilePlanRequest{Kind: FilePlanTrash, Paths: []string{path}}
			if kind == "folder" {
				req.Paths = []string{filepath.Dir(path)}
			}
			batch := applyStaleTestPlan(t, st, req, filter)
			assertMediaFileState(t, st, trashed.ContentFingerprint, path, true)
			replacement := staleTestFile(t, st, path, "Replacement")
			if kind == "folder" {
				if err := os.Remove(filepath.Dir(path)); err != nil {
					t.Fatal(err)
				}
			}
			undone, err := st.UndoBatch(t.Context(), batch.ID, filter, time.Now().UTC())
			if err != nil {
				t.Fatalf("UndoBatch: %v", err)
			}
			if len(undone.NotRestored) != 0 {
				t.Errorf("not restored: %+v", undone.NotRestored)
			}
			assertMediaFileState(t, st, trashed.ContentFingerprint, path, false)
			assertMediaFileState(t, st, replacement.ContentFingerprint, path, true)
		})
	}
}

// TestUndoOfFileMovedBackByHand: the bytes at the old path tell whether the
// other file listed there is gone or is the one on disk.
func TestUndoOfFileMovedBackByHand(t *testing.T) {
	for _, own := range []bool{false, true} {
		t.Run(fmt.Sprintf("listed file is there %v", own), func(t *testing.T) {
			st, root, filter := setupManagedStalePathTest(t)
			source, target := filepath.Join(root, "in", "a.mkv"), filepath.Join(root, "out", "a.mkv")
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				t.Fatal(err)
			}
			list := func(title, body string, fingerprint func(string) (string, error)) string {
				t.Helper()
				sample := filepath.Join(t.TempDir(), "a.mkv")
				if err := os.WriteFile(sample, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
				imp := versionImport("library-local", source, title)
				var err error
				if imp.ContentFingerprint, err = fingerprint(sample); err != nil {
					t.Fatal(err)
				}
				if _, _, err := st.ImportMediaFile(t.Context(), imp); err != nil {
					t.Fatal(err)
				}
				return imp.ContentFingerprint
			}
			if err := os.MkdirAll(filepath.Dir(source), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(source, []byte("moved"), 0o600); err != nil {
				t.Fatal(err)
			}
			sampled := func(path string) (string, error) {
				return SampleMediaFileContentChecked(t.Context(), path, nil)
			}
			moved := list("Moved", "moved", sampled)
			batch := applyStaleTestPlan(t, st, FilePlanRequest{Kind: FilePlanMove, Paths: []string{source}, DestinationFolder: filepath.Dir(target)}, filter)
			assertMediaFileState(t, st, moved, target, false)

			body := "gone"
			if own {
				body = "moved"
			}
			there := list("There", body, HashMediaFileContent)
			if err := os.Rename(target, source); err != nil {
				t.Fatal(err)
			}
			undone, err := st.UndoBatch(t.Context(), batch.ID, filter, time.Now().UTC())
			if err != nil {
				t.Fatalf("UndoBatch: %v", err)
			}
			if own {
				if len(undone.NotRestored) != 1 || undone.NotRestored[0] != (UndoProblem{Path: source, Reason: undoUnlistedReason}) {
					t.Errorf("not restored: %+v", undone.NotRestored)
				}
				assertMediaFileState(t, st, moved, target, false)
				assertMediaFileState(t, st, there, source, false)
				return
			}
			if len(undone.NotRestored) != 0 {
				t.Errorf("not restored: %+v", undone.NotRestored)
			}
			assertMediaFileState(t, st, moved, source, false)
			assertMediaFileState(t, st, there, source, true)
		})
	}
}

// TestFileOnAwayDriveIsNotExternallyDeleted: a file that no path leads to while
// its drive is unplugged stays listed, and the operation that wanted its path
// leaves the disk as it was.
func TestFileOnAwayDriveIsNotExternallyDeleted(t *testing.T) {
	setup := func(t *testing.T) (st *Store, root, disk string, filter LibraryFilter) {
		st, root, filter = setupManagedStalePathTest(t)
		return st, root, filepath.Join(root, "disk"), filter
	}
	unplug := func(t *testing.T, st *Store, disk string) {
		t.Helper()
		if _, err := st.UpdateLibraryScanMounts(t.Context(), "library-local", func(mounts map[string]ScanMount) {
			mounts[disk] = ScanMount{Filesystem: "ef53:0a", Devices: []int64{1}}
		}); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(t *testing.T, err error, disk string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "drive is not available: "+disk) {
			t.Fatalf("err = %v; want a refusal", err)
		}
	}

	for _, listed := range []bool{true, false} {
		t.Run(fmt.Sprintf("restore, another file listed there %v", listed), func(t *testing.T) {
			st, _, disk, filter := setup(t)
			path := filepath.Join(disk, "sub", "a.mkv")
			trashed := writeStaleTestFile(t, st, path, "Trashed")
			entry, err := st.DeleteManagedPath(t.Context(), "library-local", path, filter, time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			var away ImportMediaFile
			if listed {
				away = staleTestFile(t, st, path, "Away")
			}
			if err := os.Remove(filepath.Dir(path)); err != nil {
				t.Fatal(err)
			}
			unplug(t, st, disk)

			_, err = st.RestoreManagedPath(t.Context(), "library-local", entry.TrashID, filter, time.Now().UTC())
			if left, readErr := os.ReadDir(disk); readErr != nil || len(left) != 0 {
				t.Errorf("the empty mount point holds %v, %v", left, readErr)
			}
			refused(t, err, disk)
			if listed {
				assertMediaFileState(t, st, away.ContentFingerprint, path, false)
			}
			assertMediaFileState(t, st, trashed.ContentFingerprint, path, true)
			if _, err := os.Stat(entry.TrashPath); err != nil {
				t.Errorf("the file left the trash: %v", err)
			}
		})
	}

	for name, move := range map[string]func(*Store, string, string, LibraryFilter) error{
		"rename": func(st *Store, source, disk string, filter LibraryFilter) error {
			_, err := st.RenameManagedPath(t.Context(), "library-local", source, filepath.Base(disk), filter)
			return err
		},
		"plan": func(st *Store, source, disk string, filter LibraryFilter) error {
			req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanMove, Paths: []string{source}, DestinationFolder: filepath.Dir(disk)}
			plan, err := st.FilePlanPreview(t.Context(), req, nil, filter)
			if err != nil {
				return err
			}
			req.ExpectedPlanHash = plan.PlanHash
			_, _, err = st.FilePlanApply(t.Context(), req, nil, filter, time.Now().UTC())
			return err
		},
	} {
		t.Run(name+" onto the mount point", func(t *testing.T) {
			st, root, disk, filter := setup(t)
			away := staleTestFile(t, st, filepath.Join(disk, "a.mkv"), "Away")
			if err := os.Remove(disk); err != nil {
				t.Fatal(err)
			}
			unplug(t, st, disk)
			source := filepath.Join(root, "new")
			if name == "plan" {
				source = filepath.Join(root, "in", "disk")
			}
			moving := writeStaleTestFile(t, st, filepath.Join(source, "a.mkv"), "Moving")

			refused(t, move(st, source, disk, filter), disk)
			assertMediaFileState(t, st, away.ContentFingerprint, filepath.Join(disk, "a.mkv"), false)
			assertMediaFileState(t, st, moving.ContentFingerprint, filepath.Join(source, "a.mkv"), false)
			if _, err := os.Stat(filepath.Join(source, "a.mkv")); err != nil {
				t.Errorf("the move was not undone: %v", err)
			}
		})
	}
}

func TestScanMountHasDriveOf(t *testing.T) {
	const point, path = "/dev", "/dev/a.mkv"
	info, err := os.Stat(point)
	if err != nil {
		t.Skip(err)
	}
	device, mount, err := mountProbeLocation(point, info)
	if err != nil || mount != point {
		t.Skip("/dev is not a mount point here")
	}
	filesystem, err := FilesystemID(point)
	if err != nil || strings.Contains(filesystem, ":") {
		t.Skipf("filesystem %q, %v", filesystem, err)
	}
	number, err := strconv.ParseInt(strings.TrimPrefix(device, "device:"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	held := ScanMount{Filesystem: "ef53:0a", Held: binary.BigEndian.AppendUint64(nil, ScanMountKey(path))}
	other := ScanMount{Filesystem: "ef53:0a", Held: binary.BigEndian.AppendUint64(nil, ScanMountKey("/dev/b.mkv"))}
	for name, tc := range map[string]struct {
		mount ScanMount
		want  bool
	}{
		"the drive":                      {ScanMount{Filesystem: filesystem, Devices: []int64{number}}, true},
		"files on a drive never seen":    {ScanMount{Devices: []int64{number}}, false},
		"another filesystem":             {ScanMount{Filesystem: "ef53:0a", Devices: []int64{number}}, false},
		"another drive of the same type": {ScanMount{Filesystem: filesystem, Devices: []int64{number + 1}}, false},
		"held by the other drive":        {ScanMount{Filesystem: filesystem, Devices: []int64{number}, Others: []ScanMount{held}}, false},
		"the other drive holds another":  {ScanMount{Filesystem: filesystem, Devices: []int64{number}, Others: []ScanMount{other}}, true},
	} {
		if got := tc.mount.hasDriveOf(point, path); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
