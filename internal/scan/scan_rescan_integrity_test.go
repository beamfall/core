package scan

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	audiobook "github.com/beamfall/plugin-audiobook"
)

// openInspectable opens a seeded store whose data directory the test can reach.
func openInspectable(t *testing.T) (*store.Store, string) {
	t.Helper()
	dir := storetest.MigratedDataDir(t)
	return reopenStore(t, dir), dir
}

func reopenStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.OpenOwner(context.Background(), dir, store.Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	storetest.InstallSnapshotSealer(st)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func writeNumberedFiles(t *testing.T, root string, n int) []string {
	t.Helper()
	paths := make([]string, n)
	for i := range paths {
		name := fmt.Sprintf("%02d.mp4", i)
		paths[i] = writeScanFile(t, root, name, []byte(name))
	}
	return paths
}

func seenSince(t *testing.T, st *store.Store, lib store.LibraryID, since time.Time) map[string]bool {
	t.Helper()
	files, err := st.MediaFilesForLibrary(context.Background(), lib)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, file := range files {
		if file.LastSeenAt.UnixMilli() >= since.UnixMilli() {
			seen[file.Path] = true
		}
	}
	return seen
}

func TestScanResumeAfterCancelKeepsUnchangedFilesPresent(t *testing.T) {
	// feature:scan-pipeline
	ctx := context.Background()
	root := t.TempDir()
	writeNumberedFiles(t, root, 60)
	st := storetest.Open(t)
	req := Request{LibraryID: "library-local", Root: root}
	if _, err := Scan(ctx, st, nil, nil, nil, nil, nil, req); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	started := time.Now().UTC()
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	reported := 0
	result, err := scanFromCheckpoint(cancelled, st, nil, nil, nil, nil, nil, nil, nil, fixedGovernor(1), nil, req, jobCheckpoint{}, started, func(jobCheckpoint, store.JobProgress) error {
		if reported++; reported == 15 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || result.interrupted == nil {
		t.Fatalf("cancelled scan: %v", err)
	}
	if _, err := scanFromCheckpoint(ctx, st, nil, nil, nil, nil, nil, nil, nil, fixedGovernor(1), nil, req, *result.interrupted, started, nil); err != nil {
		t.Fatal(err)
	}
	if got := len(seenSince(t, st, req.LibraryID, started)); got != 60 {
		t.Fatalf("files seen by the resumed scan = %d, want 60", got)
	}
}

type observingProber struct{ observe func() }

func (p observingProber) Probe(context.Context, string) (ffmpeg.Probe, error) {
	p.observe()
	return ffmpeg.Probe{HasVideo: true, DurationSeconds: 1}, nil
}

// What a crash leaves behind: the stored checkpoint must cover only files whose
// last-seen time is already stored.
func TestScanJobCheckpointNeverPassesStoredLastSeen(t *testing.T) {
	// feature:scan-pipeline
	ctx := context.Background()
	root := t.TempDir()
	paths := writeNumberedFiles(t, root, 60)
	st := storetest.Open(t)
	req := Request{LibraryID: "library-local", Root: root}
	if _, err := Scan(ctx, st, observingProber{observe: func() {}}, nil, nil, nil, nil, req); err != nil {
		t.Fatal(err)
	}
	writeScanFile(t, root, "zz.mp4", []byte("new"))
	time.Sleep(2 * time.Millisecond)
	job, err := NewJob(JobRequest{LibraryID: req.LibraryID, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	job, err = st.EnqueueJob(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	observed := false
	prober := observingProber{observe: func() {
		observed = true
		current, err := st.Job(ctx, job.ID)
		if err != nil {
			t.Error(err)
			return
		}
		checkpoint, err := checkpointFromJob(current.Checkpoint)
		if err != nil || checkpoint.LastPath == "" {
			t.Errorf("stored checkpoint %q: %v", current.Checkpoint, err)
			return
		}
		seen := seenSince(t, st, req.LibraryID, current.StartedAt)
		for _, path := range paths {
			if path <= checkpoint.LastPath && !seen[path] {
				t.Errorf("checkpoint at %s is ahead of last-seen for %s", filepath.Base(checkpoint.LastPath), filepath.Base(path))
				return
			}
		}
	}}
	registry := jobs.NewRegistry(st, "worker")
	registry.Register(JobKind, Handler(st, prober, nil, nil, nil, nil))
	if _, err := registry.RunOne(ctx, nil, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if !observed {
		t.Fatal("the new file was never probed")
	}
}

func TestScanYieldReportsFailedLastSeenFlush(t *testing.T) {
	// feature:scan-pipeline
	ctx := context.Background()
	root := t.TempDir()
	writeNumberedFiles(t, root, 3)
	st, dir := openInspectable(t)
	req := Request{LibraryID: "library-local", Root: root}
	if _, err := Scan(ctx, st, nil, nil, nil, nil, nil, req); err != nil {
		t.Fatal(err)
	}
	storetest.ExecCatalog(t, dir, `CREATE TRIGGER fail_touch BEFORE UPDATE OF last_seen_at_ms ON media_file BEGIN SELECT RAISE(ABORT, 'touch refused'); END`)
	result, err := scanFromCheckpoint(ctx, st, nil, nil, nil, nil, nil, nil, nil, fixedGovernor(1), nil, req, jobCheckpoint{}, time.Now().UTC(), func(jobCheckpoint, store.JobProgress) error {
		return jobs.ErrYielded
	})
	if err == nil || errors.Is(err, jobs.ErrYielded) || !strings.Contains(err.Error(), "touch refused") || result.interrupted != nil {
		t.Fatalf("yield with a failed flush = %v (interrupted %v), want the store error", err, result.interrupted)
	}
}

// countCatalogWrites logs every Media write and every media_file write other
// than a last-seen touch.
func countCatalogWrites(t *testing.T, dir string) func() (media, files int) {
	t.Helper()
	for _, statement := range []string{
		`CREATE TABLE test_writes(kind TEXT)`,
		`CREATE TRIGGER test_media_update AFTER UPDATE ON media BEGIN INSERT INTO test_writes VALUES ('media'); END`,
		`CREATE TRIGGER test_file_update AFTER UPDATE OF media_id, path, content_fingerprint, part_ordinal, size_bytes, mod_time_ms, missing_at_ms ON media_file BEGIN INSERT INTO test_writes VALUES ('file'); END`,
		`CREATE TRIGGER test_file_insert AFTER INSERT ON media_file BEGIN INSERT INTO test_writes VALUES ('file'); END`,
	} {
		storetest.ExecCatalog(t, dir, statement)
	}
	return func() (media, files int) {
		return storetest.CountCatalog(t, dir, `SELECT COUNT(*) FROM test_writes WHERE kind = 'media'`),
			storetest.CountCatalog(t, dir, `SELECT COUNT(*) FROM test_writes WHERE kind = 'file'`)
	}
}

func TestScanUnchangedMultiPartBookWritesNothing(t *testing.T) {
	// feature:scan-pipeline
	ctx := context.Background()
	root := t.TempDir()
	for i := 1; i <= 5; i++ {
		writeScanFile(t, root, fmt.Sprintf("Writer/Novel/%02d.mp3", i), []byte{byte(i)})
	}
	st, dir := openInspectable(t)
	library, err := st.CreateLibrary(ctx, "Audiobooks", false, audiobook.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	req := Request{LibraryID: library.ID, Root: root}
	parsers := map[string]FilenameParser{audiobook.PluginID: audiobook.New()}
	scan := func() {
		if _, err := Scan(ctx, st, taggedPartsProber{}, nil, parsers, nil, nil, req); err != nil {
			t.Fatal(err)
		}
	}
	scan()
	writes := countCatalogWrites(t, dir)
	time.Sleep(2 * time.Millisecond)
	rescanned := time.Now().UTC()
	scan()
	if media, files := writes(); media != 0 || files != 0 {
		t.Fatalf("unchanged rescan wrote media %d times and media_file %d times, want none", media, files)
	}
	if got := len(seenSince(t, st, library.ID, rescanned)); got != 5 {
		t.Fatalf("parts seen by the rescan = %d, want 5", got)
	}
}

func TestScanUnchangedRescansKeepTaggedBookMetadata(t *testing.T) {
	// feature:scan-pipeline
	ctx := context.Background()
	root := t.TempDir()
	tags := taggedPartsProber{}
	for i := 1; i <= 3; i++ {
		name := fmt.Sprintf("%02d.mp3", i)
		writeScanFile(t, root, "Writer/Folder Name/"+name, []byte{byte(i)})
		tags[name] = map[string]string{"album": "Tagged Title", "artist": "Writer", "narrator": "Julia Whelan", "track": fmt.Sprint(i)}
	}
	st, dir := openInspectable(t)
	library, err := st.CreateLibrary(ctx, "Audiobooks", false, audiobook.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	req := Request{LibraryID: library.ID, Root: root}
	parsers := map[string]FilenameParser{audiobook.PluginID: audiobook.New()}
	filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}}
	check := func(pass string) {
		t.Helper()
		result, err := Scan(ctx, st, tags, nil, parsers, nil, nil, req)
		if err != nil {
			t.Fatal(err)
		}
		media, err := st.Media(ctx, result.Files[0].MediaID, filter)
		if err != nil {
			t.Fatal(err)
		}
		fields, err := st.MediaFields(ctx, media.ID, filter)
		if err != nil {
			t.Fatal(err)
		}
		if narrator := mediaFieldMap(fields)["narrator"].Text; media.Title != "Tagged Title" || narrator != "Julia Whelan" {
			t.Fatalf("%s: title %q narrator %q, want the tagged values", pass, media.Title, narrator)
		}
	}
	check("import")
	check("rescan")
	check("second rescan")
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = reopenStore(t, dir)
	check("rescan after restart")
	check("second rescan after restart")
}

// guestParser mimics a WASM guest whose parse can trap or return bad hints.
type guestParser struct {
	bad     map[string]bool
	onBad   func()
	grouped bool
}

func (p *guestParser) Parse(path string, probe ParseProbe) (ParsedMedia, bool) {
	parsed, ok, _, err := p.ParseWithFields(context.Background(), path, probe, ParseContext{})
	return parsed, ok && err == nil
}

func (p *guestParser) ParseWithFields(_ context.Context, path string, _ ParseProbe, _ ParseContext) (ParsedMedia, bool, []ParsedField, error) {
	name := filepath.Base(path)
	if p.bad[name] {
		if p.onBad != nil {
			p.onBad()
		}
		return ParsedMedia{}, false, nil, errors.New("guest trap")
	}
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	parsed := ParsedMedia{Title: "Parsed " + stem}
	if p.grouped {
		parsed = ParsedMedia{Title: "Book", PartGroup: filepath.Dir(path), Index: int(stem[len(stem)-1] - '0')}
	}
	return parsed, true, nil, nil
}

func TestScanSkipsFileWhoseParseFails(t *testing.T) {
	// feature:scan-pipeline
	for _, grouped := range []bool{false, true} {
		t.Run(fmt.Sprintf("grouped=%v", grouped), func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			paths := []string{
				writeScanFile(t, root, "Book/1.mp3", []byte("one")),
				writeScanFile(t, root, "Book/2.mp3", []byte("two")),
				writeScanFile(t, root, "Book/3.mp3", []byte("three")),
			}
			st := storetest.Open(t)
			lib, err := st.CreateLibrary(ctx, "Guest", false, "guest", "profile-default")
			if err != nil {
				t.Fatal(err)
			}
			parser := &guestParser{grouped: grouped}
			parsers := map[string]FilenameParser{"guest": parser}
			req := Request{LibraryID: lib.ID, Root: root}
			filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{lib.ID}}
			if _, err := Scan(ctx, st, nil, nil, parsers, nil, nil, req); err != nil {
				t.Fatal(err)
			}
			before, err := st.MediaFilesForLibrary(ctx, lib.ID)
			if err != nil || len(before) != 3 {
				t.Fatalf("imported files = %d, %v", len(before), err)
			}
			titles := map[store.MediaID]string{}
			for _, file := range before {
				media, err := st.Media(ctx, file.MediaID, filter)
				if err != nil {
					t.Fatal(err)
				}
				titles[media.ID] = media.Title
			}

			parser.bad = map[string]bool{"2.mp3": true, "4.mp3": true}
			writeScanFile(t, root, "Book/4.mp3", []byte("four"))
			time.Sleep(2 * time.Millisecond)
			rescanned := time.Now().UTC()
			logs := captureScanWarnings(t)
			if _, err := Scan(ctx, st, nil, nil, parsers, nil, nil, req); err != nil {
				t.Fatalf("one bad parse stopped the scan: %v", err)
			}
			if !strings.Contains(logs.String(), "guest trap") {
				t.Fatalf("warnings = %q, want the parse failure", logs.String())
			}
			seen := seenSince(t, st, lib.ID, rescanned)
			for _, path := range paths {
				if !seen[path] {
					t.Errorf("%s was not kept present", filepath.Base(path))
				}
			}
			after, err := st.MediaFilesForLibrary(ctx, lib.ID)
			if err != nil || len(after) != 3 {
				t.Fatalf("files after the bad parse = %d, %v", len(after), err)
			}
			for i, file := range after {
				if file.MediaID != before[i].MediaID || file.PartOrdinal != before[i].PartOrdinal {
					t.Errorf("%s moved: %+v, was %+v", filepath.Base(file.Path), file, before[i])
				}
				media, err := st.Media(ctx, file.MediaID, filter)
				if err != nil || media.Title != titles[media.ID] {
					t.Errorf("title = %q, %v; want %q", media.Title, err, titles[media.ID])
				}
			}

			cancelled, cancel := context.WithCancel(ctx)
			defer cancel()
			parser.onBad = cancel
			if _, err := Scan(cancelled, st, nil, nil, parsers, nil, nil, req); !errors.Is(err, context.Canceled) {
				t.Fatalf("parse failing on cancellation = %v, want context.Canceled", err)
			}
		})
	}
}

// A scan that yields after a skipped part must still know about it when it
// resumes, or the remaining parts import as a group without it.
func TestScanResumeRemembersPartWhoseParseFailed(t *testing.T) {
	// feature:scan-pipeline
	ctx := context.Background()
	root := t.TempDir()
	for _, name := range []string{"1", "2", "3"} {
		writeScanFile(t, root, "Book/"+name+".mp3", []byte(name))
	}
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Guest", false, "guest", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	parser := &guestParser{grouped: true}
	parsers := map[string]FilenameParser{"guest": parser}
	req := Request{LibraryID: lib.ID, Root: root}
	if _, err := Scan(ctx, st, nil, nil, parsers, nil, nil, req); err != nil {
		t.Fatal(err)
	}
	before, err := st.MediaFilesForLibrary(ctx, lib.ID)
	if err != nil || len(before) != 3 {
		t.Fatalf("imported files = %d, %v", len(before), err)
	}

	// The first part now fails, a standalone file follows it (index 0 is no
	// part), and a new part makes the group worth importing again.
	parser.bad = map[string]bool{"1.mp3": true}
	standalone := writeScanFile(t, root, "Book/1a0.mp3", []byte("standalone"))
	writeScanFile(t, root, "Book/4.mp3", []byte("four"))
	time.Sleep(2 * time.Millisecond)
	started := time.Now().UTC()
	var saved []byte
	_, err = scanFromCheckpoint(ctx, st, nil, nil, parsers, nil, nil, nil, nil, fixedGovernor(1), nil, req, jobCheckpoint{}, started, func(checkpoint jobCheckpoint, _ store.JobProgress) error {
		if err := checkpoint.flushSeen(); err != nil {
			return err
		}
		if saved, err = marshalScanCheckpoint(checkpoint); err != nil {
			return err
		}
		return jobs.ErrYielded
	})
	if !errors.Is(err, jobs.ErrYielded) {
		t.Fatalf("first pass = %v, want the yield", err)
	}
	checkpoint, err := checkpointFromJob(saved)
	if err != nil || checkpoint.LastPath != standalone {
		t.Fatalf("checkpoint = %+v, %v; want it past the failed part", checkpoint, err)
	}
	if _, err := scanFromCheckpoint(ctx, st, nil, nil, parsers, nil, nil, nil, nil, fixedGovernor(1), nil, req, checkpoint, started, nil); err != nil {
		t.Fatal(err)
	}
	after, err := st.MediaFilesForLibrary(ctx, lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]store.MediaFile{}
	for _, file := range after {
		kept[file.Path] = file
	}
	for _, want := range before {
		got, ok := kept[want.Path]
		if !ok || got.MediaID != want.MediaID || got.PartOrdinal != want.PartOrdinal {
			t.Errorf("%s = %+v (listed %v), want %+v", filepath.Base(want.Path), got, ok, want)
		}
	}
}
