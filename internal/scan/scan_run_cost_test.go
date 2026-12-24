package scan

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestResumedScanLeavesStandaloneReconcileToTheFirstRun: the reconcile reads
// the whole Library, so only a scan's first job run does it. Repeating it on
// every 100-file run makes a scan quadratic in Library size.
func TestResumedScanLeavesStandaloneReconcileToTheFirstRun(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	for _, name := range []string{"roll-pt1.mov", "roll-pt2.mov"} {
		writeScanFile(t, root, name, []byte("grouped clip "+name))
	}
	st := storetest.Open(t)
	libraryID, resolver := imageRuleLibrary(t, st, []store.MediaClass{store.MediaClassImage, store.MediaClassVideo})
	req := Request{LibraryID: libraryID, Root: root}
	prober := &countingProber{probe: ffmpeg.Probe{Container: "mov", VideoCodec: "hevc", DurationSeconds: 11, HasVideo: true}}
	parsers := map[string]FilenameParser{imageRuleFixturePlugin: groupableCameraParser{}}
	started := time.Now()
	run := func(extractors map[string][]LocalExtractor, checkpoint jobCheckpoint) int {
		t.Helper()
		if _, err := scanFromCheckpoint(ctx, st, prober, nil, parsers, nil, resolver, extractors, nil, fixedGovernor(1), nil, req, checkpoint, started, nil); err != nil {
			t.Fatal(err)
		}
		files, err := st.MediaFilesForLibrary(ctx, libraryID)
		if err != nil {
			t.Fatal(err)
		}
		media := map[store.MediaID]struct{}{}
		for _, file := range files {
			media[file.MediaID] = struct{}{}
		}
		return len(media)
	}
	extractors := map[string][]LocalExtractor{imageRuleFixturePlugin: {&richLocalExtractor{}}}
	if got := run(nil, jobCheckpoint{}); got != 1 {
		t.Fatalf("scan without extractors made %d Media, want the 2 parts grouped as 1", got)
	}
	resumed := jobCheckpoint{Stage: "scanning", LastPath: filepath.Join(root, "roll-pt2.mov"), FilesSeen: 2, TotalFiles: 2}
	if got := run(extractors, resumed); got != 1 {
		t.Fatalf("resumed run left %d Media, want the reconcile skipped", got)
	}
	if got := run(extractors, jobCheckpoint{}); got != 2 {
		t.Fatalf("next scan left %d Media, want the parts split into 2", got)
	}
}

// TestOwedHydrationSurvivesItsOwnMarker: files of one Media share its marker,
// so once the run finds the Media owed hydration, writing the marker for one
// file must not make the next look hydrated.
func TestOwedHydrationSurvivesItsOwnMarker(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	writeScanFile(t, root, "track.mkv", []byte("track"))
	st := storetest.Open(t)
	req := Request{LibraryID: "library-local", Root: root}
	result, err := Scan(ctx, st, nil, nil, nil, nil, nil, req)
	if err != nil || len(result.Files) != 1 {
		t.Fatalf("scan = %+v, %v", result, err)
	}
	id := result.Files[0].MediaID
	newState := func() *scanWalkState {
		return &scanWalkState{st: st, req: req, hydrationBackfill: true, metadataCapability: MetadataHydrationCapability{
			MediaClasses: []store.MediaClass{store.MediaClassVideo}, MarkerField: "hydrated",
		}}
	}
	run := newState()
	if run.owesHydration(id) {
		t.Fatal("Media is owed hydration before the run resolved it")
	}
	for _, step := range []string{"first file", "second file"} {
		if owed, err := run.resolveOwedHydration(ctx, id); err != nil || !owed || !run.owesHydration("", id) {
			t.Fatalf("%s: owed = %v, %v; want the Media owed hydration", step, owed, err)
		}
		if err := st.InsertMediaFieldsIfAbsent(ctx, id, []store.MediaField{{Name: "hydrated", Type: store.EntityFieldFlag, Flag: true}}); err != nil {
			t.Fatal(err)
		}
	}
	if owed, err := newState().resolveOwedHydration(ctx, id); err != nil || owed {
		t.Fatalf("next run: owed = %v, %v; want the marker honoured", owed, err)
	}
}

// scanProbedBy rescans a scanVersionLibrary with one worker, so each file is
// imported before the next is filled, and returns the paths it probed.
func scanProbedBy(t *testing.T, st *store.Store, req Request, probe ffmpeg.Probe) ([]string, Result) {
	t.Helper()
	prober := &recordingProber{probe: probe}
	parsers := map[string]FilenameParser{"titled": labelledTitleParser{}}
	result, err := scanFromCheckpoint(t.Context(), st, prober, nil, parsers, nil, nil, nil, nil, fixedGovernor(1), nil, req, jobCheckpoint{}, time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(prober.paths)
	return prober.paths, result
}

type recordingProber struct {
	probe ffmpeg.Probe
	mu    sync.Mutex
	paths []string
}

func (p *recordingProber) Probe(_ context.Context, path string) (ffmpeg.Probe, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.paths = append(p.paths, path)
	return p.probe, nil
}

func versionProbe(seconds int) ffmpeg.Probe {
	return ffmpeg.Probe{Container: "matroska", VideoCodec: "h264", DurationSeconds: seconds, HasVideo: true,
		Streams: []ffmpeg.ProbeStream{{Index: 0, Type: "video", Codec: "h264"}}}
}

// TestRescanProbesEveryVersionOfADurationlessMedia: the first Version's import
// fills the duration both share, and the other Version must still be probed or
// its streams stay unknown for good.
func TestRescanProbesEveryVersionOfADurationlessMedia(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		joinsLater, streamsStored bool
	}{
		{name: "both catalogued"},
		{name: "one joins later", joinsLater: true},
		{name: "streams already stored", streamsStored: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			first, second := "Night Harbor (2004)/Night Harbor (2004) - 1080p.mkv", "Night Harbor (2004)/Night Harbor (2004) - 4K.mkv"
			var want []string
			if !tc.joinsLater {
				want = append(want, writeScanFile(t, root, first, []byte("harbor 1080p")))
			}
			want = append(want, writeScanFile(t, root, second, []byte("harbor 4k")))
			st := storetest.Open(t)
			libraryID, _ := scanVersionLibrary(t, st, root)
			req := Request{LibraryID: libraryID, Root: root}
			if tc.joinsLater {
				want = append(want, writeScanFile(t, root, first, []byte("harbor 1080p")))
			}
			if tc.streamsStored {
				scanProbedBy(t, st, req, versionProbe(0))
			}
			slices.Sort(want)
			for scan, want := range [][]string{want, nil} {
				probed, result := scanProbedBy(t, st, req, versionProbe(60))
				got := mediaVersions(t, st, libraryID, result)
				if len(got) != 2 || got[filepath.Base(first)][0] != got[filepath.Base(second)][0] {
					t.Fatalf("Versions = %v, want 2 of one Media", got)
				}
				if !slices.Equal(probed, want) {
					t.Fatalf("scan %d probed %v, want %v", scan+1, probed, want)
				}
			}
		})
	}
}

// partsProber probes tagged audio parts, of which only the named one yields no
// streams, and records the paths probed.
type partsProber struct {
	recordingProber
	tags       taggedPartsProber
	streamless string
}

func (p *partsProber) Probe(ctx context.Context, path string) (ffmpeg.Probe, error) {
	if _, err := p.recordingProber.Probe(ctx, path); err != nil {
		return ffmpeg.Probe{}, err
	}
	probe, err := p.tags.Probe(ctx, path)
	if filepath.Base(path) != p.streamless {
		probe.Streams = []ffmpeg.ProbeStream{{Index: 0, Type: "audio", Codec: "mp3"}}
	}
	return probe, err
}

// TestRescanLeavesStreamlessPartAlone: a first part that yields no streams is
// not an unprobed Version, so an unchanged group is not probed again (CORE-5037).
func TestRescanLeavesStreamlessPartAlone(t *testing.T) {
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			root := t.TempDir()
			_, parts := writePartsFolder(t, root)
			prober := &partsProber{tags: taggedPartsProber{}, streamless: filepath.Base(parts[0])}
			for i, part := range parts {
				prober.tags[filepath.Base(part)] = map[string]string{"album": "Synthetic Tale", "track": fmt.Sprintf("%d/3", i+1)}
			}
			st := storetest.Open(t)
			req := Request{LibraryID: partsLibrary(t, st), Root: root}
			parsers := map[string]FilenameParser{"parts": taggedPartsParser{}}
			for scan := range 3 {
				prober.paths = nil
				if _, err := ScanWithWorkerGovernor(t.Context(), st, prober, nil, parsers, nil, nil, nil, nil, fixedGovernor(workers), req); err != nil {
					t.Fatal(err)
				}
				// The first scan probes each part for the folder and again to import
				// it; an unchanged group reuses the folder probes of that scan.
				want := 0
				if scan == 0 {
					want = 2 * len(parts)
				}
				if len(prober.paths) != want {
					t.Fatalf("scan %d made %d probes, want %d", scan+1, len(prober.paths), want)
				}
			}
			var names []string
			for _, part := range parts {
				names = append(names, filepath.Base(part))
			}
			assertPartGroupWhole(t, st, req.LibraryID, names)
		})
	}
}

// TestRescanSettlesLegacyParserFieldsFromEachVersion: one Version's parse
// settles the fields for the Media, and the other Version is still owed its
// own. A byte-identical copy is not: its path's parse would replace the
// original's (CORE-2554).
func TestRescanSettlesLegacyParserFieldsFromEachVersion(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	want := []string{
		writeScanFile(t, root, "Night Harbor (2004)/Night Harbor (2004) - 1080p.mkv", []byte("harbor 1080p")),
		writeScanFile(t, root, "Night Harbor (2004)/Night Harbor (2004) - 4K.mkv", []byte("harbor 4k")),
	}
	copied := writeScanFile(t, root, "Zz Copies/Night Harbor (2004) - 1080p.mkv", []byte("harbor 1080p"))
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	libraryID, _ := scanVersionLibrary(t, st, root)
	req := Request{LibraryID: libraryID, Root: root}
	scanProbedBy(t, st, req, versionProbe(60))
	if stored, err := st.MediaFileFingerprintInLibrary(ctx, libraryID, copied); err != nil || !stored.FromCopy {
		t.Fatalf("copy = %+v, %v; want it recorded as a copy", stored, err)
	}
	db := storetest.OpenSQLiteDB(t)
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "ATTACH DATABASE ? AS fixture", filepath.Join(dataDir, "db", "catalog.db")); err != nil {
		t.Fatal(err)
	}
	// 2 marks a class written before parser ownership was recorded.
	marked, err := db.ExecContext(ctx, "UPDATE fixture.media_field_provenance SET parser_owned = 2 WHERE field = 'class'")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := marked.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("marked %d legacy classes (%v), want the one Media's", n, err)
	}
	for scan, want := range [][]string{want, nil} {
		if probed, _ := scanProbedBy(t, st, req, versionProbe(60)); !slices.Equal(probed, want) {
			t.Fatalf("scan %d probed %v, want %v", scan+1, probed, want)
		}
	}
}

// TestCatalogLookupFailureEndsScan: a failed read of what an unchanged file
// lacks says nothing about the file, so the scan must not skip it as unreadable.
func TestCatalogLookupFailureEndsScan(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	writeScanFile(t, root, "clip.mkv", []byte("clip"))
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	req := Request{LibraryID: "library-local", Root: root}
	if _, err := Scan(ctx, st, nil, nil, nil, nil, nil, req); err != nil {
		t.Fatal(err)
	}
	db := storetest.OpenSQLiteDB(t)
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "ATTACH DATABASE ? AS fixture", filepath.Join(dataDir, "db", "catalog.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "DROP TABLE fixture.media_field_provenance"); err != nil {
		t.Fatal(err)
	}
	if _, err := Scan(ctx, st, nil, nil, nil, nil, nil, req); !errors.Is(err, errCatalogLookup) {
		t.Fatalf("scan over a broken catalog = %v, want errCatalogLookup", err)
	}
}
