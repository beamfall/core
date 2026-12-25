package scan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store/storetest"
)

// A scan asked for the moment a copy finishes imports that copy: it waits out
// the stability window instead of leaving the file to the next scheduled scan.
// A file that changed again during the wait is still being written and stays out,
// and a modification time ahead of the clock does not hold the scan.
func TestScanWaitsForAJustWrittenFile(t *testing.T) {
	root := t.TempDir()
	clock := time.Now()
	written := func(name string, at time.Time) string {
		path := writeScanFile(t, root, name, []byte(name))
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	written("finished.mp4", clock.Add(-100*time.Millisecond))
	growing := written("growing.mp4", clock.Add(-time.Second))
	written("ahead.mp4", clock.Add(time.Hour))
	stubChangeTimes(t, map[string]time.Time{"ahead.mp4": clock.Add(time.Hour)})

	originalNow, originalSleep := now, settleSleep
	t.Cleanup(func() { now, settleSleep = originalNow, originalSleep })
	now = func() time.Time { return clock }
	var waited []time.Duration
	settleSleep = func(_ context.Context, wait time.Duration) error {
		waited = append(waited, wait)
		clock = clock.Add(wait)
		return os.Chtimes(growing, clock, clock)
	}

	result, err := Scan(context.Background(), storetest.Open(t), nil, nil, nil, nil, nil, Request{LibraryID: "library-local", Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 1 || filepath.Base(result.Files[0].Path) != "finished.mp4" {
		t.Fatalf("imported %+v, want finished.mp4 only", result.Files)
	}
	if result.totalFiles != 1 || result.FilesSeen != 1 {
		t.Fatalf("progress = %d of %d files, want 1 of 1", result.FilesSeen, result.totalFiles)
	}
	if len(waited) != 1 || waited[0] != stabilityWindow-100*time.Millisecond {
		t.Fatalf("waited %v, want one wait of %v", waited, stabilityWindow-100*time.Millisecond)
	}
}

// A cancelled scan stops waiting, and settled files cost no wait.
func TestScanSettleWaitIsCancelable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := waitForSettling(ctx, []time.Time{time.Now()}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if waited, err := waitForSettling(ctx, []time.Time{time.Now().Add(-time.Hour), time.Now().Add(time.Hour)}); waited || err != nil {
		t.Fatalf("settled or future files waited: %v, %v", waited, err)
	}
}

// A file with a time ahead of the clock goes by when it last changed. Only one
// that changed just now, or on a share whose clock runs fast, may still be
// growing.
func TestScanImportsAFileDatedInTheFuture(t *testing.T) {
	root := t.TempDir()
	clock := time.Now()
	stubNow(t, clock)
	wait := futureMtimeStabilityWait
	futureMtimeStabilityWait = time.Millisecond
	t.Cleanup(func() { futureMtimeStabilityWait = wait })
	minute := clock.Add(time.Minute)
	files := map[string]struct{ modified, changed time.Time }{
		"camera.mp4":     {clock.AddDate(10, 0, 0), clock.Add(-time.Hour)},
		"old-change.mp4": {minute, clock.Add(-time.Hour)},
		"no-ctime.mp4":   {minute, time.Time{}},
		"far-ctime.mp4":  {minute, clock.Add(clockAheadLimit + time.Hour)},
		"new-change.mp4": {minute, clock.Add(-time.Second)},
		"share.mp4":      {minute, minute},
	}
	changed := map[string]time.Time{}
	for name, times := range files {
		setFileTime(t, writeScanFile(t, root, name, []byte(name)), times.modified)
		changed[name] = times.changed
	}
	stubChangeTimes(t, changed)
	st := storetest.Open(t)
	// The preview plans what the scan then does.
	scan := func(want ...string) {
		t.Helper()
		preview, err := PreviewRoots(context.Background(), st, "library-local", []string{root}, 10, ImagesBesideMedia)
		if err != nil {
			t.Fatal(err)
		}
		result, err := Scan(context.Background(), st, nil, nil, nil, nil, nil, Request{LibraryID: "library-local", Root: root})
		if err != nil {
			t.Fatal(err)
		}
		var live []string
		for _, path := range liveScanPaths(t, st) {
			live = append(live, filepath.Base(path))
		}
		slices.Sort(live)
		if !slices.Equal(live, want) || result.FilesSeen != len(want) || result.totalFiles != len(want) || preview.Adds+preview.Unchanged != len(want) {
			t.Fatalf("library has %q after %d of %d files, preview = %+v; want %q", live, result.FilesSeen, result.totalFiles, preview, want)
		}
	}
	scan("camera.mp4", "far-ctime.mp4", "no-ctime.mp4", "old-change.mp4")
	// The next scan after the clock has passed the change takes the rest,
	// though nothing touched the files.
	clock = minute.Add(stabilityWindow)
	now = func() time.Time { return clock }
	scan("camera.mp4", "far-ctime.mp4", "new-change.mp4", "no-ctime.mp4", "old-change.mp4", "share.mp4")
}

// A copy onto a share whose clock is a minute ahead pauses between writes for
// longer than futureMtimeStabilityWait. It is not imported in part.
func TestScanLeavesOutAFileGrowingOnAShareWithAFastClock(t *testing.T) {
	root := t.TempDir()
	clock := time.Now()
	stubNow(t, clock)
	now = func() time.Time { return clock }
	changed := map[string]time.Time{}
	stubChangeTimes(t, changed)
	path := writeScanFile(t, root, "share.mp4", []byte("part"))
	st := storetest.Open(t)
	scan := func(want int) {
		t.Helper()
		result, err := Scan(context.Background(), st, nil, nil, nil, nil, nil, Request{LibraryID: "library-local", Root: root})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Files) != want {
			t.Fatalf("imported %+v, want %d files", result.Files, want)
		}
	}
	for size := int64(5); size < 8; size++ {
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
		changed["share.mp4"] = clock.Add(time.Minute)
		setFileTime(t, path, changed["share.mp4"])
		scan(0)
		clock = clock.Add(400 * time.Millisecond)
	}
	clock = changed["share.mp4"].Add(stabilityWindow)
	scan(1)
}
