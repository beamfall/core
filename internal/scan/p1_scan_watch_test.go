package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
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
	if reason := missingPassSkipReasonWithDevices(5, 5, 1, 1, nil); !strings.Contains(reason, "empty-transition guard") {
		t.Fatalf("empty-transition reason = %q, want empty-transition guard", reason)
	}
	byDevice := map[int64]deviceMissingCounts{
		1: {present: 80, stale: 0},
		2: {present: 10, stale: 10, detached: 10},
	}
	if reason := missingPassSkipReasonWithDevices(90, 10, 80, 1, byDevice); !strings.Contains(reason, "per-device guard") {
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

func TestScanMarksMissingAfterDeviceRenumber(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	var doomed []string
	for i := range 30 {
		path := writeScanFile(t, root, fmt.Sprintf("album/%02d.mp4", i), fmt.Appendf(nil, "file-%d", i))
		if i < 25 {
			doomed = append(doomed, path)
		}
	}
	for i := range 40 {
		writeScanFile(t, root, fmt.Sprintf("kept/%02d.mp4", i), fmt.Appendf(nil, "kept-%d", i))
	}
	st := storetest.Open(t)
	req := Request{LibraryID: "library-local", Root: root}
	if _, err := Scan(ctx, st, nil, nil, nil, nil, nil, req); err != nil {
		t.Fatalf("first scan: %v", err)
	}
	// Deleted rows keep the old device number; survivors are restamped.
	for _, path := range doomed {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	var files []store.MediaFile
	if err := st.ForEachMediaFileForLibrary(ctx, req.LibraryID, func(file store.MediaFile) error {
		if slices.Contains(doomed, file.Path) {
			files = append(files, file)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		identity := store.FileIdentity{Device: file.Device + 1, Inode: 1, CtimeNS: 1}
		if err := st.RecordMediaFileIdentity(ctx, req.LibraryID, file.Path, file.ContentFingerprint, identity); err != nil {
			t.Fatal(err)
		}
	}
	stale := 0
	if err := st.ForEachMediaFileForLibrary(ctx, req.LibraryID, func(file store.MediaFile) error {
		if slices.Contains(doomed, file.Path) && file.Device == files[0].Device+1 {
			stale++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if stale != len(doomed) {
		t.Fatalf("rows with a retired device = %d, want %d", stale, len(doomed))
	}
	time.Sleep(5 * time.Millisecond)
	res, err := Scan(ctx, st, nil, nil, nil, nil, nil, req)
	if err != nil {
		t.Fatalf("second scan: %v", err)
	}
	if res.FilesMissing != len(doomed) {
		t.Fatalf("FilesMissing = %d, want %d", res.FilesMissing, len(doomed))
	}
}

func TestUnderEmptyDirectory(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, "full/a.mp4", []byte("a"))
	writeScanFile(t, root, "mount/.keep", nil)
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"full/gone.mp4", false},
		{"full/gone-folder/b.mp4", false},
		{"mount/b.mp4", true},
		{"mount/show/season/b.mp4", true},
	} {
		if got := underEmptyDirectory(root, filepath.Join(root, tc.path), map[string]bool{}); got != tc.want {
			t.Errorf("underEmptyDirectory(%s) = %v, want %v", tc.path, got, tc.want)
		}
	}
}
