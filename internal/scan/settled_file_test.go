package scan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func setFileTime(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// stubChangeTimes sets the ctime that a scan reads for each file by name; a zero
// time is a file system without one. Other files keep theirs.
func stubChangeTimes(t *testing.T, changed map[string]time.Time) {
	t.Helper()
	previous := walkedIdentity
	walkedIdentity = func(path string, info fs.FileInfo) store.FileIdentity {
		identity := previous(path, info)
		if at, ok := changed[filepath.Base(path)]; ok {
			identity.CtimeNS = 0
			if !at.IsZero() {
				identity.CtimeNS = at.UnixNano()
			}
		}
		return identity
	}
	t.Cleanup(func() { walkedIdentity = previous })
}

// The preview and the scan take the same files: a settled one with a future
// time counts, one that is still being written does not, and a catalogued one
// that is being written is not missing.
func TestPreviewTakesTheFilesThatTheScanTakes(t *testing.T) {
	previous := futureMtimeStabilityWait
	futureMtimeStabilityWait = 10 * time.Millisecond
	// The clip is still being written, so waiting does not settle it.
	sleep := settleSleep
	settleSleep = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() { futureMtimeStabilityWait, settleSleep = previous, sleep })
	root, st, paths := seedScannedLibrary(t, 2)
	ctx, future := context.Background(), time.Now().Add(2*time.Hour)
	settled := writeScanFile(t, root, "future.mp4", []byte("done"))
	setFileTime(t, settled, future)
	growing := writeScanFile(t, root, "growing.mp4", []byte("part"))
	setFileTime(t, growing, future)
	setFileTime(t, paths[0], future)
	setFileTime(t, paths[1], time.Now())
	stubChangeTimes(t, map[string]time.Time{
		filepath.Base(settled): {}, filepath.Base(growing): {}, filepath.Base(paths[0]): time.Now().Add(-time.Hour),
	})
	stubbed := walkedIdentity
	// Writes to one file go on while the walk watches it.
	walkedIdentity = func(path string, info fs.FileInfo) store.FileIdentity {
		if path == growing {
			if err := os.Truncate(growing, info.Size()+1); err != nil {
				t.Error(err)
			}
			setFileTime(t, growing, future)
		}
		return stubbed(path, info)
	}

	preview, err := PreviewRoots(ctx, st, "library-local", []string{root}, 0, ImagesBesideMedia)
	if err != nil {
		t.Fatal(err)
	}
	result, err := Scan(ctx, st, nil, nil, nil, nil, nil, Request{LibraryID: "library-local", Root: root})
	if err != nil {
		t.Fatal(err)
	}
	live := liveScanPaths(t, st)
	if len(live) != 3 || result.FilesSeen != 2 {
		t.Fatalf("the scan took %d files and left %q, want 2 and 3", result.FilesSeen, live)
	}
	if preview.Adds != 1 || preview.Adds+preview.Updates+preview.Unchanged != result.FilesSeen || preview.Missing != 0 || !slices.Contains(preview.Changes, PreviewChange{Kind: PreviewChangeAdd, Path: settled}) {
		t.Fatalf("preview = %+v, want the 2 files of the scan and nothing missing", preview)
	}

	total := int64(0)
	job := func(_ jobCheckpoint, progress store.JobProgress) error {
		total = progress.Total
		return jobs.ErrYielded
	}
	_, err = scanFromCheckpoint(ctx, st, nil, nil, nil, nil, nil, nil, nil, fixedGovernor(1), nil, Request{LibraryID: "library-local", Root: root}, jobCheckpoint{}, time.Now().UTC(), job)
	if !errors.Is(err, jobs.ErrYielded) || total < 2 {
		t.Fatalf("job total = %d, %v; want the files with a future time counted", total, err)
	}
}

func TestLocalArtworkWithAFutureTimeIsUsed(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, "Clip/Clip.mkv", []byte("video bytes"))
	setFileTime(t, writeScanFile(t, root, "Clip/poster.jpg", jpegBytes("poster")), time.Now().Add(2*time.Hour))
	stubChangeTimes(t, map[string]time.Time{"poster.jpg": time.Now().Add(-time.Hour)})
	st := storetest.Open(t)
	svc := artwork.NewService(st, &copyingArtworkTools{}, t.TempDir())
	id := mediaIDForPath(t, scanWithArtwork(t, st, root, nil, svc), "Clip.mkv")
	if got := slotBytes(t, svc.ArtworkPath(id, artwork.SlotPoster)); got != string(jpegBytes("poster")) {
		t.Fatalf("poster = %q, want poster.jpg", got)
	}
}
