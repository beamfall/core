package scan

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestStillVersionLabels(t *testing.T) {
	for _, tc := range []struct {
		paths []string
		want  []string
	}{
		{[]string{"d/IMG_1.CR2", "d/IMG_1.JPG"}, []string{"raw", ""}},
		{[]string{"d/IMG_1.arw", "d/img_1.HEIC"}, []string{"raw", ""}},
		{[]string{"d/IMG_1.CR2", "d/IMG_1.DNG", "d/IMG_1.jpeg"}, []string{"raw-cr2", "raw-dng", ""}},
		{[]string{"d/IMG_1.HEIC", "d/IMG_1.JPG"}, nil},
		{[]string{"d/IMG_1.HEIC", "d/IMG_1.JPG", "d/IMG_1.NEF"}, nil},
		{[]string{"d/IMG_1.CR2", "d/IMG_1.DNG"}, nil},
		{[]string{"d/IMG_1.GIF", "d/IMG_1.CR2"}, nil},
	} {
		got, ok := stillVersionLabels(tc.paths)
		if ok != (tc.want != nil) || !slices.Equal(got, tc.want) {
			t.Fatalf("stillVersionLabels(%v) = %q, %v; want %q", tc.paths, got, ok, tc.want)
		}
	}
}

type emptyLocalExtractor struct{}

// derivedPaths records the base name of every file a scan derives from.
type derivedPaths struct {
	mu    sync.Mutex
	paths []string
}

func (d *derivedPaths) DeriveImage(_ context.Context, _ store.MediaID, path, _ string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.paths = append(d.paths, filepath.Base(filepath.Dir(path))+"/"+filepath.Base(path))
	return nil
}

func (d *derivedPaths) take() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.paths
	d.paths = nil
	slices.Sort(out)
	return out
}

func (emptyLocalExtractor) ExtractLocal(context.Context, string, string, string) (LocalMetadata, error) {
	return LocalMetadata{}, nil
}

// fileSlots maps each live file of library, by path below root, to its Media
// and Version label.
func fileSlots(t *testing.T, st *store.Store, library store.LibraryID, root string) map[string][2]string {
	t.Helper()
	files, err := st.MediaFilesForLibrary(context.Background(), library)
	if err != nil {
		t.Fatal(err)
	}
	slots := map[string][2]string{}
	for _, f := range files {
		rel, err := filepath.Rel(root, f.Path)
		if err != nil {
			t.Fatal(err)
		}
		slots[filepath.ToSlash(rel)] = [2]string{string(f.MediaID), f.VersionLabel}
	}
	return slots
}

// TestScanGroupsSensorStillWithProcessedStill is the CORE-4204 scan
// acceptance: a RAW+JPEG and a RAW+HEIC capture each become one Media with the
// processed still as the default Version, same-named files in other
// directories stay apart, a rescan changes nothing (in a Library with local
// extractors too, whose standalone reconcile must keep the grouping), and
// removing one file leaves a single-Version Media.
func TestScanGroupsSensorStillWithProcessedStill(t *testing.T) {
	for _, withExtractor := range []bool{false, true} {
		ctx := t.Context()
		root := t.TempDir()
		st := storetest.Open(t)
		library, identifier := imageRuleLibrary(t, st, []store.MediaClass{store.MediaClassImage})
		var extractors map[string][]LocalExtractor
		if withExtractor {
			extractors = map[string][]LocalExtractor{imageRuleFixturePlugin: {emptyLocalExtractor{}}}
		}
		for _, name := range []string{"jpeg/IMG_0001.JPG", "jpeg/IMG_0001.CR2", "heic/IMG_0002.HEIC", "heic/IMG_0002.ARW", "solo/IMG_0001.CR2", "other/IMG_0001.JPG"} {
			writeScanFile(t, root, name, []byte("still "+name))
		}
		deriver := &derivedPaths{}
		runScan := func() map[string][2]string {
			t.Helper()
			if _, err := ScanWithWorkerGovernor(ctx, st, nil, nil, nil, nil, identifier, extractors, nil, fixedGovernor(2), Request{LibraryID: library, Root: root}, deriver); err != nil {
				t.Fatalf("extractor=%v scan: %v", withExtractor, err)
			}
			return fileSlots(t, st, library, root)
		}
		first := runScan()
		deriver.take()
		for _, pair := range [][2]string{{"jpeg/IMG_0001.JPG", "jpeg/IMG_0001.CR2"}, {"heic/IMG_0002.HEIC", "heic/IMG_0002.ARW"}} {
			processed, sensor := first[pair[0]], first[pair[1]]
			if processed[0] != sensor[0] || processed[1] != "" || sensor[1] != "raw" {
				t.Fatalf("extractor=%v %v slots = %v, %v", withExtractor, pair, processed, sensor)
			}
		}
		if ids := []string{first["solo/IMG_0001.CR2"][0], first["other/IMG_0001.JPG"][0], first["jpeg/IMG_0001.JPG"][0]}; ids[0] == ids[1] || ids[0] == ids[2] || ids[1] == ids[2] ||
			first["solo/IMG_0001.CR2"][1] != "" || first["other/IMG_0001.JPG"][1] != "" {
			t.Fatalf("extractor=%v other directories grouped: %v", withExtractor, first)
		}
		all := store.LibraryFilter{Revealed: true, AllLibraries: true}
		trashed, err := st.TrashedMediaList(ctx, all)
		if err != nil {
			t.Fatal(err)
		}
		if again := runScan(); !maps.Equal(again, first) {
			t.Fatalf("extractor=%v rescan moved files:\nfirst %v\nagain %v", withExtractor, first, again)
		}
		if after, err := st.TrashedMediaList(ctx, all); err != nil || len(after) != len(trashed) {
			t.Fatalf("extractor=%v rescan trashed %d more Media (err %v)", withExtractor, len(after)-len(trashed), err)
		}
		// Only default Versions are derived from once grouped.
		if got, want := deriver.take(), []string{"heic/IMG_0002.HEIC", "jpeg/IMG_0001.JPG", "other/IMG_0001.JPG", "solo/IMG_0001.CR2"}; !slices.Equal(got, want) {
			t.Fatalf("extractor=%v rescan derived %v, want %v", withExtractor, got, want)
		}

		if err := os.Remove(filepath.Join(root, "jpeg/IMG_0001.JPG")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(root, "heic/IMG_0002.ARW")); err != nil {
			t.Fatal(err)
		}
		removed := runScan()
		if got := removed["jpeg/IMG_0001.CR2"]; got != first["jpeg/IMG_0001.CR2"] {
			t.Fatalf("extractor=%v sensor file after its JPEG went: %v, want %v", withExtractor, got, first["jpeg/IMG_0001.CR2"])
		}
		if got := removed["heic/IMG_0002.HEIC"]; got != first["heic/IMG_0002.HEIC"] {
			t.Fatalf("extractor=%v HEIC after its sensor file went: %v", withExtractor, got)
		}
		for _, rel := range []string{"jpeg/IMG_0001.CR2", "heic/IMG_0002.HEIC"} {
			files, err := st.MediaFilesForMedia(ctx, store.MediaID(removed[rel][0]), all)
			if err != nil || len(files) != 1 {
				t.Fatalf("extractor=%v %s Media files = %+v, err %v", withExtractor, rel, files, err)
			}
		}
	}
}
