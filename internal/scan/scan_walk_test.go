package scan

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/store/storetest"
)

func TestScanAndEstimateSkipHiddenSidecarDirectories(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, "movie.mp4", []byte("video bytes"))
	writeScanFile(t, root, ".HomeTheater/Backdrops/artwork.jpg", []byte("derived artwork"))
	writeScanFile(t, root, "@eaDir/thumbnail.jpg", []byte("NAS thumbnail"))
	writeScanFile(t, root, ".hidden/nested.mp4", []byte("hidden video"))

	estimate, err := EstimateRoots(context.Background(), []string{root}, ImagesBesideMedia)
	if err != nil {
		t.Fatalf("EstimateRoots: %v", err)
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
			if result.MediaImported != 1 || result.FilesSeen != 1 {
				t.Fatalf("scan result = %d Media / %d files, want 1/1", result.MediaImported, result.FilesSeen)
			}
			if len(result.Files) != 1 || filepath.Base(result.Files[0].Path) != "movie.mp4" {
				t.Fatalf("imported files = %#v, want movie.mp4 only", result.Files)
			}
			if estimate.EstimatedFiles != result.FilesSeen {
				t.Fatalf("estimate = %d files, scan = %d", estimate.EstimatedFiles, result.FilesSeen)
			}
		})
	}
}

func TestScanAndEstimateIndexIncomingFolder(t *testing.T) {
	for _, tc := range []struct {
		name     string
		want     int
		scanRoot func(root string) string
	}{
		{name: "root is .incoming", want: 1, scanRoot: func(root string) string { return filepath.Join(root, ".incoming") }},
		{name: "library root descends into .incoming", want: 2, scanRoot: func(root string) string { return root }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeScanFile(t, root, "movie.mp4", []byte("video bytes"))
			writeScanFile(t, root, ".incoming/import.mp4", []byte("imported bytes"))
			writeScanFile(t, root, ".incoming/.git/x.mp4", []byte("still hidden"))
			writeScanFile(t, root, ".git/y.mp4", []byte("hidden"))
			writeScanFile(t, root, ".Trash-1000/z.mp4", []byte("hidden"))
			scanRoot := tc.scanRoot(root)
			estimate, err := EstimateRoots(context.Background(), []string{scanRoot}, ImagesBesideMedia)
			if err != nil {
				t.Fatalf("EstimateRoots: %v", err)
			}
			for _, workers := range []WorkerGovernor{nil, fixedGovernor(4)} {
				result, err := ScanWithWorkerGovernor(context.Background(), storetest.Open(t), nil, nil, nil, nil, nil, nil, nil, workers, Request{LibraryID: "library-local", Root: scanRoot})
				if err != nil {
					t.Fatalf("scan: %v", err)
				}
				if result.FilesSeen != tc.want || result.MediaImported != tc.want || estimate.EstimatedFiles != tc.want {
					t.Fatalf("seen/imported/estimate = %d/%d/%d, want %d", result.FilesSeen, result.MediaImported, estimate.EstimatedFiles, tc.want)
				}
			}
		})
	}
}
