package scan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// fakeDrive is a filesystem mounted on a folder as far as the scan can tell.
type fakeDrive struct {
	device     int64
	filesystem string
}

// Filesystems a scan can tell from any other, and by type alone.
const (
	drive      = "ef53:0a"
	otherDrive = "ef53:0b"
	share      = "6969"
)

// driveFixture is a Library whose folders can be mounted, unmounted and
// renumbered without privileges, through folderDevice and folderFilesystem.
type driveFixture struct {
	t       *testing.T
	st      *store.Store
	dataDir string
	req     Request
	root    string
	away    string
	drives  map[string]fakeDrive
}

func newDriveFixture(t *testing.T) *driveFixture {
	t.Helper()
	f := &driveFixture{t: t, dataDir: t.TempDir(), root: t.TempDir(), away: t.TempDir(), drives: map[string]fakeDrive{}}
	f.st = storetest.OpenAt(t, f.dataDir)
	f.req = Request{LibraryID: "library-local", Root: f.root}
	realDevice, realFilesystem := folderDevice, folderFilesystem
	if device, err := realDevice(f.root); err != nil || device == 0 {
		t.Skipf("platform records no device numbers: %v", err)
	}
	on := func(dir string) (fakeDrive, bool) {
		for {
			if d, ok := f.drives[dir]; ok {
				return d, true
			}
			if dir == filepath.Dir(dir) {
				return fakeDrive{}, false
			}
			dir = filepath.Dir(dir)
		}
	}
	folderDevice = func(dir string) (int64, error) {
		device, err := realDevice(dir)
		if d, ok := on(dir); ok && err == nil {
			device = d.device
		}
		return device, err
	}
	folderFilesystem = func(dir string) (string, error) {
		if d, ok := on(dir); ok {
			return d.filesystem, nil
		}
		return realFilesystem(dir)
	}
	t.Cleanup(func() { folderDevice, folderFilesystem = realDevice, realFilesystem })
	return f
}

func (f *driveFixture) path(name string) string {
	return filepath.Join(f.root, filepath.FromSlash(name))
}

func (f *driveFixture) mount(name string, d fakeDrive) {
	f.t.Helper()
	if err := os.MkdirAll(f.path(name), 0o755); err != nil {
		f.t.Fatal(err)
	}
	f.drives[f.path(name)] = d
}

// unmount takes the drive's content away and leaves its empty mount folder.
func (f *driveFixture) unmount(name string) {
	f.t.Helper()
	if err := os.Rename(f.path(name), filepath.Join(f.away, name)); err != nil {
		f.t.Fatal(err)
	}
	delete(f.drives, f.path(name))
	if err := os.Mkdir(f.path(name), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

// remount brings the drive's content back.
func (f *driveFixture) remount(name string, d fakeDrive) {
	f.t.Helper()
	f.remove(name)
	if err := os.Rename(filepath.Join(f.away, name), f.path(name)); err != nil {
		f.t.Fatal(err)
	}
	f.drives[f.path(name)] = d
}

func (f *driveFixture) write(names ...string) {
	f.t.Helper()
	for _, name := range names {
		writeScanFile(f.t, f.root, name, []byte("bytes of "+name))
	}
}

func (f *driveFixture) writeText(name, text string) {
	f.t.Helper()
	if err := os.WriteFile(f.path(name), []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *driveFixture) remove(names ...string) {
	f.t.Helper()
	for _, name := range names {
		if err := os.RemoveAll(f.path(name)); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *driveFixture) scan() Result {
	f.t.Helper()
	time.Sleep(5 * time.Millisecond) // the missing pass compares last_seen in milliseconds
	res, err := Scan(context.Background(), f.st, nil, nil, nil, nil, nil, f.req)
	if err != nil {
		f.t.Fatalf("Scan: %v", err)
	}
	return res
}

// scanUntil starts a scan that stops with stop once it has checked the file
// named last, and returns its checkpoint and start time.
func (f *driveFixture) scanUntil(last string, stop error) (jobCheckpoint, time.Time) {
	f.t.Helper()
	time.Sleep(5 * time.Millisecond)
	started := time.Now().UTC()
	var saved []byte
	_, err := scanFromCheckpoint(context.Background(), f.st, nil, nil, nil, nil, nil, nil, nil, nil, nil, f.req, jobCheckpoint{Version: 1, Stage: "scanning"}, started, func(checkpoint jobCheckpoint, _ store.JobProgress) error {
		if checkpoint.LastPath != f.path(last) {
			return nil
		}
		if err := checkpoint.flushSeen(); err != nil {
			return err
		}
		var err error
		if saved, err = marshalScanCheckpoint(checkpoint); err != nil {
			return err
		}
		return stop
	})
	if !errors.Is(err, stop) {
		f.t.Fatalf("interrupted scan error = %v, want %v", err, stop)
	}
	checkpoint, err := checkpointFromJob(saved)
	if err != nil {
		f.t.Fatal(err)
	}
	return checkpoint, started
}

func (f *driveFixture) resume(checkpoint jobCheckpoint, started time.Time) {
	f.t.Helper()
	if _, err := scanFromCheckpoint(context.Background(), f.st, nil, nil, nil, nil, nil, nil, nil, nil, nil, f.req, checkpoint, started, nil); err != nil {
		f.t.Fatalf("resume: %v", err)
	}
}

func (f *driveFixture) present() []string {
	f.t.Helper()
	var names []string
	if err := f.st.ForEachMediaFileForLibrary(context.Background(), f.req.LibraryID, func(file store.MediaFile) error {
		rel, err := filepath.Rel(f.root, file.Path)
		names = append(names, filepath.ToSlash(rel))
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	slices.Sort(names)
	return names
}

func (f *driveFixture) wantPresent(want ...string) {
	f.t.Helper()
	slices.Sort(want)
	if got := f.present(); !slices.Equal(got, want) {
		f.t.Fatalf("present = %q, want %q", got, want)
	}
}

func (f *driveFixture) wantMounts(want map[string]string) {
	f.t.Helper()
	recorded, err := f.st.LibraryScanMounts(context.Background(), f.req.LibraryID)
	if err != nil {
		f.t.Fatal(err)
	}
	got := map[string]string{}
	for mount, filesystem := range recorded.Mounts {
		if rel, err := filepath.Rel(f.root, mount); err == nil && filepath.IsLocal(rel) {
			got[filepath.ToSlash(rel)] = filesystem
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		f.t.Fatalf("recorded mounts = %v, want %v", got, want)
	}
}

// recordAs gives the live files under prefix another recorded device number.
func (f *driveFixture) recordAs(prefix string, device int64) {
	f.t.Helper()
	for _, name := range f.present() {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		stored, err := f.st.MediaFileFingerprintInLibrary(context.Background(), f.req.LibraryID, f.path(name))
		if err != nil {
			f.t.Fatal(err)
		}
		stored.Identity.Device = device
		if err := f.st.RecordMediaFileIdentity(context.Background(), f.req.LibraryID, f.path(name), stored.ContentFingerprint, stored.Identity); err != nil {
			f.t.Fatal(err)
		}
	}
}

func numbered(prefix string, n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("%s%02d.mp4", prefix, i)
	}
	return names
}

// onceVisited runs each hook the first time the walk visits an entry of that
// name.
func onceVisited(t *testing.T, hooks map[string]func()) {
	t.Helper()
	previous := walkEntryVisited
	t.Cleanup(func() { walkEntryVisited = previous })
	walkEntryVisited = func(path string) {
		if hook, ok := hooks[filepath.Base(path)]; ok {
			delete(hooks, filepath.Base(path))
			hook()
		}
	}
}

func TestScanKeepsFilesOfAbsentDrive(t *testing.T) {
	const device = 901
	for name, tc := range map[string]struct {
		filesystem string
		unmount    func(*driveFixture)
		extra      []string
	}{
		"mount folder left empty": {drive, func(*driveFixture) {}, nil},
		"mount folder removed":    {drive, func(f *driveFixture) { f.remove("nas") }, nil},
		"mount folder is a dangling symlink": {drive, func(f *driveFixture) {
			f.remove("nas")
			if err := os.Symlink(filepath.Join(f.root, "no-such-volume"), f.path("nas")); err != nil {
				f.t.Skipf("symlink: %v", err)
			}
		}, nil},
		"visible file in the bare mount folder": {share, func(f *driveFixture) { f.write("nas/README.txt") }, nil},
		"media written to the bare mount folder": {share, func(f *driveFixture) {
			f.write("nas/stray.mp4", "nas/show/new.mp4")
		}, []string{"nas/stray.mp4", "nas/show/new.mp4"}},
		// CORE-5048 case 1: the freed number goes to the next drive mounted.
		"a sibling drive has its device number": {drive, func(f *driveFixture) {
			f.mount("usb", fakeDrive{device, otherDrive})
			f.write("usb/new.mp4")
		}, []string{"usb/new.mp4"}},
		// A container still mounts the host's bare folder, which is on
		// another filesystem and can hold anything.
		"a container mounts the host's bare folder": {drive, func(f *driveFixture) {
			f.mount("nas", fakeDrive{902, otherDrive})
			f.write("nas/stray.mp4")
		}, []string{"nas/stray.mp4"}},
		"a container mounts an empty folder of the same type": {share, func(f *driveFixture) {
			f.mount("nas", fakeDrive{902, share})
			f.writeText("nas/.hidden", "")
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDriveFixture(t)
			files := []string{"local/a.mp4", "local/b.mp4", "local/c.mp4", "local/d.mp4", "nas/movie.mp4", "nas/show/e1.mp4"}
			// The bare folder looks like the share by type.
			rootFilesystem := folderFilesystem
			folderFilesystem = func(dir string) (string, error) {
				if _, ok := f.drives[f.path("nas")]; !ok && tc.filesystem == share && pathAtOrUnder(f.path("nas"), dir) {
					return share, nil
				}
				return rootFilesystem(dir)
			}
			f.mount("nas", fakeDrive{device, tc.filesystem})
			f.write(files...)
			f.scan()
			f.unmount("nas")
			tc.unmount(f)
			// The protection has to outlast every scan until the drive returns,
			// and hold up nothing else.
			f.scan()
			f.remove("local/a.mp4")
			for range 2 {
				f.scan()
				f.wantPresent(append(slices.Clone(files[1:]), tc.extra...)...)
			}
			f.remount("nas", fakeDrive{903, tc.filesystem})
			f.remove("nas/movie.mp4")
			f.scan()
			if got := f.present(); slices.Contains(got, "nas/movie.mp4") || !slices.Contains(got, "nas/show/e1.mp4") {
				t.Fatalf("after the drive returned without nas/movie.mp4, present = %q", got)
			}
		})
	}
}

// CORE-5048 case 2.
func TestScanKeepsFilesOfDriveLostDuringScan(t *testing.T) {
	files := []string{"a/1.mp4", "a/2.mp4", "nas/1/1.mp4", "nas/2/2.mp4", "nas/3/3.mp4", "nas/4/4.mp4", "z.mp4"}
	setup := func(t *testing.T) *driveFixture {
		f := newDriveFixture(t)
		f.mount("nas", fakeDrive{901, drive})
		f.write(files...)
		f.scan()
		return f
	}
	leave := func(f *driveFixture) func() { return func() { f.unmount("nas") } }
	back := func(f *driveFixture) func() { return func() { f.remount("nas", fakeDrive{901, drive}) } }
	t.Run("inside the drive", func(t *testing.T) {
		f := setup(t)
		onceVisited(t, map[string]func(){"2": leave(f)})
		f.scan()
		f.wantPresent(files...)
	})
	t.Run("inside the drive and back before the end", func(t *testing.T) {
		f := setup(t)
		onceVisited(t, map[string]func(){"2": leave(f), "z.mp4": back(f)})
		f.scan()
		f.wantPresent(files...)
	})
	t.Run("before the drive and back before the end", func(t *testing.T) {
		f := setup(t)
		onceVisited(t, map[string]func(){"2.mp4": leave(f), "z.mp4": back(f)})
		f.scan()
		f.wantPresent(files...)
	})
	t.Run("between a yield and its resume", func(t *testing.T) {
		f := setup(t)
		checkpoint, started := f.scanUntil("nas/1/1.mp4", jobs.ErrYielded)
		f.unmount("nas")
		f.resume(checkpoint, started)
		f.wantPresent(files...)
	})
}

// CORE-5048 case 3: nothing a stopped scan did or lost decides a later one.
func TestScanMarksDeletionsAfterInterruptedScan(t *testing.T) {
	setup := func(t *testing.T) *driveFixture {
		f := newDriveFixture(t)
		f.mount("nas", fakeDrive{901, drive})
		f.write("local/a.mp4", "local/b.mp4", "local/gone.mp4", "nas/1.mp4", "nas/2.mp4", "nas/gone.mp4")
		f.scan()
		f.drives[f.path("nas")] = fakeDrive{902, drive}
		f.recordAs("local/", 77)
		f.remove("local/gone.mp4", "nas/gone.mp4")
		return f
	}
	want := []string{"local/a.mp4", "local/b.mp4", "nas/1.mp4", "nas/2.mp4"}
	t.Run("abandoned", func(t *testing.T) {
		f := setup(t)
		f.scanUntil("nas/1.mp4", context.Canceled)
		f.scan()
		f.wantPresent(want...)
	})
	t.Run("resumed", func(t *testing.T) {
		f := setup(t)
		f.resume(f.scanUntil("nas/1.mp4", jobs.ErrYielded))
		f.wantPresent(want...)
	})
	t.Run("checkpoint of an older version", func(t *testing.T) {
		f := setup(t)
		_, started := f.scanUntil("nas/1.mp4", jobs.ErrYielded)
		checkpoint, err := checkpointFromJob(fmt.Appendf(nil, `{"version":1,"stage":"scanning","last_path":%q,"files_seen":3,"moved_devices":{"901":{"files":1,"to":902}}}`, f.path("nas/1.mp4")))
		if err != nil {
			t.Fatal(err)
		}
		f.resume(checkpoint, started)
		f.wantPresent(want...)
	})
}

// CORE-5048 case 4, and case 5 by the numbers the rows were left with.
func TestScanMarksDeletionsOnMountedDrive(t *testing.T) {
	for name, tc := range map[string]struct {
		filesystem, left string
		wantKept         bool
	}{
		"content left":                             {share, "nas/notes.txt", false},
		"an empty folder left":                     {share, "nas/show/", false},
		"nothing left on an identified filesystem": {drive, "", false},
		"nothing left on an unidentified one":      {share, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDriveFixture(t)
			f.mount("nas", fakeDrive{901, tc.filesystem})
			f.write("nas/only.mp4", "local/a.mp4", "local/b.mp4", "local/c.mp4")
			if tc.left != "" {
				if err := os.MkdirAll(f.path(strings.TrimSuffix(tc.left, "/")), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			f.scan()
			f.drives[f.path("nas")] = fakeDrive{902, tc.filesystem}
			f.recordAs("nas/", 77)
			f.remove("nas/only.mp4", "local/a.mp4")
			f.scan()
			want := []string{"local/b.mp4", "local/c.mp4"}
			if tc.wantKept {
				want = append(want, "nas/only.mp4")
			}
			f.wantPresent(want...)
		})
	}
}

// CORE-5048 case 5: a file that never gets a row, or whose row the scan leaves
// alone, still records its drive.
func TestScanRecordsMountOfFilesItDoesNotImport(t *testing.T) {
	f := newDriveFixture(t)
	f.write("local/a.mp4")
	f.scan()
	f.wantMounts(map[string]string{})
	f.mount("nas", fakeDrive{901, drive})
	f.write("nas/refused.mp4")
	f.walkOnly()
	f.wantPresent("local/a.mp4")
	f.wantMounts(map[string]string{"nas": drive})
	// Nor does a file that is still being written get past the walk.
	f.mount("usb", fakeDrive{902, share})
	f.write("usb/growing.mp4")
	if err := os.Chtimes(f.path("usb/growing.mp4"), time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	f.walkOnly()
	f.wantMounts(map[string]string{"nas": drive, "usb": share})
}

// walkOnly runs the walk of a scan that imports nothing.
func (f *driveFixture) walkOnly() {
	f.t.Helper()
	state := scanWalkState{ctx: context.Background(), st: f.st, req: f.req, scanStarted: time.Now()}
	if err := state.loadMounts(); err != nil {
		f.t.Fatal(err)
	}
	if err := walkScanTree(f.root, func(path string, entry os.DirEntry, err error) error {
		_, admitErr := state.admitEntry(path, entry, err)
		return admitErr
	}); err != nil {
		f.t.Fatal(err)
	}
}

// CORE-5048 case 6: a drive that never returns holds up nothing else, and the
// operator can give its files up either way.
func TestScanGivesUpRemovedDrive(t *testing.T) {
	setup := func(t *testing.T) (*driveFixture, []string) {
		f := newDriveFixture(t)
		nas := numbered("nas/", missingRatioGuardMinPresent+10)
		f.mount("nas", fakeDrive{901, drive})
		f.write(nas...)
		f.write("local/a.mp4", "local/b.mp4", "local/c.mp4")
		f.scan()
		f.unmount("nas")
		f.remove("nas", "local/a.mp4")
		f.scan()
		f.wantPresent(append([]string{"local/b.mp4", "local/c.mp4"}, nas...)...)
		return f, nas
	}
	t.Run("by ignoring its folder", func(t *testing.T) {
		f, nas := setup(t)
		f.writeText(".beamfallignore", "/nas/\n")
		if res := f.scan(); res.FilesMissing != len(nas) {
			t.Fatalf("FilesMissing = %d, want %d", res.FilesMissing, len(nas))
		}
		f.wantPresent("local/b.mp4", "local/c.mp4")
		f.wantMounts(map[string]string{})
	})
	t.Run("by trashing its items", func(t *testing.T) {
		f, _ := setup(t)
		media, err := f.st.MediaFilesForLibrary(context.Background(), f.req.LibraryID)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range media {
			if strings.HasPrefix(file.Path, f.path("nas")) {
				if err := f.st.TrashMedia(context.Background(), file.MediaID, store.LibraryFilter{AllLibraries: true}); err != nil {
					t.Fatal(err)
				}
			}
		}
		f.scan()
		f.wantPresent("local/b.mp4", "local/c.mp4")
		f.wantMounts(map[string]string{})
	})
	t.Run("not by a marker in the bare folder", func(t *testing.T) {
		f, nas := setup(t)
		f.write("nas/README.txt")
		f.writeText("nas/.nomedia", "")
		f.scan()
		f.wantPresent(append([]string{"local/b.mp4", "local/c.mp4"}, nas...)...)
	})
}

// A pool or share can stay mounted with part of its files gone.
func TestScanRatioGuardPerMount(t *testing.T) {
	for name, removed := range map[string]int{"most": 11, "all": missingRatioGuardMinPresent} {
		t.Run(name, func(t *testing.T) {
			f := newDriveFixture(t)
			f.mount("pool", fakeDrive{901, share})
			pool, local := numbered("pool/", missingRatioGuardMinPresent), numbered("local/", 30)
			f.write(pool...)
			f.write(local...)
			f.write("pool/notes.txt")
			f.scan()
			f.remove(pool[:removed]...)
			f.remove(local[0])
			f.scan()
			f.wantPresent(append(slices.Clone(pool), local[1:]...)...)
		})
	}
	t.Run("half", func(t *testing.T) {
		f := newDriveFixture(t)
		f.mount("pool", fakeDrive{901, share})
		pool, local := numbered("pool/", missingRatioGuardMinPresent), numbered("local/", 30)
		f.write(pool...)
		f.write(local...)
		f.scan()
		f.remove(pool[:10]...)
		f.scan()
		f.wantPresent(append(slices.Clone(pool[10:]), local...)...)
	})
	t.Run("the root's own drive among healthy mounts", func(t *testing.T) {
		f := newDriveFixture(t)
		f.mount("pool", fakeDrive{901, share})
		pool, local := numbered("pool/", 60), numbered("local/", missingRatioGuardMinPresent)
		f.write(pool...)
		f.write(local...)
		f.scan()
		f.remove(local[:11]...)
		f.scan()
		f.wantPresent(append(slices.Clone(pool), local...)...)
	})
}

func TestScanFollowsReplacedDrive(t *testing.T) {
	files := []string{"local/a.mp4", "local/b.mp4", "nas/1.mp4", "nas/2.mp4", "nas/3.mp4"}
	setup := func(t *testing.T) *driveFixture {
		f := newDriveFixture(t)
		f.mount("nas", fakeDrive{901, drive})
		f.write(files...)
		f.scan()
		return f
	}
	t.Run("another drive with every file", func(t *testing.T) {
		f := setup(t)
		f.drives[f.path("nas")] = fakeDrive{902, otherDrive}
		f.scan()
		f.wantMounts(map[string]string{"nas": otherDrive})
		f.remove("nas/3.mp4")
		f.scan()
		f.wantPresent(files[:4]...)
	})
	t.Run("another drive without some files", func(t *testing.T) {
		f := setup(t)
		f.drives[f.path("nas")] = fakeDrive{902, otherDrive}
		f.remove("nas/3.mp4")
		f.scan()
		f.wantPresent(files...)
		f.wantMounts(map[string]string{"nas": drive})
	})
	t.Run("files moved to the folder itself", func(t *testing.T) {
		f := setup(t)
		delete(f.drives, f.path("nas"))
		f.scan()
		f.wantMounts(map[string]string{})
		f.remove("nas/3.mp4")
		f.scan()
		f.wantPresent(files[:4]...)
	})
	// Every file was seen, then the drive left: the mount must not be taken
	// for a folder with nothing to lose.
	t.Run("a drive that leaves after the walk saw all of it", func(t *testing.T) {
		f := setup(t)
		f.write("z.mp4")
		onceVisited(t, map[string]func(){"z.mp4": func() { f.unmount("nas") }})
		f.scan()
		f.scan()
		f.wantPresent(append([]string{"z.mp4"}, files...)...)
	})
}

// A Library last scanned before mounts were recorded has only the device
// numbers of its rows to go by.
func TestScanKeepsFilesOfDriveAbsentAtUpgrade(t *testing.T) {
	files := []string{"local/a.mp4", "local/b.mp4", "local/c.mp4", "nas/1.mp4", "nas/2.mp4"}
	setup := func(t *testing.T) *driveFixture {
		f := newDriveFixture(t)
		f.write(files...)
		f.scan()
		f.recordAs("nas/", 901)
		storetest.ExecCatalog(t, f.dataDir, `DELETE FROM server_config WHERE key LIKE 'library.scan-mounts.%'`)
		f.unmount("nas")
		return f
	}
	for name, unmount := range map[string]func(*driveFixture){
		"mount folder left":    func(*driveFixture) {},
		"mount folder removed": func(f *driveFixture) { f.remove("nas") },
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			unmount(f)
			f.remove("local/a.mp4")
			for range 3 {
				f.scan()
				f.wantPresent(files[1:]...)
			}
			f.remount("nas", fakeDrive{902, drive})
			f.remove("nas/2.mp4")
			f.scan()
			f.wantPresent(files[1:4]...)
			f.wantMounts(map[string]string{"nas": drive})
		})
	}
	t.Run("given up", func(t *testing.T) {
		f := setup(t)
		f.scan()
		f.writeText(".beamfallignore", "/nas/\n")
		f.scan()
		f.wantPresent(files[:3]...)
	})
}

func TestScanMarksDeletedFilesOnRootDevice(t *testing.T) {
	f := newDriveFixture(t)
	f.write("local/a.mp4", "local/b.mp4", "local/c.mp4", "gone/d.mp4")
	f.scan()
	f.remove("gone", "local/a.mp4")
	if res := f.scan(); res.FilesMissing != 2 {
		t.Fatalf("FilesMissing = %d, want 2", res.FilesMissing)
	}
}

func TestMissingPassSkipReason(t *testing.T) {
	for _, tc := range []struct {
		present, unseen, walked int
		want                    string
	}{
		{0, 0, 0, ""},
		{5, 0, 0, ""},
		{5, 1, 0, "walked no media files"},
		{5, 5, 1, "empty-transition guard"},
		{1, 1, 1, ""},
		{20, 11, 9, "missing-ratio guard"},
		{20, 10, 10, ""},
		{19, 18, 1, ""},
	} {
		got := missingPassSkipReason(tc.present, tc.unseen, tc.walked)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("missingPassSkipReason(%d, %d, %d) = %q, want %q", tc.present, tc.unseen, tc.walked, got, tc.want)
		}
	}
}

// The preview and the scan it previews keep the same files.
func TestPreviewKeepsFilesOfAbsentDrive(t *testing.T) {
	f := newDriveFixture(t)
	f.mount("nas", fakeDrive{901, drive})
	f.write("local/a.mp4", "local/b.mp4", "local/c.mp4", "nas/1.mp4")
	f.scan()
	f.unmount("nas")
	f.remove("local/a.mp4")
	preview, err := PreviewRoots(context.Background(), f.st, f.req.LibraryID, []string{f.root}, 0, ImagesBesideMedia)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Missing != 1 || len(preview.Changes) != 1 || preview.Changes[0].Path != f.path("local/a.mp4") {
		t.Fatalf("preview = %+v, want only local/a.mp4 missing", preview)
	}
	if len(preview.MissingSkipped) != 1 || !strings.HasPrefix(preview.MissingSkipped[0], f.path("nas")+": ") {
		t.Fatalf("MissingSkipped = %q, want the absent drive's folder", preview.MissingSkipped)
	}
	f.wantMounts(map[string]string{"nas": drive})
}
