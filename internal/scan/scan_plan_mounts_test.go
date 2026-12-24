package scan

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store"
)

// TestPlanAndScanReadTheSameMounts: file plans refuse a drive's empty mount
// point exactly while scans keep the drive's files listed, whether or not a
// finished scan completed its record (CORE-5042, CORE-5048).
func TestPlanAndScanReadTheSameMounts(t *testing.T) {
	for _, finished := range []bool{true, false} {
		name := map[bool]string{true: "finished record", false: "old or unfinished record"}[finished]
		t.Run(name, func(t *testing.T) {
			f := newManagedFixture(t)
			// Plans compare paths with symlinks resolved, and look at real mounts.
			root, err := filepath.EvalSymlinks(f.root)
			if err != nil {
				t.Fatal(err)
			}
			f.root, f.req.Root = root, root
			if err := f.st.SetLibraryRoots(t.Context(), f.req.LibraryID, []string{root}); err != nil {
				t.Fatal(err)
			}
			wantPlan := func(refused bool) {
				t.Helper()
				_, err := f.st.FilePlanPreview(t.Context(), store.FilePlanRequest{
					LibraryID: f.req.LibraryID, Kind: store.FilePlanMove,
					Paths: []string{f.path("Lantern.mkv")}, DestinationFolder: f.path("nas"),
				}, nil, store.LibraryFilter{AllLibraries: true})
				if got := err != nil && strings.Contains(err.Error(), "drive is not available"); got != refused || !refused && err != nil {
					t.Fatalf("plan error = %v, want refused = %t", err, refused)
				}
			}
			f.mount("nas", fakeDrive{device: 7001, filesystem: drive})
			f.write("Lantern.mkv", "nas/Harbor.mkv", "nas/Quarry.mkv")
			f.scan()
			if _, err := f.st.UpdateLibraryScanMounts(t.Context(), f.req.LibraryID, func(mounts map[string]store.ScanMount) {
				record, ok := mounts[f.path("nas")]
				if !ok || !record.Scanned {
					t.Errorf("record after a finished scan = %+v, %t", record, ok)
				}
				record.Scanned = finished // left out of the record when false, as before it existed
				mounts[f.path("nas")] = record
			}); err != nil {
				t.Fatal(err)
			}

			f.unmount("nas")
			wantPlan(true)
			f.scan()
			f.wantPresent("Lantern.mkv", "nas/Harbor.mkv", "nas/Quarry.mkv")
			wantPlan(true)

			// Its files are put into the folder itself, so a scan drops the record.
			f.write("nas/Harbor.mkv", "nas/Quarry.mkv")
			f.scan()
			f.wantMounts(map[string]string{})
			f.wantPresent("Lantern.mkv", "nas/Harbor.mkv", "nas/Quarry.mkv")
			wantPlan(false)
		})
	}
}
