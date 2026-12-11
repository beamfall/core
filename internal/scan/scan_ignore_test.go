package scan

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/store/storetest"
)

// CORE-0364: a .nomedia or .ignore marker drops its folder's subtree and a
// .beamfallignore glob drops what it matches, in the scan, the worker pool,
// the first-scan estimate and the rescan preview alike.
func TestScanEstimateAndPreviewHonourIgnoreMarkers(t *testing.T) {
	root := t.TempDir()
	keep := writeScanFile(t, root, "Films/Kept.mp4", []byte("kept video"))
	writeScanFile(t, root, "Films/Kept.mp4.part", []byte("partial download"))
	writeScanFile(t, root, "Private/.nomedia", nil)
	writeScanFile(t, root, "Private/Clip.mp4", []byte("private video"))
	writeScanFile(t, root, "Private/Deeper/Clip2.mp4", []byte("private nested video"))
	writeScanFile(t, root, "Emby/.ignore", nil)
	writeScanFile(t, root, "Emby/Clip3.mp4", []byte("emby-ignored video"))
	writeScanFile(t, root, ".beamfallignore", []byte("*.part\nScratch/\n"))
	writeScanFile(t, root, "Films/Scratch/Draft.mp4", []byte("draft cut"))

	estimate, err := EstimateRoots(context.Background(), []string{root}, ImagesBesideMedia)
	if err != nil {
		t.Fatalf("EstimateRoots: %v", err)
	}
	if estimate.EstimatedFiles != 1 {
		t.Fatalf("estimate = %d files, want 1", estimate.EstimatedFiles)
	}

	preview, err := PreviewRoots(context.Background(), storetest.Open(t), "library-local", []string{root}, 0, ImagesBesideMedia)
	if err != nil {
		t.Fatalf("PreviewRoots: %v", err)
	}
	if want := []PreviewChange{{Kind: PreviewChangeAdd, Path: keep}}; !slices.Equal(preview.Changes, want) {
		t.Fatalf("preview changes = %+v, want %+v", preview.Changes, want)
	}

	for _, tc := range []struct {
		name    string
		workers WorkerGovernor
	}{
		{name: "sequential"},
		{name: "worker pool", workers: fixedGovernor(4)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := storetest.Open(t)
			result, err := ScanWithWorkerGovernor(context.Background(), st, nil, nil, nil, nil, nil, nil, nil, tc.workers, Request{
				LibraryID: "library-local",
				Root:      root,
			})
			if err != nil {
				t.Fatalf("ScanWithWorkerGovernor: %v", err)
			}
			var got []string
			for _, file := range result.Files {
				got = append(got, file.Path)
			}
			if !slices.Equal(got, []string{keep}) || result.FilesSeen != 1 {
				t.Fatalf("scan imported %q (%d seen), want only %s", got, result.FilesSeen, filepath.Base(keep))
			}
		})
	}
}
