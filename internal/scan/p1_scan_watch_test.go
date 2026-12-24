package scan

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

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type p1CountingProber struct {
	calls atomic.Int32
}

func (p *p1CountingProber) Probe(_ context.Context, _ string) (ffmpeg.Probe, error) {
	p.calls.Add(1)
	return ffmpeg.Probe{
		HasVideo:        true,
		AudioCodec:      "aac",
		DurationSeconds: 120,
	}, nil
}

func TestScanPreflightDirectorySkipsFFprobeForFastPathSiblings(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := filepath.Join(root, "Show")
	writeScanFile(t, dir, "01.mp4", []byte("ep1"))
	writeScanFile(t, dir, "02.mp4", []byte("ep2"))
	writeScanFile(t, dir, "03.mp4", []byte("ep3"))

	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "DirParser", false, "dir", "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	prober := &p1CountingProber{}
	parsers := map[string]FilenameParser{"dir": &stubDirectoryParser{}}

	if _, err := Scan(ctx, st, prober, nil, parsers, nil, nil, Request{LibraryID: lib.ID, Root: root}); err != nil {
		t.Fatalf("pass 1 scan: %v", err)
	}
	if got := prober.calls.Load(); got == 0 {
		t.Fatal("pass 1 did not probe any files")
	}
	prober.calls.Store(0)

	if _, err := Scan(ctx, st, prober, nil, parsers, nil, nil, Request{LibraryID: lib.ID, Root: root}); err != nil {
		t.Fatalf("pass 2 scan: %v", err)
	}
	if got := prober.calls.Load(); got != 0 {
		t.Fatalf("pass 2 probed %d times on unchanged multi-file directory, want 0", got)
	}
}

func TestScanAdmitEntryFutureMtimeBoundedStabilityCheck(t *testing.T) {
	ctx := context.Background()
	prevWait := futureMtimeStabilityWait
	futureMtimeStabilityWait = 10 * time.Millisecond
	t.Cleanup(func() { futureMtimeStabilityWait = prevWait })

	root := t.TempDir()
	file := writeScanFile(t, root, "skewed.mp4", []byte("stable-future-file"))
	future := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(file, future, future); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	st := storetest.Open(t)
	logs := captureScanWarnings(t)
	res, err := Scan(ctx, st, nil, nil, nil, nil, nil, Request{LibraryID: "library-local", Root: root})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if res.MediaImported != 1 {
		t.Fatalf("MediaImported = %d, want 1 (future mtime stable file should be admitted)", res.MediaImported)
	}
	if !strings.Contains(logs.String(), "future modification time") {
		t.Fatalf("warnings = %q, want future modification time warning", logs.String())
	}
}

func TestScanMissingGuardPerDeviceAndEmptyTransition(t *testing.T) {
	if reason := missingPassSkipReasonWithDevices(5, 5, 1, nil); !strings.Contains(reason, "empty-transition guard") {
		t.Fatalf("empty-transition reason = %q, want empty-transition guard", reason)
	}
	byDevice := map[int64]deviceMissingCounts{
		1: {present: 80, stale: 0},
		2: {present: 10, stale: 10, detached: true},
	}
	if reason := missingPassSkipReasonWithDevices(90, 10, 80, byDevice); !strings.Contains(reason, "per-device guard") {
		t.Fatalf("per-device reason = %q, want per-device guard", reason)
	}
}

func TestScanSidecarAndExtraNFCMatching(t *testing.T) {
	root := t.TempDir()
	nfdName := "Cafe\u0301"
	nfcName := "Café"

	mediaPath := writeScanFile(t, root, nfdName+".mp4", []byte("main"))
	writeScanFile(t, root, nfcName+".en.srt", []byte("1\n00:00:00,000 --> 00:00:01,000\nhi\n"))
	extraPath := writeScanFile(t, root, nfcName+"-trailer.mp4", []byte("trailer"))

	sd := newSidecarDiscovery(nil)
	sidecars := sd.discover(mediaPath)
	if len(sidecars) != 1 || sidecars[0].Language != "en" {
		t.Fatalf("sidecars = %#v, want 1 en sidecar matching NFD/NFC", sidecars)
	}

	byDir := map[string][]store.MediaID{filepath.Clean(root): {"media-main"}}
	byDirTitle := map[extraParentTitleKey]store.MediaID{
		{dir: filepath.Clean(root), title: normalizedStem(nfdName)}: "media-main",
	}
	if got := extraParentMediaID(root, extraPath, byDir, byDirTitle); got != "media-main" {
		t.Fatalf("extraParentMediaID = %q, want media-main", got)
	}
}

// missingGuardFixture scans a library whose nas folder is recorded on another
// device, as a drive mounted there would be.
type missingGuardFixture struct {
	t    *testing.T
	st   *store.Store
	req  Request
	root string
}

func newMissingGuardFixture(t *testing.T, files ...string) *missingGuardFixture {
	t.Helper()
	f := &missingGuardFixture{t: t, st: storetest.Open(t), root: t.TempDir()}
	f.req = Request{LibraryID: "library-local", Root: f.root}
	for _, name := range files {
		f.write(name)
	}
	f.scan()
	return f
}

func (f *missingGuardFixture) write(name string) {
	f.t.Helper()
	writeScanFile(f.t, f.root, name, []byte("bytes of "+name))
}

func (f *missingGuardFixture) remove(name string) {
	f.t.Helper()
	if err := os.RemoveAll(filepath.Join(f.root, name)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *missingGuardFixture) scan() Result {
	f.t.Helper()
	// The missing pass compares last_seen in milliseconds.
	time.Sleep(5 * time.Millisecond)
	res, err := Scan(context.Background(), f.st, nil, nil, nil, nil, nil, f.req)
	if err != nil {
		f.t.Fatalf("Scan: %v", err)
	}
	return res
}

// present maps the live files, by path relative to the root, to their
// recorded device numbers.
func (f *missingGuardFixture) present() map[string]int64 {
	f.t.Helper()
	out := map[string]int64{}
	if err := f.st.ForEachMediaFileForLibrary(context.Background(), f.req.LibraryID, func(file store.MediaFile) error {
		rel, err := filepath.Rel(f.root, file.Path)
		out[filepath.ToSlash(rel)] = file.Device
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return out
}

// shiftDevice records the files under prefix on a device number offset from
// the current one.
func (f *missingGuardFixture) shiftDevice(prefix string, offset int64) {
	f.t.Helper()
	ctx := context.Background()
	shifted := 0
	for name := range f.present() {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		path := filepath.Join(f.root, filepath.FromSlash(name))
		stored, err := f.st.MediaFileFingerprintInLibrary(ctx, f.req.LibraryID, path)
		if err != nil {
			f.t.Fatal(err)
		}
		if !stored.Identity.Known() {
			f.t.Skip("platform records no device numbers")
		}
		stored.Identity.Device += offset
		if err := f.st.RecordMediaFileIdentity(ctx, f.req.LibraryID, path, stored.ContentFingerprint, stored.Identity); err != nil {
			f.t.Fatal(err)
		}
		shifted++
	}
	if shifted == 0 {
		f.t.Fatalf("no files under %q to shift", prefix)
	}
}

func TestScanKeepsFilesOfUnmountedDrive(t *testing.T) {
	for name, unmount := range map[string]func(*missingGuardFixture){
		"mount folder left empty": func(f *missingGuardFixture) {
			f.remove("nas")
			if err := os.Mkdir(filepath.Join(f.root, "nas"), 0o755); err != nil {
				f.t.Fatal(err)
			}
		},
		"mount folder removed": func(f *missingGuardFixture) { f.remove("nas") },
		"mount folder is a dangling symlink": func(f *missingGuardFixture) {
			f.remove("nas")
			if err := os.Symlink(filepath.Join(f.root, "no-such-volume"), filepath.Join(f.root, "nas")); err != nil {
				f.t.Skipf("symlink: %v", err)
			}
		},
		"visible file in the bare mount folder": func(f *missingGuardFixture) {
			f.remove("nas")
			f.write("nas/README.txt")
		},
		"media and a show folder written to the bare mount folder": func(f *missingGuardFixture) {
			f.remove("nas")
			f.write("nas/stray.mp4")
			f.write("nas/show/new.mp4")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMissingGuardFixture(t, "local/a.mp4", "local/b.mp4", "local/c.mp4", "local/d.mp4", "nas/movie.mp4", "nas/show/s1/e1.mp4")
			f.shiftDevice("nas/", 1)
			unmount(f)
			// The protection has to survive every scan until the drive returns.
			for range 2 {
				if res := f.scan(); res.FilesMissing != 0 {
					t.Fatalf("FilesMissing = %d, want 0", res.FilesMissing)
				}
			}
			present := f.present()
			for _, want := range []string{"nas/movie.mp4", "nas/show/s1/e1.mp4"} {
				if _, ok := present[want]; !ok {
					t.Errorf("%s was marked missing; present = %v", want, present)
				}
			}
		})
	}
}

func TestScanMarksDeletedFilesOnRootDevice(t *testing.T) {
	f := newMissingGuardFixture(t, "local/a.mp4", "local/b.mp4", "local/c.mp4", "gone/d.mp4")
	f.remove("gone")
	f.remove("local/a.mp4")
	if res := f.scan(); res.FilesMissing != 2 {
		t.Fatalf("FilesMissing = %d, want 2", res.FilesMissing)
	}
}

func TestScanMarksMissingAfterDeviceRenumber(t *testing.T) {
	var files []string
	for i := range 30 {
		files = append(files, fmt.Sprintf("album/%02d.mp4", i))
	}
	for i := range 40 {
		files = append(files, fmt.Sprintf("kept/%02d.mp4", i))
	}
	f := newMissingGuardFixture(t, append(files, "folder/gone.mp4")...)
	f.shiftDevice("", 1)
	for _, name := range files[:25] {
		f.remove(name)
	}
	f.remove("folder")
	if res := f.scan(); res.FilesMissing != 26 {
		t.Fatalf("FilesMissing = %d, want 26", res.FilesMissing)
	}
}

// A reboot can renumber the root's device while a nested drive stays
// unmounted. The first scan restamps the files it sees and skips the pass, so
// the deleted file has to be told apart from the drive's without them later.
func TestScanMarksRenumberedDeletionOnceDriveReturns(t *testing.T) {
	f := newMissingGuardFixture(t, "local/a.mp4", "local/b.mp4", "local/c.mp4", "deleted/d.mp4", "nas/movie.mp4")
	f.shiftDevice("nas/", 2)
	f.shiftDevice("local/", 1)
	f.shiftDevice("deleted/", 1)
	f.remove("deleted")
	away := filepath.Join(t.TempDir(), "nas")
	if err := os.Rename(filepath.Join(f.root, "nas"), away); err != nil {
		t.Fatal(err)
	}
	if res := f.scan(); res.FilesMissing != 0 {
		t.Fatalf("unmounted scan FilesMissing = %d, want 0", res.FilesMissing)
	}
	if err := os.Rename(away, filepath.Join(f.root, "nas")); err != nil {
		t.Fatal(err)
	}
	if res := f.scan(); res.FilesMissing != 1 {
		t.Fatalf("FilesMissing = %d, want 1", res.FilesMissing)
	}
	present := f.present()
	if _, ok := present["nas/movie.mp4"]; !ok || len(present) != 4 {
		t.Fatalf("present = %v, want the drive's file and the three local ones", present)
	}
}

// The files that show a renumbered device can all sort before the resume point.
func TestResumedScanRemembersDeviceRenumber(t *testing.T) {
	ctx := context.Background()
	f := newMissingGuardFixture(t, "a/1.mp4", "a/2.mp4", "a/3.mp4", "b/gone.mp4")
	f.shiftDevice("", 1)
	f.remove("b")
	f.write("a/4.mp4") // the yield point is a file that shows nothing
	time.Sleep(5 * time.Millisecond)
	started := time.Now().UTC()
	var saved []byte
	_, err := scanFromCheckpoint(ctx, f.st, nil, nil, nil, nil, nil, nil, nil, nil, nil, f.req, jobCheckpoint{Version: 1, Stage: "scanning"}, started, func(checkpoint jobCheckpoint, _ store.JobProgress) error {
		if filepath.Base(checkpoint.LastPath) != "4.mp4" {
			return nil
		}
		if err := checkpoint.flushSeen(); err != nil {
			return err
		}
		var err error
		if saved, err = marshalScanCheckpoint(checkpoint); err != nil {
			return err
		}
		return jobs.ErrYielded
	})
	if !errors.Is(err, jobs.ErrYielded) {
		t.Fatalf("first run error = %v, want yield", err)
	}
	checkpoint, err := checkpointFromJob(saved)
	if err != nil {
		t.Fatal(err)
	}
	res, err := scanFromCheckpoint(ctx, f.st, nil, nil, nil, nil, nil, nil, nil, nil, nil, f.req, checkpoint, started, nil)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if res.FilesMissing != 1 {
		t.Fatalf("FilesMissing = %d, want 1", res.FilesMissing)
	}
}

// Old copies left in the bare mount folder look like a renumbered drive. The
// ratio guard still applies to what the drive held beyond them.
func TestScanRatioGuardCountsMovedFiles(t *testing.T) {
	byDevice := map[int64]deviceMissingCounts{
		1: {present: 88},
		2: {present: 12, stale: 12, moved: movedDevice{Files: 8, To: 1}},
	}
	if reason := missingPassSkipReasonWithDevices(100, 12, 88, byDevice); !strings.Contains(reason, "per-device missing-ratio guard: 12 of 20") {
		t.Fatalf("reason = %q, want per-device missing-ratio guard", reason)
	}
}

func TestDeviceHoldsContent(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, "full/a.mp4", []byte("a"))
	writeScanFile(t, root, "empty/.keep", nil)
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	dev := fileIdentityOf(info).Device
	if dev == 0 {
		t.Skip("platform records no device numbers")
	}
	for _, tc := range []struct {
		dev  int64
		path string
		want bool
	}{
		{dev, "full/gone.mp4", true},
		{dev, "full/gone-folder/b.mp4", true},
		{dev, "empty/b.mp4", false},
		{dev, "empty/show/season/b.mp4", false},
		{dev + 1, "full/gone.mp4", false},
	} {
		if got := deviceHoldsContent(tc.dev, []string{filepath.Join(root, tc.path)}); got != tc.want {
			t.Errorf("deviceHoldsContent(%d, %s) = %v, want %v", tc.dev-dev, tc.path, got, tc.want)
		}
	}
}
