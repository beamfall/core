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

// TestScanAndEstimateIndexIncomingFolder: the Library's .incoming folder is
// scanned both as the walk root (an ingest-armed scan) and from a full-library
// walk, at the root or nested, while other dot directories stay skipped.
func TestScanAndEstimateIndexIncomingFolder(t *testing.T) {
	lib := t.TempDir()
	writeScanFile(t, lib, ".incoming/Pack/ep1.mp4", []byte("incoming video"))
	writeScanFile(t, lib, "Shows/.incoming/ep2.mp4", []byte("nested incoming video"))
	writeScanFile(t, lib, ".git/hooks.mp4", []byte("git video"))
	writeScanFile(t, lib, ".Trash-1000/gone.mp4", []byte("trash video"))
	writeScanFile(t, lib, "@eaDir/thumb.mp4", []byte("nas"))

	for _, tc := range []struct {
		name string
		root string
		want int
	}{
		{name: "incoming as walk root", root: filepath.Join(lib, ".incoming"), want: 1},
		{name: "full library", root: lib, want: 2},
	} {
		for _, workers := range []struct {
			name string
			gov  WorkerGovernor
		}{{name: "sequential"}, {name: "worker pool", gov: fixedGovernor(4)}} {
			t.Run(tc.name+"/"+workers.name, func(t *testing.T) {
				estimate, err := EstimateRoots(context.Background(), []string{tc.root}, ImagesBesideMedia)
				if err != nil {
					t.Fatalf("EstimateRoots: %v", err)
				}
				st := storetest.Open(t)
				result, err := ScanWithWorkerGovernor(context.Background(), st, nil, nil, nil, nil, nil, nil, nil, workers.gov, Request{
					LibraryID: "library-local",
					Root:      tc.root,
				})
				if err != nil {
					t.Fatalf("ScanWithWorkerGovernor: %v", err)
				}
				if result.FilesSeen != tc.want || result.MediaImported != tc.want {
					t.Fatalf("scan = %d Media / %d files, want %d", result.MediaImported, result.FilesSeen, tc.want)
				}
				if estimate.EstimatedFiles != tc.want {
					t.Fatalf("estimate = %d files, want %d", estimate.EstimatedFiles, tc.want)
				}
			})
		}
	}
}
