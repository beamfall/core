package scan

import (
	"context"
	"maps"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// newManagedFixture is a drive fixture whose Library allows file operations.
func newManagedFixture(t *testing.T) *driveFixture {
	t.Helper()
	f := newDriveFixture(t)
	if err := f.st.SetLibraryRoots(t.Context(), f.req.LibraryID, []string{f.root}); err != nil {
		t.Fatal(err)
	}
	f.st.AllowEmbeddedTagWritesForTest() // Scans must still cope with files an earlier build tagged.
	return f
}

// move moves a file as an operator does. Moves refuse a recorded drive that is
// not mounted, and the fixture's drives never are, so it hides their records.
func (f *driveFixture) move(name, folder string) {
	f.t.Helper()
	var recorded map[string]store.ScanMount
	update := func(change func(mounts map[string]store.ScanMount)) {
		f.t.Helper()
		if _, err := f.st.UpdateLibraryScanMounts(f.t.Context(), f.req.LibraryID, change); err != nil {
			f.t.Fatal(err)
		}
	}
	update(func(mounts map[string]store.ScanMount) { recorded = maps.Clone(mounts); clear(mounts) })
	defer update(func(mounts map[string]store.ScanMount) { maps.Copy(mounts, recorded) })
	if _, err := f.st.MoveManagedPath(f.t.Context(), f.req.LibraryID, f.path(name), f.path(folder), store.LibraryFilter{AllLibraries: true}); err != nil {
		f.t.Fatalf("move %s to %s: %v", name, folder, err)
	}
}

// TestMoveOntoDriveThatIsReplaced: a file moved onto a drive is that drive's,
// even when another drive takes its place before a scan has seen the file there.
func TestMoveOntoDriveThatIsReplaced(t *testing.T) {
	f := newManagedFixture(t)
	f.mount("nas", fakeDrive{device: 7001, filesystem: drive})
	f.write("Harbor.mkv", "Lantern.mkv", "nas/Quarry.mkv")
	f.scan()

	f.move("Harbor.mkv", "nas")
	f.unmount("nas")
	f.mount("nas", fakeDrive{device: 7002, filesystem: otherDrive})
	f.write("nas/Tide.mkv")
	f.scan() // keeps every file of the drive it misses, and writes down which those are
	f.scan()
	f.wantPresent("Lantern.mkv", "nas/Harbor.mkv", "nas/Quarry.mkv", "nas/Tide.mkv")
}

// scanDuring runs a scan that calls change once, when it probes the file named
// at.
func (f *driveFixture) scanDuring(at string, change func()) {
	f.t.Helper()
	time.Sleep(5 * time.Millisecond)
	changed := false
	prober := proberFunc(func(path string) {
		if path == f.path(at) && !changed {
			changed = true
			change()
		}
	})
	if _, err := Scan(context.Background(), f.st, prober, nil, nil, nil, f.identifier, f.req); err != nil {
		f.t.Fatalf("Scan: %v", err)
	}
	if !changed {
		f.t.Fatalf("the scan did not probe %s", at)
	}
}

// TestMoveBehindRunningScan: a file moved to a folder that a running scan has
// passed is not missing, though the scan meets it at neither path.
func TestMoveBehindRunningScan(t *testing.T) {
	f := newManagedFixture(t)
	f.write("a/Harbor.mkv", "z/Lantern.mkv")
	f.scan()
	f.write("m/Quarry.mkv")
	f.scanDuring("m/Quarry.mkv", func() { f.move("z/Lantern.mkv", "a") })
	f.wantPresent("a/Harbor.mkv", "a/Lantern.mkv", "m/Quarry.mkv")
}

// TestRestoreBehindRunningScan is the same for a file put back from the trash.
func TestRestoreBehindRunningScan(t *testing.T) {
	f := newManagedFixture(t)
	f.write("a/Harbor.mkv", "a/Lantern.mkv")
	f.scan()
	all := store.LibraryFilter{AllLibraries: true}
	trashed, err := f.st.DeleteManagedPath(t.Context(), f.req.LibraryID, f.path("a/Lantern.mkv"), all, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	f.write("m/Quarry.mkv")
	f.scanDuring("m/Quarry.mkv", func() {
		restored, err := f.st.RestoreManagedPath(t.Context(), f.req.LibraryID, trashed.TrashID, all, time.Now())
		if err != nil || filepath.Base(restored.Path) != "Lantern.mkv" {
			t.Fatalf("restore = %+v, %v", restored, err)
		}
	})
	f.wantPresent("a/Harbor.mkv", "a/Lantern.mkv", "m/Quarry.mkv")
}
