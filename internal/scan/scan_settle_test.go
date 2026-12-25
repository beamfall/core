package scan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
	if len(result.Files) != 2 || filepath.Base(result.Files[0].Path) != "ahead.mp4" || filepath.Base(result.Files[1].Path) != "finished.mp4" {
		t.Fatalf("imported %+v, want ahead.mp4 and finished.mp4", result.Files)
	}
	if result.totalFiles != 2 || result.FilesSeen != 2 {
		t.Fatalf("progress = %d of %d files, want 2 of 2", result.FilesSeen, result.totalFiles)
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

// A file dated ahead of the clock is imported, however far: its date is wrong,
// not recent. TestPreviewTakesTheFilesThatTheScanTakes leaves out one that still grows.
func TestScanImportsAFileDatedInTheFuture(t *testing.T) {
	root := t.TempDir()
	clock := time.Now()
	stubNow(t, clock)
	for name, at := range map[string]time.Time{
		"camera.mp4": clock.AddDate(10, 0, 0),
		"share.mp4":  clock.Add(time.Minute),
	} {
		if err := os.Chtimes(writeScanFile(t, root, name, []byte(name)), at, at); err != nil {
			t.Fatal(err)
		}
	}
	st := storetest.Open(t)
	// The preview plans what the scan then does.
	if preview, err := PreviewRoots(context.Background(), st, "library-local", []string{root}, 10, ImagesBesideMedia); err != nil || preview.Adds != 2 {
		t.Fatalf("preview = %+v, %v, want two adds", preview, err)
	}
	result, err := Scan(context.Background(), st, nil, nil, nil, nil, nil, Request{LibraryID: "library-local", Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 2 {
		t.Fatalf("imported %+v, want both files", result.Files)
	}
}
