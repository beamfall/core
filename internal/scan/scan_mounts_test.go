package scan

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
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
// renumbered without privileges, through the readers that the mount rules use.
type driveFixture struct {
	t       *testing.T
	st      *store.Store
	dataDir string
	req     Request
	root    string
	away    string
	drives  map[string]fakeDrive
	// identifier reports the Plugin's media classes, if the test sets one.
	identifier Identifier
}

// proberFunc is called for each file that a scan probes.
type proberFunc func(path string)

func (f proberFunc) Probe(_ context.Context, path string) (ffmpeg.Probe, error) {
	f(path)
	return ffmpeg.Probe{}, nil
}

func newDriveFixture(t *testing.T) *driveFixture {
	t.Helper()
	f := &driveFixture{t: t, dataDir: t.TempDir(), root: t.TempDir(), away: t.TempDir(), drives: map[string]fakeDrive{}}
	f.st = storetest.OpenAt(t, f.dataDir)
	f.req = Request{LibraryID: "library-local", Root: f.root}
	realDevice, realFilesystem, realIdentity := folderDevice, folderFilesystem, walkedIdentity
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
	walkedIdentity = func(path string, info fs.FileInfo) store.FileIdentity {
		identity := realIdentity(path, info)
		if d, ok := on(filepath.Dir(path)); ok {
			identity.Device = d.device
		}
		return identity
	}
	folderFilesystem = func(dir string) (string, error) {
		if d, ok := on(dir); ok {
			return d.filesystem, nil
		}
		return realFilesystem(dir)
	}
	t.Cleanup(func() {
		folderDevice, folderFilesystem, walkedIdentity = realDevice, realFilesystem, realIdentity
	})
	return f
}

func (f *driveFixture) path(name string) string {
	return filepath.Join(f.root, filepath.FromSlash(name))
}

func (f *driveFixture) mount(name string, d fakeDrive) {
	f.t.Helper()
	if err := os.MkdirAll(f.path(name), 0o750); err != nil {
		f.t.Fatal(err)
	}
	f.drives[f.path(name)] = d
}

// unmount takes the drive's content away and leaves its empty mount folder.
func (f *driveFixture) unmount(name string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(f.away, name)), 0o750); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Rename(f.path(name), filepath.Join(f.away, name)); err != nil {
		f.t.Fatal(err)
	}
	delete(f.drives, f.path(name))
	if err := os.Mkdir(f.path(name), 0o750); err != nil {
		f.t.Fatal(err)
	}
}

// remount brings the drive's content back.
func (f *driveFixture) remount(name string, d fakeDrive) {
	f.t.Helper()
	f.remove(name)
	if err := os.MkdirAll(filepath.Dir(f.path(name)), 0o750); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(f.away, name), f.path(name)); err != nil {
		f.t.Fatal(err)
	}
	f.drives[f.path(name)] = d
}

// changeDrive keeps what is at name as out, and puts the content kept as in
// there, or nothing. Without d, that is in the folder itself.
func (f *driveFixture) changeDrive(name, out, in string, d *fakeDrive) {
	f.t.Helper()
	if err := os.Rename(f.path(name), filepath.Join(f.away, out)); err != nil {
		f.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.away, in), 0o750); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(f.away, in), f.path(name)); err != nil {
		f.t.Fatal(err)
	}
	delete(f.drives, f.path(name))
	if d != nil {
		f.drives[f.path(name)] = *d
	}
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
	res, err := Scan(context.Background(), f.st, nil, nil, nil, nil, f.identifier, f.req)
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
	_, err := scanFromCheckpoint(context.Background(), f.st, nil, nil, nil, nil, f.identifier, nil, nil, nil, nil, f.req, jobCheckpoint{Version: 1, Stage: "scanning"}, started, func(checkpoint jobCheckpoint, _ store.JobProgress) error {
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
	if _, err := scanFromCheckpoint(context.Background(), f.st, nil, nil, nil, nil, f.identifier, nil, nil, nil, nil, f.req, checkpoint, started, nil); err != nil {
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

// copies lists the further copies of present files.
func (f *driveFixture) copies() (names []string) {
	f.t.Helper()
	if err := f.st.ForEachMediaFileCopyForLibrary(context.Background(), f.req.LibraryID, func(path string, _ time.Time) error {
		rel, err := filepath.Rel(f.root, path)
		names = append(names, filepath.ToSlash(rel))
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return names
}

func (f *driveFixture) wantPresent(want ...string) {
	f.t.Helper()
	slices.Sort(want)
	if got := f.present(); !slices.Equal(got, want) {
		f.t.Fatalf("present = %q, want %q", got, want)
	}
}

// wantMounts checks the recorded filesystems, the drive last seen at a mount
// point first.
func (f *driveFixture) wantMounts(want map[string]string) {
	f.t.Helper()
	recorded, err := f.st.LibraryScanMounts(context.Background(), f.req.LibraryID)
	if err != nil {
		f.t.Fatal(err)
	}
	got := map[string]string{}
	for mount, record := range recorded {
		if rel, err := filepath.Rel(f.root, mount); err == nil && filepath.IsLocal(rel) {
			var drives []string
			for _, d := range drivesOf(record) {
				drives = append(drives, d.Filesystem)
			}
			got[filepath.ToSlash(rel)] = strings.Join(drives, " ")
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		f.t.Fatalf("recorded mounts = %v, want %v", got, want)
	}
}

// forgetMounts leaves the Library as a version that recorded no mounts did.
func (f *driveFixture) forgetMounts() {
	f.t.Helper()
	storetest.ExecCatalog(f.t, f.dataDir, `DELETE FROM server_config WHERE key LIKE 'library.scan-mounts.%'`)
}

// chmod changes a folder's mode until the test ends.
func (f *driveFixture) chmod(name string, mode os.FileMode) {
	f.t.Helper()
	if os.Geteuid() == 0 {
		f.t.Skip("file modes do not bind root")
	}
	if err := os.Chmod(f.path(name), mode); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = os.Chmod(f.path(name), 0o755) }) // #nosec G302 -- a test folder.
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
		// More of it than the drive held.
		"media written to the bare mount folder": {share, func(f *driveFixture) {
			f.write("nas/stray.mp4", "nas/show/new.mp4", "nas/show/newer.mp4")
		}, []string{"nas/stray.mp4", "nas/show/new.mp4", "nas/show/newer.mp4"}},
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

// A drive that lost half of its files, then went away, is not taken for the
// folder that gets as many new ones.
func TestScanKeepsFilesOfAbsentDriveAfterDeletions(t *testing.T) {
	f := newDriveFixture(t)
	f.mount("nas", fakeDrive{901, drive})
	f.write("nas/1.mp4", "nas/2.mp4", "nas/3.mp4", "nas/4.mp4")
	f.scan()
	f.remove("nas/1.mp4", "nas/2.mp4")
	f.scan()
	f.wantPresent("nas/3.mp4", "nas/4.mp4")
	f.unmount("nas")
	f.write("nas/new 1.mp4", "nas/new 2.mp4")
	for range 3 {
		f.scan()
		f.wantPresent("nas/3.mp4", "nas/4.mp4", "nas/new 1.mp4", "nas/new 2.mp4")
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
	// The resumed walk starts behind the drive's folder.
	t.Run("away until the resume", func(t *testing.T) {
		f := setup(t)
		f.write("y.mp4")
		f.unmount("nas")
		checkpoint, started := f.scanUntil("y.mp4", jobs.ErrYielded)
		f.remount("nas", fakeDrive{901, drive})
		f.resume(checkpoint, started)
		f.wantPresent(append([]string{"y.mp4"}, files...)...)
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
				if err := os.MkdirAll(f.path(strings.TrimSuffix(tc.left, "/")), 0o750); err != nil {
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
	state := scanWalkState{ctx: context.Background(), st: f.st, req: f.req, scanStarted: time.Now(), ignores: newScanIgnores(f.req.Root)}
	if err := state.loadMounts(); err != nil {
		f.t.Fatal(err)
	}
	if err := walkScanTree(f.req.Root, func(path string, entry os.DirEntry, err error) error {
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
	t.Run("by ignoring some of its files", func(t *testing.T) {
		f, nas := setup(t)
		if err := os.Mkdir(f.path("nas"), 0o750); err != nil { // the walk finds the empty folder
			t.Fatal(err)
		}
		f.writeText(".beamfallignore", "/nas/0*\n")
		f.scan()
		f.wantPresent(append([]string{"local/b.mp4", "local/c.mp4"}, nas[10:]...)...)
	})
	// The Library folder itself cannot be ignored.
	t.Run("by ignoring the files gone from a new root drive", func(t *testing.T) {
		f := newDriveFixture(t)
		f.mount(".", fakeDrive{901, drive})
		movies := numbered("", 2*missingRatioGuardMinPresent)
		f.write(movies...)
		f.scan()
		f.mount(".", fakeDrive{902, otherDrive})
		f.remove(movies[:30]...)
		f.scan()
		f.wantPresent(movies...)
		f.writeText(".beamfallignore", "0*\n1*\n2*\n")
		f.scan()
		f.wantPresent(movies[30:]...)
		f.wantMounts(map[string]string{".": otherDrive})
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

// A second path of the same file is dropped, not marked, once it is gone.
func TestScanKeepsCopyOnAbsentDrive(t *testing.T) {
	f := newDriveFixture(t)
	f.mount("nas", fakeDrive{901, drive})
	f.write("local/a.mp4", "local/b.mp4", "nas/1.mp4")
	writeScanFile(t, f.root, "nas/copy of a.mp4", []byte("bytes of local/a.mp4"))
	f.scan()
	want := []string{"nas/copy of a.mp4"}
	if got := f.copies(); !slices.Equal(got, want) {
		t.Fatalf("copies = %q, want %q", got, want)
	}
	f.unmount("nas")
	f.remove("nas") // the walk meets nothing of the drive
	for range 2 {
		f.scan()
		if got := f.copies(); !slices.Equal(got, want) {
			t.Fatalf("copies while the drive is away = %q, want %q", got, want)
		}
	}
	f.remount("nas", fakeDrive{902, drive})
	f.remove("nas/copy of a.mp4")
	f.scan()
	if got := f.copies(); len(got) != 0 {
		t.Fatalf("copies after the drive returned without it = %q, want none", got)
	}
}

// Bytes that turn up elsewhere are a moved file, also while the drive they were
// on is away. When it returns with them, both files are listed.
func TestScanListsMovedFileAgainWhenDriveReturns(t *testing.T) {
	f := newDriveFixture(t)
	f.mount("nas", fakeDrive{901, drive})
	f.write("local/a.mp4", "nas/1.mp4", "nas/2.mp4")
	f.scan()
	f.unmount("nas")
	writeScanFile(t, f.root, "local/moved.mp4", []byte("bytes of nas/1.mp4"))
	for range 2 {
		f.scan()
		f.wantPresent("local/a.mp4", "local/moved.mp4", "nas/2.mp4")
	}
	f.remount("nas", fakeDrive{902, drive})
	f.scan()
	listed := append(f.present(), f.copies()...)
	slices.Sort(listed)
	if want := []string{"local/a.mp4", "local/moved.mp4", "nas/1.mp4", "nas/2.mp4"}; !slices.Equal(listed, want) {
		t.Fatalf("listed after the drive returned = %q, want %q", listed, want)
	}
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
		f.wantPresent(files[:4]...)
		f.wantMounts(map[string]string{"nas": otherDrive})
	})
	t.Run("another drive without most files", func(t *testing.T) {
		f := setup(t)
		f.drives[f.path("nas")] = fakeDrive{902, otherDrive}
		f.remove("nas/2.mp4", "nas/3.mp4")
		for range 2 {
			f.scan()
			f.wantPresent(files...)
			f.wantMounts(map[string]string{"nas": otherDrive + " " + drive})
		}
	})
	// A Library copied to a new disk, a changed container bind, a restored host.
	for name, tc := range map[string]struct {
		replace func(*driveFixture)
		mounts  map[string]string
	}{
		"a new drive holds the whole Library":     {func(f *driveFixture) { f.mount(".", fakeDrive{902, otherDrive}) }, map[string]string{".": otherDrive}},
		"the Library folder is no mount any more": {func(f *driveFixture) { delete(f.drives, f.root) }, map[string]string{}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDriveFixture(t)
			f.mount(".", fakeDrive{901, drive})
			movies := numbered("", 2*missingRatioGuardMinPresent)
			f.write(movies...)
			f.scan()
			tc.replace(f)
			f.remove(movies[0])
			f.scan()
			f.wantPresent(movies[1:]...)
			f.wantMounts(tc.mounts)
			f.remove(movies[1:3]...)
			f.scan()
			f.wantPresent(movies[3:]...)
		})
	}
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

// Drives can take turns at one mount point, also with one device number: that
// belongs to the slot.
func TestScanKeepsFilesOfDrivesTakingTurns(t *testing.T) {
	local := []string{"local/a.mp4", "local/b.mp4"}
	first, second := numbered("nas/old/", 3), []string{"nas/e1.mp4", "nas/e2.mp4"}
	all := slices.Concat(local, first, second)
	setup := func(t *testing.T) *driveFixture {
		f := newDriveFixture(t)
		f.mount("nas", fakeDrive{901, drive})
		f.write(append(slices.Clone(local), first...)...)
		f.scan()
		return f
	}
	const secondThere, firstThere = otherDrive + " " + drive, drive + " " + otherDrive
	for name, device := range map[string]int64{"its own number": 902, "the same number": 901} {
		t.Run("the first returns, "+name, func(t *testing.T) {
			f := setup(t)
			f.changeDrive("nas", "first", "second", &fakeDrive{device, otherDrive})
			f.write(second...)
			f.scan()
			f.wantPresent(slices.Clone(all)...)
			f.changeDrive("nas", "second", "first", &fakeDrive{901, drive})
			preview, err := PreviewRoots(context.Background(), f.st, f.req.LibraryID, []string{f.root}, 0, ImagesBesideMedia)
			if err != nil {
				t.Fatal(err)
			}
			if preview.Missing != 0 || len(preview.MissingSkipped) != 1 {
				t.Fatalf("preview = %+v, want no missing files and nas kept", preview)
			}
			preview, err = PreviewRoots(context.Background(), f.st, f.req.LibraryID, []string{f.path("local")}, 0, ImagesBesideMedia)
			if err != nil {
				t.Fatal(err)
			}
			if len(preview.MissingSkipped) != 0 {
				t.Fatalf("preview of local = %+v, want nas left out", preview)
			}
			for range 2 {
				f.scan()
				f.wantPresent(slices.Clone(all)...)
				f.wantMounts(map[string]string{"nas": firstThere})
			}
			// Deletions count on the drive that is there.
			f.remove(first[0])
			f.scan()
			f.wantPresent(slices.Concat(local, first[1:], second)...)
			f.changeDrive("nas", "first", "second", &fakeDrive{device, otherDrive})
			f.remove(second[0])
			f.scan()
			f.wantPresent(slices.Concat(local, first[1:], second[1:])...)
			f.wantMounts(map[string]string{"nas": secondThere})
		})
		t.Run("the first is given up, "+name, func(t *testing.T) {
			f := setup(t)
			f.changeDrive("nas", "first", "second", &fakeDrive{device, otherDrive})
			f.write(second...)
			f.scan()
			f.scan()
			f.changeDrive("nas", "second", "folder", nil)
			f.scan()
			f.wantPresent(slices.Clone(all)...)
			f.writeText(".beamfallignore", "/nas/old/\n")
			for range 2 {
				f.scan()
				f.wantPresent(slices.Concat(local, second)...)
				f.wantMounts(map[string]string{"nas": otherDrive})
			}
		})
		// What the folder itself has must not count for the drive over it.
		t.Run("the first is back during a scan, "+name, func(t *testing.T) {
			f := setup(t)
			inFolder := numbered("nas/f", 5)
			f.changeDrive("nas", "first", "folder", nil)
			f.write(inFolder...)
			f.scan()
			onceVisited(t, map[string]func(){"a.mp4": func() {
				f.changeDrive("nas", "folder", "first", &fakeDrive{device, drive})
				f.write("nas/new.mp4")
			}})
			f.scan()
			f.wantPresent(slices.Concat(local, first, inFolder, []string{"nas/new.mp4"})...)
			f.changeDrive("nas", "first", "second", &fakeDrive{device, otherDrive})
			f.write(second...)
			f.scan()
			f.scan()
			f.wantPresent(append(slices.Clone(all), "nas/new.mp4")...)
			f.changeDrive("nas", "second", "folder", nil)
			f.scan()
			f.wantPresent(slices.Concat(all, inFolder, []string{"nas/new.mp4"})...)
		})
		t.Run("a file of both leaves the first, "+name, func(t *testing.T) {
			f := setup(t)
			f.changeDrive("nas", "first", "second", &fakeDrive{device, otherDrive})
			f.write(append(slices.Clone(second), first[0])...)
			f.scan()
			f.changeDrive("nas", "second", "first", &fakeDrive{901, drive})
			f.scan()
			f.remove(first[0])
			for range 2 {
				f.scan()
				f.wantPresent(slices.Clone(all)...)
				f.wantMounts(map[string]string{"nas": firstThere})
			}
			f.changeDrive("nas", "first", "second", &fakeDrive{device, otherDrive})
			f.remove(first[0])
			f.scan()
			f.wantPresent(slices.Concat(local, first[1:], second)...)
		})
	}
	// Counted for a drive that a scan has finished with, the folder's own files
	// would pass for the drive's once the folder shows again.
	inFolder := numbered("nas/f", 5)
	for name, scan := range map[string]func(t *testing.T, f *driveFixture){
		"scanned once": func(_ *testing.T, f *driveFixture) {
			f.changeDrive("nas", "folder", "second", &fakeDrive{902, otherDrive})
			f.write(second...)
			f.scan()
			f.changeDrive("nas", "second", "first", &fakeDrive{901, drive})
			f.scan()
		},
		"back for a stopped scan": func(_ *testing.T, f *driveFixture) {
			f.changeDrive("nas", "folder", "first", &fakeDrive{903, drive})
			for range 2 {
				f.scanUntil(first[0], jobs.ErrYielded)
			}
			f.changeDrive("nas", "first", "second", &fakeDrive{902, otherDrive})
			f.write(second...)
			f.scan()
		},
		"back for a part of a scan": func(t *testing.T, f *driveFixture) {
			onceVisited(t, map[string]func(){
				"a.mp4": func() {
					f.changeDrive("nas", "folder", "first", &fakeDrive{903, drive})
					f.write("nas/e0.mp4")
				},
				"old": func() {
					f.changeDrive("nas", "first", "second", &fakeDrive{902, otherDrive})
					f.write(second...)
					f.write("nas/old/s.mp4")
				},
			})
			f.scan()
		},
	} {
		t.Run("over a folder with files, "+name, func(t *testing.T) {
			f := setup(t)
			f.changeDrive("nas", "first", "folder", nil)
			f.write(append(slices.Clone(inFolder), first[2])...)
			f.scan()
			scan(t, f)
			last := f.drives[f.path("nas")]
			f.changeDrive("nas", "last", "folder", nil)
			f.scan()
			f.changeDrive("nas", "folder", "last", &last)
			f.scan()
			present := f.present()
			for _, file := range all {
				if !slices.Contains(present, file) {
					t.Fatalf("present = %q, want %s too", present, file)
				}
			}
		})
	}
	t.Run("changed twice during a scan", func(t *testing.T) {
		f := setup(t)
		f.changeDrive("nas", "first", "folder", nil)
		third := []string{"nas/old/t1.mp4", "nas/old/t2.mp4"}
		onceVisited(t, map[string]func(){
			"a.mp4": func() {
				f.changeDrive("nas", "folder", "second", &fakeDrive{902, otherDrive})
				f.write(second...)
				f.write("nas/old/s.mp4")
			},
			"old": func() {
				f.changeDrive("nas", "second", "third", &fakeDrive{903, "ef53:0c"})
				f.write(third...)
			},
		})
		f.scan()
		for range 2 {
			f.wantPresent(slices.Concat(all, third)...)
			f.wantMounts(map[string]string{"nas": "ef53:0c " + secondThere})
			f.scan()
		}
	})
	// The pipeline reads files ahead, and catalogs them after the walk has found
	// their drive gone.
	t.Run("lost while files wait for a slow one", func(t *testing.T) {
		f := setup(t)
		added := numbered("nas/new", 4)
		f.write(append(slices.Clone(added), "a.mp4", "z.mp4")...)
		lost, read := make(chan struct{}), make(chan struct{}, len(added))
		prober := proberFunc(func(path string) {
			switch rel, _ := filepath.Rel(f.root, path); {
			case rel == "a.mp4":
				<-lost
			case slices.Contains(added, filepath.ToSlash(rel)):
				read <- struct{}{}
			}
		})
		onceVisited(t, map[string]func(){
			"old": func() {
				for range added {
					<-read
				}
				f.changeDrive("nas", "first", "folder", nil)
			},
			"z.mp4": func() { close(lost) },
		})
		_, err := scanFromCheckpoint(context.Background(), f.st, prober, nil, nil, nil, nil, nil, nil, fixedGovernor(8), nil, f.req, jobCheckpoint{Version: 1, Stage: "scanning"}, time.Now().UTC(), nil)
		if err != nil {
			t.Fatal(err)
		}
		f.wantPresent(slices.Concat(local, first, added, []string{"a.mp4", "z.mp4"})...)
		f.changeDrive("nas", "folder", "second", &fakeDrive{902, otherDrive})
		f.write(second...)
		for range 2 {
			f.scan()
			f.wantPresent(slices.Concat(all, added, []string{"a.mp4", "z.mp4"})...)
		}
	})
	// A failing share can leave an empty mount of its type, which is not another
	// drive.
	t.Run("the first is given up while a share fails", func(t *testing.T) {
		f := setup(t)
		f.changeDrive("nas", "first", "second", &fakeDrive{905, share})
		f.write(second...)
		f.scan()
		f.changeDrive("nas", "second", "folder", &fakeDrive{905, share})
		f.scan()
		f.wantPresent(slices.Clone(all)...)
		f.writeText(".beamfallignore", "/nas/old/\n")
		f.scan()
		f.wantPresent(slices.Concat(local, second)...)
		f.wantMounts(map[string]string{"nas": share})
	})
	// A file that is there counts for the drive that is there, or the root would
	// seem to have lost everything.
	t.Run("one path on both", func(t *testing.T) {
		f := newDriveFixture(t)
		f.mount("nas", fakeDrive{901, drive})
		f.write("nas/library/1.mp4", "nas/library/2.mp4")
		f.req.Root = f.path("nas/library")
		f.scan()
		f.changeDrive("nas", "first", "second", &fakeDrive{902, otherDrive})
		f.write("nas/library/3.mp4", "nas/library/e1.mp4", "nas/library/e2.mp4")
		f.scan()
		f.changeDrive("nas", "second", "first", &fakeDrive{901, drive})
		f.write("nas/library/3.mp4")
		f.remove("nas/library/1.mp4", "nas/library/2.mp4")
		f.scan()
		f.wantPresent("nas/library/3.mp4", "nas/library/e1.mp4", "nas/library/e2.mp4")
	})
	t.Run("changed while a scan is stopped", func(t *testing.T) {
		f := setup(t)
		f.changeDrive("nas", "first", "second", &fakeDrive{902, otherDrive})
		f.write(second...)
		f.scan()
		f.changeDrive("nas", "second", "first", &fakeDrive{901, drive})
		checkpoint, started := f.scanUntil(first[len(first)-1], jobs.ErrYielded)
		f.changeDrive("nas", "first", "second", &fakeDrive{902, otherDrive})
		f.resume(checkpoint, started) // does not walk the drive again
		f.wantPresent(slices.Clone(all)...)
	})
	t.Run("back during a scan without its files", func(t *testing.T) {
		f := setup(t)
		f.changeDrive("nas", "first", "second", &fakeDrive{902, otherDrive})
		f.write(second...)
		f.scan()
		f.changeDrive("nas", "second", "first", &fakeDrive{901, drive})
		f.scan()
		f.changeDrive("nas", "first", "folder", nil)
		onceVisited(t, map[string]func(){"a.mp4": func() {
			f.changeDrive("nas", "folder", "second", &fakeDrive{903, otherDrive})
			f.remove(second...)
			f.write("nas/e3.mp4")
		}})
		f.scan()
		f.wantPresent(append(slices.Clone(all), "nas/e3.mp4")...)
		f.scan()
		f.wantPresent(slices.Concat(local, first, []string{"nas/e3.mp4"})...)
		f.wantMounts(map[string]string{"nas": secondThere})
	})
	// The scan starts without the second drive and must record it on the way.
	for name, tc := range map[string]struct {
		before func(*driveFixture)
		at     string // the entry whose visit mounts it
		out    string // what is there until then
		device int64
	}{
		"mounted during a scan": {func(f *driveFixture) { f.changeDrive("nas", "first", "folder", nil) }, "a.mp4", "folder", 901},
		"changed during a scan": {func(*driveFixture) {}, "nas", "first", 902},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			tc.before(f)
			onceVisited(t, map[string]func(){tc.at: func() {
				f.changeDrive("nas", tc.out, "second", &fakeDrive{tc.device, otherDrive})
				f.write(second...)
			}})
			f.scan()
			f.wantPresent(slices.Clone(all)...)
			f.wantMounts(map[string]string{"nas": secondThere})
			f.changeDrive("nas", "second", "first", &fakeDrive{901, drive})
			for range 2 {
				f.scan()
				f.wantPresent(slices.Clone(all)...)
			}
		})
	}
}

// Files that move from the Library's folder to a drive mounted over it carry the
// folder's device number until a scan reaches them on the drive.
func TestScanKeepsFilesMovedToNewDrive(t *testing.T) {
	local, files, second := []string{"a.mp4", "b.mp4"}, numbered("nas/m", 6), []string{"nas/e1.mp4", "nas/e2.mp4"}
	all := slices.Concat(local, files)
	setup := func(t *testing.T) *driveFixture {
		f := newDriveFixture(t)
		f.write(all...)
		f.scan()
		f.mount("nas", fakeDrive{902, drive})
		return f
	}
	leave := func(f *driveFixture) { f.changeDrive("nas", "first", "folder", nil) }
	// Another drive in its place takes no file of the first away.
	replace := func(f *driveFixture) {
		f.changeDrive("nas", "folder", "second", &fakeDrive{903, otherDrive})
		f.write(second...)
		for range 2 {
			f.scan()
			f.wantPresent(slices.Concat(all, second)...)
		}
	}
	for _, last := range []string{files[0], files[3]} {
		t.Run("that leaves after a scan stopped at "+last, func(t *testing.T) {
			f := setup(t)
			f.scanUntil(last, jobs.ErrYielded)
			leave(f)
			f.scan()
			f.wantPresent(slices.Clone(all)...)
			replace(f)
		})
		t.Run("that is replaced after a scan stopped at "+last, func(t *testing.T) {
			f := setup(t)
			f.scanUntil(last, jobs.ErrYielded)
			leave(f)
			replace(f)
		})
	}
	t.Run("that leaves between a yield and its resume", func(t *testing.T) {
		f := setup(t)
		checkpoint, started := f.scanUntil(files[0], jobs.ErrYielded)
		leave(f)
		f.resume(checkpoint, started)
		f.wantPresent(slices.Clone(all)...)
		replace(f)
	})
	// Its files before the checkpoint are not walked again.
	t.Run("that comes between a yield and its resume", func(t *testing.T) {
		f := newDriveFixture(t)
		f.write(all...)
		f.scan()
		checkpoint, started := f.scanUntil(files[3], jobs.ErrYielded)
		f.mount("nas", fakeDrive{902, drive})
		f.resume(checkpoint, started)
		f.wantPresent(slices.Clone(all)...)
		leave(f)
		replace(f)
	})
	// A scan that finishes while it is away has not reached them.
	t.Run("that gets more files while it is away", func(t *testing.T) {
		f := setup(t)
		f.scanUntil(files[0], jobs.ErrYielded)
		leave(f)
		f.scan()
		f.write("nas/n.mp4")
		f.scan()
		f.changeDrive("nas", "folder", "first", &fakeDrive{902, drive})
		f.write("nas/n.mp4")
		f.scanUntil(files[0], jobs.ErrYielded)
		f.changeDrive("nas", "first", "second", &fakeDrive{903, otherDrive})
		f.write(second...)
		for range 2 {
			f.scan()
			f.wantPresent(slices.Concat(all, second, []string{"nas/n.mp4"})...)
		}
	})
	t.Run("that leaves during a scan", func(t *testing.T) {
		f := setup(t)
		onceVisited(t, map[string]func(){"m02.mp4": func() { leave(f) }})
		f.scan()
		f.scan()
		f.wantPresent(slices.Clone(all)...)
		replace(f)
	})
	t.Run("that leaves after a scan was cancelled at its first file", func(t *testing.T) {
		f := setup(t)
		for _, name := range files { // copies with other times are read again
			at := time.Now().Add(-48 * time.Hour)
			if err := os.Chtimes(f.path(name), at, at); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		prober := proberFunc(func(path string) {
			if path == f.path(files[0]) {
				cancel()
			}
		})
		_, err := scanFromCheckpoint(ctx, f.st, prober, nil, nil, nil, nil, nil, nil, fixedGovernor(8), nil, f.req, jobCheckpoint{Version: 1, Stage: "scanning"}, time.Now().UTC(), nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled scan error = %v", err)
		}
		leave(f)
		f.scan()
		f.wantPresent(slices.Clone(all)...)
		replace(f)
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
		f.forgetMounts()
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
	t.Run("device numbers never recorded", func(t *testing.T) {
		f := setup(t)
		storetest.ExecCatalog(t, f.dataDir, `UPDATE media_file SET stat_device = 0 WHERE path LIKE '%/nas/%'`)
		f.remove("local/a.mp4")
		for range 2 {
			f.scan()
			f.wantPresent(files[1:]...)
		}
	})
	// With the whole Library on a drive, only the folder that has files left
	// tells a deleted title from one on a drive that is away.
	t.Run("device numbers never recorded in a Library on a drive", func(t *testing.T) {
		f := newDriveFixture(t)
		f.mount(".", fakeDrive{903, otherDrive})
		f.mount("usb", fakeDrive{904, share})
		f.write(append([]string{"usb/1.mp4", "usb/2.mp4"}, files...)...)
		f.scan()
		f.recordAs("", 0)
		f.forgetMounts()
		f.unmount("nas")
		f.remove("usb/1.mp4")
		for range 2 {
			f.scan()
			f.wantPresent(append(slices.Clone(files), "usb/2.mp4")...)
		}
	})
	// The drive has another number since a restart, but it is there.
	t.Run("a title deleted from a mounted drive", func(t *testing.T) {
		f := setup(t)
		f.remount("nas", fakeDrive{902, drive})
		f.remove("nas/1.mp4")
		f.scan()
		f.wantPresent("local/a.mp4", "local/b.mp4", "local/c.mp4", "nas/2.mp4")
	})
	t.Run("back before the end of the scan", func(t *testing.T) {
		f := setup(t)
		onceVisited(t, map[string]func(){"z.mp4": func() { f.remount("nas", fakeDrive{902, drive}) }})
		f.write("z.mp4")
		f.scan()
		f.wantPresent(append([]string{"z.mp4"}, files...)...)
		f.scan()
		f.wantPresent(append([]string{"z.mp4"}, files...)...)
		f.wantMounts(map[string]string{"nas": drive})
	})
	t.Run("previewed before the first scan", func(t *testing.T) {
		f := setup(t)
		f.remove("local/a.mp4")
		preview, err := PreviewRoots(context.Background(), f.st, f.req.LibraryID, []string{f.root}, 0, ImagesBesideMedia)
		if err != nil {
			t.Fatal(err)
		}
		if preview.Missing != 1 || len(preview.MissingSkipped) != 1 {
			t.Fatalf("preview = %+v, want local/a.mp4 missing and nas kept", preview)
		}
		if recorded, err := f.st.LibraryScanMounts(context.Background(), f.req.LibraryID); err != nil || recorded != nil {
			t.Fatalf("mounts after a preview = %v, %v; want none recorded", recorded, err)
		}
	})
	t.Run("given up", func(t *testing.T) {
		f := setup(t)
		f.scan()
		f.writeText(".beamfallignore", "/nas/\n")
		f.scan()
		f.wantPresent(files[:3]...)
	})
}

// The first scan after the upgrade meets a drive it cannot list, and the drive
// is gone by the next one.
func TestScanKeepsFilesOfDriveUnreadableAtUpgrade(t *testing.T) {
	files := []string{"local/a.mp4", "local/b.mp4", "nas/1.mp4", "nas/2.mp4"}
	for name, tc := range map[string]struct {
		device int64
		stat   error
		mounts map[string]string
	}{
		"same device number":           {901, nil, map[string]string{"nas": drive}},
		"device number changed":        {902, nil, map[string]string{"nas": ""}},
		"folder cannot be read at all": {901, errors.New("stale file handle"), map[string]string{"nas": ""}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDriveFixture(t)
			f.mount("nas", fakeDrive{901, drive})
			f.write(files...)
			f.scan()
			f.recordAs("nas/", 901)
			f.forgetMounts()
			f.drives[f.path("nas")] = fakeDrive{tc.device, drive}
			f.chmod("nas", 0)
			device := folderDevice
			folderDevice = func(dir string) (int64, error) {
				if tc.stat != nil && dir == f.path("nas") {
					return 0, tc.stat
				}
				return device(dir)
			}
			f.scan()
			f.wantPresent(files...)
			f.wantMounts(tc.mounts)
			folderDevice = device
			f.chmod("nas", 0o755)
			f.unmount("nas")
			f.scan()
			f.wantPresent(files...)
		})
	}
}

// A drive that is away at the upgrade costs one record, not one for each title.
func TestScanRecordsDriveAbsentAtUpgradeOnce(t *testing.T) {
	const titles = 40
	setup := func(t *testing.T, extra ...string) (*driveFixture, []string) {
		f := newDriveFixture(t)
		files := append([]string{"local/a.mp4"}, extra...)
		for i := range titles {
			files = append(files, fmt.Sprintf("nas/title %02d/movie.mp4", i))
		}
		f.write(files...)
		f.scan()
		f.recordAs("nas/title", 901)
		f.forgetMounts()
		f.unmount("nas")
		return f, files
	}
	t.Run("empty mount folder", func(t *testing.T) {
		f, files := setup(t)
		f.scan()
		f.wantPresent(files...)
		f.wantMounts(map[string]string{"nas": ""})
	})
	// With a file still standing beside them, each folder could be a drive of
	// its own. The log names only the first few.
	t.Run("mount folder in use", func(t *testing.T) {
		f, files := setup(t, "nas/stays.mp4")
		f.write("nas/stays.mp4")
		var log strings.Builder
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
		defer slog.SetDefault(previous)
		f.scan()
		f.wantPresent(files...)
		if got := strings.Count(log.String(), "scan: keeping unseen files listed"); got != maxKeptFolders+1 {
			t.Fatalf("%d warnings for %d folders, want %d", got, titles, maxKeptFolders+1)
		}
		if want := fmt.Sprintf("folders=%d", titles-maxKeptFolders); !strings.Contains(log.String(), want) {
			t.Fatalf("log lacks %q: %s", want, log.String())
		}
	})
}

// Two drives were away with the folder above them when recording began.
func TestScanJudgesReturnedDriveBesideAbsentOne(t *testing.T) {
	f := newDriveFixture(t)
	files := []string{"disks/a/1.mp4", "disks/a/2.mp4", "disks/b/1.mp4", "disks/b/2.mp4", "local/a.mp4"}
	f.write(files...)
	f.scan()
	f.recordAs("disks/", 901)
	f.forgetMounts()
	f.unmount("disks/a")
	f.unmount("disks/b")
	f.remove("disks")
	f.scan()
	f.wantPresent(files...)
	f.wantMounts(map[string]string{"disks": ""})
	f.remount("disks/a", fakeDrive{902, drive})
	f.scan()
	f.remove("disks/a/1.mp4")
	f.scan()
	f.wantPresent(files[1:]...)
	f.wantMounts(map[string]string{"disks": "", "disks/a": drive})
	f.remount("disks/b", fakeDrive{903, otherDrive})
	f.scan()
	f.wantPresent(files[1:]...)
	f.wantMounts(map[string]string{"disks/a": drive, "disks/b": otherDrive})
}

// The process may enter the mount above the Library folder but not list it.
func TestScanMarksDeletionsBelowUnlistableMount(t *testing.T) {
	for name, tc := range map[string]struct {
		filesystem string
		removed    []string
	}{
		"identified":    {drive, []string{"nas/library/1.mp4", "nas/library/2.mp4"}},
		"known by type": {share, []string{"nas/library/1.mp4"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDriveFixture(t)
			files := []string{"nas/library/1.mp4", "nas/library/2.mp4", "nas/library/3.mp4"}
			f.mount("nas", fakeDrive{901, tc.filesystem})
			f.write(files...)
			f.req.Root = f.path("nas/library")
			f.chmod("nas", 0o311)
			f.scan()
			f.remove(tc.removed...)
			f.scan()
			f.wantPresent(files[len(tc.removed):]...)
			f.wantMounts(map[string]string{"nas": tc.filesystem})
		})
	}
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

// A drive that is away is judged by the files it held: never by new files in
// its bare folder, and not by those the operator ignores (CORE-5048).
func TestScanJudgesAbsentDriveByItsOwnFiles(t *testing.T) {
	setup := func(t *testing.T, files ...string) *driveFixture {
		f := newDriveFixture(t)
		f.mount("nas", fakeDrive{901, drive})
		f.write(files...)
		f.write("local/a.mp4")
		f.scan()
		f.unmount("nas")
		return f
	}
	t.Run("ignoring new files in the bare folder", func(t *testing.T) {
		held := []string{"nas/1.mp4", "nas/2.mp4", "nas/3.mp4"}
		f := setup(t, held...)
		arrived := numbered("nas/new ", 4)
		f.write(arrived...)
		f.write(numbered("nas/downloads/", 3)...)
		f.scan()
		f.scan()
		f.writeText(".beamfallignore", "/nas/downloads/\n")
		for range 2 {
			f.scan()
			f.wantPresent(slices.Concat([]string{"local/a.mp4"}, held, arrived)...)
		}
	})
	t.Run("ignoring some of its files", func(t *testing.T) {
		f := setup(t, "nas/old/1.mp4", "nas/old/2.mp4", "nas/3.mp4", "nas/4.mp4")
		arrived := numbered("nas/new ", 3)
		f.write(arrived...)
		f.scan()
		f.writeText(".beamfallignore", "/nas/old/\n")
		for range 2 {
			f.scan()
			f.wantPresent(append([]string{"local/a.mp4", "nas/3.mp4", "nas/4.mp4"}, arrived...)...)
		}
	})
	t.Run("a new drive with most of what is not ignored", func(t *testing.T) {
		held := numbered("nas/", 6)
		f := setup(t, append(numbered("nas/old/", 4), held...)...)
		f.scan()
		f.writeText(".beamfallignore", "/nas/old/\n")
		f.scan()
		f.wantPresent(append([]string{"local/a.mp4"}, held...)...)
		f.mount("nas", fakeDrive{902, otherDrive})
		f.write(held[:4]...)
		f.scan()
		f.wantPresent(append([]string{"local/a.mp4"}, held[:4]...)...)
		f.wantMounts(map[string]string{"nas": otherDrive})
	})
	t.Run("a stopped first scan of a folder below the mount", func(t *testing.T) {
		held, arrived := numbered("nas/library/", 3), numbered("nas/library/new ", 3)
		f := newDriveFixture(t)
		f.mount("nas", fakeDrive{901, drive})
		f.write(held...)
		f.write("nas/library/z.mp4")
		f.req.Root = f.path("nas/library")
		f.scanUntil(held[2], jobs.ErrYielded)
		f.unmount("nas")
		f.write(arrived...)
		for range 2 {
			f.scan()
			f.wantPresent(append(held, arrived...)...)
			f.wantMounts(map[string]string{"nas": drive})
		}
	})
	// The drive was mounted over files catalogued in its bare folder, and the
	// scan that found it did not get to mark those missing.
	t.Run("files that were in the bare folder before it", func(t *testing.T) {
		f := newDriveFixture(t)
		bare := numbered("nas/bare ", 5)
		f.write(bare...)
		f.write("local/a.mp4", "z.mp4")
		f.scan()
		f.unmount("nas")
		f.mount("nas", fakeDrive{901, drive})
		f.write("nas/1.mp4", "nas/2.mp4")
		f.scanUntil("nas/2.mp4", jobs.ErrYielded)
		want := append([]string{"local/a.mp4", "nas/1.mp4", "nas/2.mp4", "z.mp4"}, bare...)
		f.wantPresent(want...)
		f.remount("nas", fakeDrive{})
		delete(f.drives, f.path("nas"))
		for range 2 {
			f.scan()
			f.wantPresent(want...)
		}
	})
	// The walk meets the new files before anything tells it the drive left.
	t.Run("files that arrive as it leaves", func(t *testing.T) {
		f := newDriveFixture(t)
		f.mount("nas", fakeDrive{901, drive})
		f.write("nas/1.mp4", "nas/sub/2.mp4", "z.mp4")
		f.scan()
		arrived := numbered("nas/sub/new ", 4)
		onceVisited(t, map[string]func(){
			"sub":   func() { f.unmount("nas"); f.write(arrived...) },
			"z.mp4": func() { f.remount("nas", fakeDrive{901, drive}) },
		})
		f.scan()
		want := append([]string{"nas/1.mp4", "nas/sub/2.mp4", "z.mp4"}, arrived...)
		f.wantPresent(want...)
		f.unmount("nas")
		f.write(arrived...)
		for range 2 {
			f.scan()
			f.wantPresent(want...)
		}
	})
	// A restart gave the drive's old number to the one its folder is on.
	t.Run("files that arrive with a number it had", func(t *testing.T) {
		f := newDriveFixture(t)
		f.mount(".", fakeDrive{900, otherDrive})
		f.mount("nas", fakeDrive{901, drive})
		f.write("nas/1.mp4", "nas/sub/2.mp4", "z.mp4")
		f.scan()
		f.drives[f.root], f.drives[f.path("nas")] = fakeDrive{901, otherDrive}, fakeDrive{902, drive}
		arrived := numbered("nas/sub/new ", 4)
		onceVisited(t, map[string]func(){"sub": func() { f.unmount("nas"); f.write(arrived...) }})
		for range 3 {
			f.scan()
			f.wantPresent(append([]string{"nas/1.mp4", "nas/sub/2.mp4", "z.mp4"}, arrived...)...)
		}
	})
}

// Every restart can give a drive another number. Only those that some file was
// last seen with are kept.
func TestScanForgetsOldDeviceNumbers(t *testing.T) {
	f := newDriveFixture(t)
	f.mount("nas", fakeDrive{901, drive})
	f.write("nas/1.mp4", "nas/2.mp4")
	f.scan()
	want := func(devices ...int64) {
		t.Helper()
		mounts, err := f.st.LibraryScanMounts(context.Background(), f.req.LibraryID)
		if err != nil {
			t.Fatal(err)
		}
		if got := mounts[f.path("nas")].Devices; !slices.Equal(got, devices) {
			t.Fatalf("device numbers = %v, want %v", got, devices)
		}
	}
	want(901)
	f.drives[f.path("nas")] = fakeDrive{902, drive}
	f.scanUntil("nas/1.mp4", jobs.ErrYielded)
	want(901, 902)
	f.drives[f.path("nas")] = fakeDrive{903, drive}
	f.scan()
	want(903)
}

// A scan of folder a has recorded the drive's new number, and no file with it
// yet, when one of folder b finishes.
func TestScanKeepsDeviceNumberAnotherScanRecorded(t *testing.T) {
	files := []string{"a/nas/1.mp4", "a/nas/2.mp4", "b/z.mp4"}
	for name, leaves := range map[string]bool{"drive there": false, "drive gone": true} {
		t.Run(name, func(t *testing.T) {
			f := newDriveFixture(t)
			f.mount("a/nas", fakeDrive{901, drive})
			f.write(files...)
			f.scan()
			in := func(folder string) *driveFixture {
				other := *f
				other.req.Root = f.path(folder)
				return &other
			}
			want := func(devices ...int64) {
				t.Helper()
				mounts, err := f.st.LibraryScanMounts(context.Background(), f.req.LibraryID)
				if err != nil {
					t.Fatal(err)
				}
				if got := mounts[f.path("a/nas")].Devices; !slices.Equal(got, devices) {
					t.Fatalf("device numbers = %v, want %v", got, devices)
				}
			}
			f.drives[f.path("a/nas")] = fakeDrive{905, drive}
			in("a").walkOnly()
			want(901, 905)
			if leaves {
				f.unmount("a/nas")
			}
			in("b").scan()
			want(901, 905)
			f.recordAs("a/nas/", 905) // The first scan catalogs its files, and stops.
			if !leaves {
				in("b").scan()
				want(905)
				f.unmount("a/nas")
			}
			f.drives[f.root] = fakeDrive{905, otherDrive} // A restart passes the number on.
			for range 2 {
				f.scan()
				f.wantPresent(files...)
			}
		})
	}
}

// A scan of another folder of the Library can find another drive at the mount
// point meanwhile. What the first scan notes and finishes is about the drive that
// it saw, whether or not it has to record one more mount after that, as it does
// in a Library that is on a drive itself.
func TestScanFinishesOnlyWithTheDriveItSaw(t *testing.T) {
	files, second := []string{"nas/1.mp4", "nas/2.mp4", "nas/3.mp4"}, []string{"nas/e1.mp4", "nas/e2.mp4"}
	for name, last := range map[string]string{"one mount": "z.mp4", "one more mount": "z/z.mp4"} {
		all := append(slices.Clone(files), last)
		setup := func(t *testing.T) *driveFixture {
			f := newDriveFixture(t)
			f.mount("nas", fakeDrive{901, drive})
			if last != "z.mp4" {
				f.mount("z", fakeDrive{950, "ef53:0c"})
			}
			f.write(all...)
			return f
		}
		scanned := func(t *testing.T) *driveFixture {
			f := setup(t)
			f.scan()
			if last != "z.mp4" { // The next scan has to record its new number.
				f.drives[f.path("z")] = fakeDrive{951, "ef53:0c"}
			}
			return f
		}
		record := func(f *driveFixture) store.ScanMount {
			f.t.Helper()
			recorded, err := f.st.LibraryScanMounts(context.Background(), f.req.LibraryID)
			if err != nil {
				f.t.Fatal(err)
			}
			return recorded[f.path("nas")]
		}
		// The other scan stops once it has checked the file named at.
		scanDrive := func(f *driveFixture, at string) {
			other := *f
			other.req.Root = f.path("nas")
			other.scanUntil(at, jobs.ErrYielded)
		}
		// Or it has only written its record so far.
		writeRecord := func(f *driveFixture, change func(nas *store.ScanMount)) {
			if _, err := f.st.UpdateLibraryScanMounts(context.Background(), f.req.LibraryID, func(mounts map[string]store.ScanMount) {
				nas := mounts[f.path("nas")]
				change(&nas)
				mounts[f.path("nas")] = nas
			}); err != nil {
				t.Error(err)
			}
		}
		t.Run("another record, "+name, func(t *testing.T) {
			f := setup(t)
			onceVisited(t, map[string]func(){"z.mp4": func() {
				writeRecord(f, func(nas *store.ScanMount) {
					*nas = store.ScanMount{Filesystem: otherDrive, Devices: []int64{902}}
				})
			}})
			for _, want := range []bool{false, true} {
				f.scan()
				if got := record(f); got.Scanned != want {
					t.Fatalf("record = %+v, want Scanned %v", got, want)
				}
			}
		})
		t.Run("another number, "+name, func(t *testing.T) {
			f := scanned(t)
			onceVisited(t, map[string]func(){"z.mp4": func() {
				writeRecord(f, func(nas *store.ScanMount) { nas.Devices = append(nas.Devices, 902) })
			}})
			f.scan()
			if got := record(f); !slices.Equal(got.Devices, []int64{901, 902}) {
				t.Fatalf("record = %+v, want both device numbers", got)
			}
		})
		t.Run("the same drive, new to both, "+name, func(t *testing.T) {
			f := setup(t)
			onceVisited(t, map[string]func(){"1.mp4": func() { scanDrive(f, files[0]) }})
			f.scan()
			if got := record(f); !got.Equal(store.ScanMount{Filesystem: drive, Devices: []int64{901}, Scanned: true}) {
				t.Fatalf("record = %+v, want the drive, Scanned", got)
			}
		})
		for when, entry := range map[string]string{"after": "z.mp4", "during": "2.mp4"} {
			t.Run("another drive "+when+" its walk, "+name, func(t *testing.T) {
				f := scanned(t)
				onceVisited(t, map[string]func(){entry: func() {
					f.changeDrive("nas", "first", "second", &fakeDrive{902, otherDrive})
					f.write(second...)
					scanDrive(f, second[0])
				}})
				f.scan()
				if got := record(f); got.Filesystem != otherDrive || got.Scanned {
					t.Fatalf("record = %+v, want the other drive, not Scanned", got)
				}
				f.wantPresent(append([]string{second[0]}, all...)...)
				f.changeDrive("nas", "second", "first", &fakeDrive{901, drive})
				f.scan()
				f.wantPresent(append([]string{second[0]}, all...)...)
			})
		}
		for when, entry := range map[string]string{"unnoticed": "2.mp4", "noticed": "3.mp4"} {
			t.Run("another drive and back, "+when+", "+name, func(t *testing.T) {
				f := scanned(t)
				hooks := map[string]func(){"2.mp4": func() {
					f.changeDrive("nas", "first", "second", &fakeDrive{902, otherDrive})
					f.write(second...)
					scanDrive(f, second[0])
				}}
				before := hooks[entry]
				hooks[entry] = func() {
					if before != nil {
						before()
					}
					f.changeDrive("nas", "second", "first", &fakeDrive{903, drive})
				}
				onceVisited(t, hooks)
				for range 2 {
					f.scan()
					if got := record(f); got.Filesystem != drive || !slices.Contains(got.Devices, 903) {
						t.Fatalf("record = %+v, want the first drive with its new number", got)
					}
					f.wantPresent(append([]string{second[0]}, all...)...)
				}
				f.remove(files[0])
				f.scan()
				f.wantPresent(append([]string{second[0]}, all[1:]...)...)
				f.changeDrive("nas", "first", "second", &fakeDrive{902, otherDrive})
				f.scan()
				f.wantPresent(append(slices.Clone(second), all[1:]...)...)
			})
		}
		writeHeld := func(f *driveFixture, files ...string) {
			held := heldFiles{}
			for _, name := range files {
				held.add(f.path(name))
			}
			writeRecord(f, func(nas *store.ScanMount) { nas.Held = held.bytes() })
		}
		// The other scan could not know a file that this one had yet to catalog.
		for when, entry := range map[string]string{"after": "z.mp4", "during": "2.mp4"} {
			t.Run("another drive "+when+" its walk, first file not cataloged, "+name, func(t *testing.T) {
				f := scanned(t)
				onceVisited(t, map[string]func(){entry: func() {
					f.changeDrive("nas", "first", "second", &fakeDrive{902, otherDrive})
					f.write(second...)
					writeHeld(f, files[1:]...)
					writeRecord(f, func(nas *store.ScanMount) {
						*nas = store.ScanMount{Filesystem: otherDrive, Devices: []int64{902}, Others: []store.ScanMount{*nas}}
					})
				}})
				f.scan()
				f.scan()
				f.wantPresent(append(slices.Clone(second), all...)...)
			})
		}
		// Only one of the scans can tell that the first file is on the drive: the other
		// one misses the drive once that file is cataloged from the folder below.
		for who, seen := range map[string]struct {
			entry string
			held  []string
		}{"the other scan": {"nas", files}, "this scan": {"2.mp4", files[1:]}} {
			t.Run("no drive, first file known to "+who+", "+name, func(t *testing.T) {
				f := scanned(t)
				below, err := folderDevice(f.root)
				if err != nil {
					t.Fatal(err)
				}
				onceVisited(t, map[string]func(){seen.entry: func() {
					f.unmount("nas")
					f.write(files[0])
					f.recordAs(files[0], below)
					writeHeld(f, seen.held...)
				}})
				f.scan()
				f.changeDrive("nas", "folder", "second", &fakeDrive{902, otherDrive})
				f.write(second...)
				for range 2 {
					f.scan()
					f.wantPresent(append(slices.Clone(second), all...)...)
				}
			})
		}
		t.Run("files moved to the folder, "+name, func(t *testing.T) {
			f := scanned(t)
			onceVisited(t, map[string]func(){"z.mp4": func() {
				f.changeDrive("nas", "first", "folder", nil)
				f.write(files...)
				scanDrive(f, files[0])
			}})
			f.scan()
			f.wantPresent(all...)
			f.remove(files[1])
			f.scan()
			f.wantPresent(files[0], files[2], last)
		})
	}
}

// A drive inside a drive is out of reach with it, and the walk may find only
// the outer one gone.
func TestScanKeepsFilesOfDriveInsideDriveLostDuringScan(t *testing.T) {
	files := []string{"nas/1/1.mp4", "nas/2/2.mp4", "nas/3/usb/3.mp4", "z.mp4"}
	f := newDriveFixture(t)
	f.mount("nas", fakeDrive{901, drive})
	f.mount("nas/3/usb", fakeDrive{902, otherDrive})
	f.write(files...)
	f.scan()
	onceVisited(t, map[string]func(){
		"2":     func() { f.unmount("nas") },
		"z.mp4": func() { f.remount("nas", fakeDrive{901, drive}) },
	})
	f.scan()
	f.wantPresent(files...)
}

// The first recorded scan tells by the old device numbers which files were on a
// drive that is still there.
func TestScanTellsDrivesApartAtUpgrade(t *testing.T) {
	for name, tc := range map[string]struct {
		pool    string // the mounted drive that holds the absent one
		restart int64  // its device number by the first recorded scan
	}{
		"in a drive below the root":                  {"pool", 901},
		"in the root's own drive":                    {".", 901},
		"whose number the outer drive has by now":    {"pool", 902},
		"whose number the root's drive has by now":   {".", 902},
		"in a drive with a number unknown till then": {"pool", 903},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDriveFixture(t)
			in := func(names ...string) []string {
				for i := range names {
					names[i] = path.Join(tc.pool, names[i])
				}
				return names
			}
			usb := path.Join(tc.pool, "usb")
			f.mount(tc.pool, fakeDrive{901, drive})
			f.mount(usb, fakeDrive{902, otherDrive})
			kept := in("1.mp4", "2.mp4", "usb/x.mp4", "usb/y.mp4")
			f.write(kept...)
			f.write(in("deleted.mp4", "folder/deleted.mp4")...)
			f.scan()
			f.forgetMounts()
			f.unmount(usb)
			f.remove(in("deleted.mp4", "folder")...)
			f.drives[f.path(tc.pool)] = fakeDrive{tc.restart, drive}
			for range 2 {
				f.scan()
				f.wantPresent(kept...)
				f.wantMounts(map[string]string{tc.pool: drive, usb: ""})
			}
			f.remount(usb, fakeDrive{905, otherDrive})
			f.remove(kept[2])
			f.scan()
			f.wantPresent(kept[0], kept[1], kept[3])
			f.wantMounts(map[string]string{tc.pool: drive, usb: otherDrive})
		})
	}
}

// In a photo Library, artwork names are photos like any other.
func TestScanKeepsPhotosOfDriveAbsentAtUpgrade(t *testing.T) {
	f := newDriveFixture(t)
	library, err := f.st.CreateLibrary(context.Background(), "Photos", false, "photos", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	f.req.LibraryID = library.ID
	f.identifier = &classDeclaringIdentifier{classes: map[string][]store.MediaClass{"photos": {store.MediaClassImage}}}
	photos := []string{"local/a.jpg", "local/b.jpg", "nas/cover.jpg", "nas/extrafanart/1.jpg", "nas/folder.jpg"}
	for _, name := range photos {
		writeScanFile(t, f.root, name, jpegBytes(name))
	}
	f.scan()
	f.wantPresent(photos...)
	f.recordAs("nas/", 901)
	f.forgetMounts()
	f.unmount("nas")
	f.remove("local/b.jpg")
	preview, err := PreviewRoots(context.Background(), f.st, f.req.LibraryID, []string{f.root}, 0, ImagesAsContent)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Missing != 1 || len(preview.MissingSkipped) != 1 {
		t.Fatalf("preview = %+v, want local/b.jpg missing and nas kept", preview)
	}
	for range 2 {
		f.scan()
		f.wantPresent(slices.Delete(slices.Clone(photos), 1, 2)...)
	}
}

// A folder that may be entered but not listed shows nothing of a filesystem
// known by type alone, so such a drive is judged by its files, once in each scan.
func TestScanKeepsFilesBehindUnlistableMountKnownByType(t *testing.T) {
	f := newDriveFixture(t)
	held, arrived := numbered("nas/library/", 3), numbered("nas/library/new ", 4)
	f.mount("nas", fakeDrive{901, share})
	f.write(held...)
	f.req.Root = f.path("nas/library")
	f.scan()
	f.unmount("nas")
	f.mount("nas", fakeDrive{902, share})
	f.write(arrived...)
	f.chmod("nas", 0o311)
	lookups, filesystemOf := 0, folderFilesystem
	folderFilesystem = func(dir string) (string, error) {
		lookups++
		return filesystemOf(dir)
	}
	for range 2 {
		f.scan()
		f.wantPresent(slices.Concat(held, arrived)...)
		if lookups > 1 {
			t.Fatalf("a scan of %d files looked the filesystem up %d times", len(arrived), lookups)
		}
		lookups = 0
	}
	// Another drive in its place is recorded all the same.
	onceVisited(t, map[string]func(){"new 02.mp4": func() {
		f.chmod("nas", 0o755)
		f.drives[f.path("nas")] = fakeDrive{903, otherDrive}
	}})
	f.scan()
	f.wantPresent(slices.Concat(held, arrived)...)
	f.wantMounts(map[string]string{"nas": otherDrive + " " + share})
}

// Fifteen files are too few for the ratio guard, however many copies they have.
func TestScanRatioGuardCountsFilesNotCopies(t *testing.T) {
	f := newDriveFixture(t)
	files := numbered("nas/", missingRatioGuardMinPresent-5)
	f.mount("nas", fakeDrive{901, drive})
	f.write(files...)
	f.write("local/a.mp4")
	for _, name := range files {
		writeScanFile(t, f.root, strings.Replace(name, "nas/", "nas/copies/", 1), []byte("bytes of "+name))
	}
	f.scan()
	f.wantPresent(append([]string{"local/a.mp4"}, files...)...)
	for _, name := range files[:10] {
		f.remove(name, strings.Replace(name, "nas/", "nas/copies/", 1))
	}
	f.scan()
	f.wantPresent(append([]string{"local/a.mp4"}, files[10:]...)...)
}

// The log view removes only paths inside a Library's folders.
func TestScanNamesDriveAboveLibraryByItsFolder(t *testing.T) {
	f := newDriveFixture(t)
	f.mount("nas", fakeDrive{901, drive})
	f.write("nas/library/1.mp4")
	f.req.Root = f.path("nas/library")
	f.scan()
	f.unmount("nas")
	f.write("nas/library/new.mp4")
	var log strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(previous)
	f.scan()
	if !strings.Contains(log.String(), "scan: keeping unseen files listed") {
		t.Fatalf("log does not say that files were kept: %s", log.String())
	}
	if rest := strings.ReplaceAll(log.String(), f.req.Root, ""); strings.Contains(rest, f.path("nas")) {
		t.Fatalf("log names a folder above the Library's: %s", log.String())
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
	if want := []string{f.path("nas") + ": the drive mounted here is absent or was replaced"}; !slices.Equal(preview.MissingSkipped, want) {
		t.Fatalf("MissingSkipped = %q, want %q", preview.MissingSkipped, want)
	}
	f.wantMounts(map[string]string{"nas": drive})
}

// It says nothing of a drive that is back, even if a scan has found one of its
// paths in the bare folder meanwhile.
func TestPreviewPassesOverReturnedDrive(t *testing.T) {
	f := newDriveFixture(t)
	files := numbered("nas/", 3)
	f.mount("nas", fakeDrive{901, drive})
	f.write(files...)
	f.scan()
	f.changeDrive("nas", "first", "folder", nil)
	f.write(files[0])
	f.scan()
	f.wantPresent(slices.Clone(files)...)
	f.changeDrive("nas", "folder", "first", &fakeDrive{901, drive})
	preview, err := PreviewRoots(context.Background(), f.st, f.req.LibraryID, []string{f.root}, 0, ImagesBesideMedia)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Missing != 0 || len(preview.MissingSkipped) != 0 {
		t.Fatalf("preview = %+v, want nothing missing or kept", preview)
	}
}
