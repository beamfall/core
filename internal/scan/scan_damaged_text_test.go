package scan

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	karaoke "github.com/beamfall/plugin-karaoke"
)

// artistProber returns each file's artist tag from a table the test edits
// between scans, and counts its probes. An absent file fails to probe.
type artistProber struct {
	mu         sync.Mutex
	artists    map[string]string
	album      string
	probes     map[string]int
	failRepeat bool
}

func (p *artistProber) Probe(_ context.Context, path string) (ffmpeg.Probe, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	name := filepath.Base(path)
	p.probes[name]++
	if p.failRepeat && p.probes[name] > 1 {
		return ffmpeg.Probe{}, errors.New("second read failed")
	}
	artist, ok := p.artists[name]
	if !ok {
		return ffmpeg.Probe{}, errors.New("unreadable")
	}
	tags := map[string]string{"artist": artist, "title": "Title by " + artist}
	if p.album != "" {
		tags["album"] = p.album
	}
	return ffmpeg.Probe{AudioCodec: "mp3", DurationSeconds: 60, Tags: tags}, nil
}

// TestRescanRepairsDamagedTagText: a rescan reads an unchanged file's tags
// again when an earlier probe stored U+FFFD. It keeps Media ids, manual edits
// and locked fields, retries a failed probe, resumes after a yield, and reads
// a tag that truly holds U+FFFD only once (CORE-5044).
func TestRescanRepairsDamagedTagText(t *testing.T) {
	ctx := context.Background()
	const bad, good = "Udo J\uFFFDrgens", "Udo Jürgens"
	root := t.TempDir()
	prober := &artistProber{artists: map[string]string{}, probes: map[string]int{}}
	names := []string{"clean.mp3", "failing.mp3", "genuine.mp3", "legacy.mp3", "locked.mp3", "manual.mp3"}
	for _, name := range names {
		writeScanFile(t, root, name, []byte(name))
		prober.artists[name] = bad
	}
	prober.artists["clean.mp3"] = good
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Karaoke", false, karaoke.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	parsers := map[string]FilenameParser{karaoke.PluginID: karaoke.New()}
	req := Request{LibraryID: library.ID, Root: root}
	filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}, Revealed: true}
	scan := func() map[string]store.MediaID {
		t.Helper()
		result, err := Scan(ctx, st, prober, nil, parsers, nil, nil, req)
		if err != nil {
			t.Fatal(err)
		}
		ids := map[string]store.MediaID{}
		for _, file := range result.Files {
			ids[filepath.Base(file.Path)] = file.MediaID
		}
		return ids
	}
	ids := scan()
	wantArtists := func(want map[string]string) {
		t.Helper()
		for name, artist := range want {
			fields, err := st.MediaFields(ctx, ids[name], filter)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, field := range fields {
				if field.Name == "artist" {
					got = field.Text
				}
			}
			if got != artist {
				t.Errorf("%s artist = %q, want %q", name, got, artist)
			}
		}
	}
	wantProbes := func(when string, want map[string]int) {
		t.Helper()
		if !maps.Equal(prober.probes, want) {
			t.Errorf("%s: probes = %v, want %v", when, prober.probes, want)
		}
		clear(prober.probes)
	}
	wantArtists(map[string]string{"legacy.mp3": bad, "locked.mp3": bad, "clean.mp3": good})
	clear(prober.probes)

	if err := st.UpsertMediaFieldsWithSource(ctx, ids["manual.mp3"], []store.MediaField{
		{Name: "artist", Type: store.EntityFieldText, Text: "My edit"},
	}, store.MutationSourceManual); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetMediaFieldLock(ctx, ids["locked.mp3"], "artist", true, filter); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"legacy.mp3", "locked.mp3", "manual.mp3"} {
		prober.artists[name] = good
	}
	delete(prober.artists, "failing.mp3")

	// Yield after every file, as a scan job does after each batch.
	var checkpoint jobCheckpoint
	started := time.Now()
	for runs := 0; ; runs++ {
		if runs > 2*len(names) {
			t.Fatal("the scan never finished")
		}
		_, err := scanFromCheckpoint(ctx, st, prober, nil, parsers, nil, nil, nil, nil, fixedGovernor(1), nil, req, checkpoint, started, func(cp jobCheckpoint, _ store.JobProgress) error {
			checkpoint = cp
			return jobs.ErrYielded
		})
		if err == nil {
			break
		}
		if !errors.Is(err, jobs.ErrYielded) {
			t.Fatal(err)
		}
	}
	wantArtists(map[string]string{"legacy.mp3": good, "locked.mp3": bad, "manual.mp3": "My edit", "genuine.mp3": bad, "failing.mp3": bad})
	wantProbes("resumed repair", map[string]int{"failing.mp3": 1, "genuine.mp3": 1, "legacy.mp3": 1, "locked.mp3": 1, "manual.mp3": 1})

	prober.artists["failing.mp3"] = good
	if again := scan(); !maps.Equal(again, ids) {
		t.Errorf("media ids = %v, want %v", again, ids)
	}
	wantArtists(map[string]string{"failing.mp3": good, "locked.mp3": bad})
	wantProbes("retry", map[string]int{"failing.mp3": 1})

	scan()
	wantProbes("settled", map[string]int{})
}

// albumParser makes each folder one multi-part item titled by its artist tag.
type albumParser struct{}

func (albumParser) Parse(path string, probe ParseProbe) (ParsedMedia, bool) {
	title := probe.Tags["artist"]
	if title == "" {
		title = filepath.Base(filepath.Dir(path))
	}
	index := 1
	if filepath.Base(path) == "2.mp3" {
		index = 2
	}
	return ParsedMedia{Title: title, Class: "audio", Index: index, PartGroup: filepath.Dir(path)}, true
}

func (albumParser) ReadsEmbeddedTags() {}

// TestRescanReadsDamagedPartsOnce: every part of a multi-part item whose title
// keeps U+FFFD is read again once, and a corrected tag repairs the title.
func TestRescanReadsDamagedPartsOnce(t *testing.T) {
	for _, tc := range []struct{ name, after string }{
		{"genuine", "Udo J\uFFFDrgens"},
		{"repaired", "Udo Jürgens"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			prober := &artistProber{artists: map[string]string{}, probes: map[string]int{}}
			for _, name := range []string{"1.mp3", "2.mp3"} {
				writeScanFile(t, root, filepath.Join("album", name), []byte(name))
				prober.artists[name] = "Udo J\uFFFDrgens"
			}
			st := storetest.Open(t)
			library, err := st.CreateLibrary(ctx, "Albums", false, "test.albums", "profile-default")
			if err != nil {
				t.Fatal(err)
			}
			filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}, Revealed: true}
			scan := func() store.Media {
				t.Helper()
				clear(prober.probes)
				result, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{"test.albums": albumParser{}}, nil, nil, Request{LibraryID: library.ID, Root: root})
				if err != nil || len(result.Files) != 2 || result.Files[0].MediaID != result.Files[1].MediaID {
					t.Fatalf("scan = %+v, err = %v, want two parts of one Media", result, err)
				}
				media, err := st.Media(ctx, result.Files[0].MediaID, filter)
				if err != nil {
					t.Fatal(err)
				}
				return media
			}
			first := scan()
			for name := range prober.artists {
				prober.artists[name] = tc.after
			}
			second := scan()
			if want := map[string]int{"1.mp3": 1, "2.mp3": 1}; !maps.Equal(prober.probes, want) {
				t.Errorf("repair scan probes = %v, want %v", prober.probes, want)
			}
			if second.ID != first.ID || second.Title != tc.after {
				t.Errorf("repaired Media = %s %q, want %s %q", second.ID, second.Title, first.ID, tc.after)
			}
			if settled := scan(); len(prober.probes) != 0 || settled.Title != tc.after {
				t.Errorf("settled scan probes = %v, title = %q, want none and %q", prober.probes, settled.Title, tc.after)
			}
		})
	}
}

// episodeParser titles each file by its tag, and its Library drops a probe
// that found no stream.
type episodeParser struct{}

func (episodeParser) Parse(path string, probe ParseProbe) (ParsedMedia, bool) {
	title := probe.Tags["artist"]
	if title == "" {
		title = filepath.Base(path)
	}
	return ParsedMedia{Title: title, Class: "audio"}, true
}

func (episodeParser) ReadsEmbeddedTags() {}

func (episodeParser) TagHydrationMarker() string { return "complete" }

// settableProber returns the value the test set and counts its probes.
type settableProber struct {
	value  ffmpeg.Probe
	probes int
}

func (p *settableProber) Probe(context.Context, string) (ffmpeg.Probe, error) {
	p.probes++
	return p.value, nil
}

// TestRescanRetriesDiscardedProbe: a probe the scan discards does not count as
// reading the damaged tags again.
func TestRescanRetriesDiscardedProbe(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeScanFile(t, root, "episode.mp3", []byte("episode"))
	tagged := func(title string) ffmpeg.Probe {
		return ffmpeg.Probe{AudioCodec: "mp3", DurationSeconds: 60, Tags: map[string]string{"artist": title}}
	}
	prober := &settableProber{value: tagged("J\uFFFDrgens")}
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Episodes", false, "test.episodes", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}, Revealed: true}
	for _, step := range []struct {
		name   string
		probe  ffmpeg.Probe
		title  string
		probes int
	}{
		{"damaged", tagged("J\uFFFDrgens"), "J\uFFFDrgens", 1},
		{"discarded", ffmpeg.Probe{}, "J\uFFFDrgens", 1},
		{"repaired", tagged("Jürgens"), "Jürgens", 1},
		{"settled", tagged("Jürgens"), "Jürgens", 0},
	} {
		prober.value, prober.probes = step.probe, 0
		result, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{"test.episodes": episodeParser{}}, nil, nil, Request{LibraryID: library.ID, Root: root})
		if err != nil || len(result.Files) != 1 {
			t.Fatalf("%s scan = %+v, err = %v", step.name, result, err)
		}
		media, err := st.Media(ctx, result.Files[0].MediaID, filter)
		if err != nil {
			t.Fatal(err)
		}
		if media.Title != step.title || prober.probes != step.probes {
			t.Errorf("%s: title = %q, probes = %d, want %q and %d", step.name, media.Title, prober.probes, step.title, step.probes)
		}
	}
}

// encodingParser reads "<title>.<label>.mp3" as a labelled Version of title,
// which its tag overrides.
type encodingParser struct{}

func (encodingParser) Parse(path string, probe ParseProbe) (ParsedMedia, bool) {
	title := probe.Tags["artist"]
	if title == "" {
		title = "Song"
	}
	label := strings.Split(filepath.Base(path), ".")[1]
	return ParsedMedia{Title: title, Class: "audio", VersionLabel: label}, true
}

func (encodingParser) ReadsEmbeddedTags() {}

// TestRescanRepairsDamagedVersionTitle: the title comes from the first Version
// by label, also when the walk reaches that file after another Version.
func TestRescanRepairsDamagedVersionTitle(t *testing.T) {
	ctx := context.Background()
	const bad, good = "Udo J\uFFFDrgens", "Udo Jürgens"
	root := t.TempDir()
	prober := &artistProber{artists: map[string]string{}, probes: map[string]int{}}
	names := []string{"1.MP3.mp3", "2.FLAC.mp3"}
	for _, name := range names {
		writeScanFile(t, root, name, []byte(name))
		prober.artists[name] = bad
	}
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Encodings", false, "test.encodings", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}, Revealed: true}
	scan := func() store.Media {
		t.Helper()
		clear(prober.probes)
		result, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{"test.encodings": encodingParser{}}, nil, nil, Request{LibraryID: library.ID, Root: root})
		if err != nil || len(result.Files) != 2 || result.Files[0].MediaID != result.Files[1].MediaID {
			t.Fatalf("scan = %+v, err = %v, want two Versions of one Media", result, err)
		}
		media, err := st.Media(ctx, result.Files[0].MediaID, filter)
		if err != nil {
			t.Fatal(err)
		}
		return media
	}
	if first := scan(); first.Title != bad {
		t.Fatalf("first title = %q, want %q", first.Title, bad)
	}
	for _, name := range names {
		prober.artists[name] = good
	}
	if repaired := scan(); repaired.Title != good {
		t.Errorf("repaired title = %q, want %q", repaired.Title, good)
	}
	if settled := scan(); settled.Title != good || len(prober.probes) != 0 {
		t.Errorf("settled title = %q, probes = %v, want %q and none", settled.Title, prober.probes, good)
	}
}

// TestRescanLeavesDamagedPinnedParts: Parts an operator combined keep their
// Media's text and are not probed for it.
func TestRescanLeavesDamagedPinnedParts(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	prober := &artistProber{artists: map[string]string{}, probes: map[string]int{}}
	for _, name := range []string{"a.mp3", "b.mp3"} {
		writeScanFile(t, root, name, []byte(name))
		prober.artists[name] = "Udo J\uFFFDrgens"
	}
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Karaoke", false, karaoke.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}, Revealed: true}
	scan := func() Result {
		t.Helper()
		result, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{karaoke.PluginID: karaoke.New()}, nil, nil, Request{LibraryID: library.ID, Root: root})
		if err != nil || len(result.Files) != 2 {
			t.Fatalf("scan = %+v, err = %v", result, err)
		}
		return result
	}
	first := scan()
	if _, err := st.CombineMedia(ctx, first.Files[0].MediaID, []store.MediaID{first.Files[1].MediaID}, filter, time.Now()); err != nil {
		t.Fatal(err)
	}
	clear(prober.probes)
	if scan(); len(prober.probes) != 0 {
		t.Errorf("probes = %v, want none", prober.probes)
	}
}

// TestRescanRepairsDamagedTextPerRoot: scanning one root of a Library leaves
// another root's damaged files to that root's own scan.
func TestRescanRepairsDamagedTextPerRoot(t *testing.T) {
	ctx := context.Background()
	roots := []string{t.TempDir(), t.TempDir()}
	names := []string{"a.mp3", "b.mp3"}
	prober := &artistProber{artists: map[string]string{}, probes: map[string]int{}}
	for i, name := range names {
		writeScanFile(t, roots[i], name, []byte(name))
		prober.artists[name] = "Udo J\uFFFDrgens"
	}
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Karaoke", false, karaoke.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, library.ID, roots); err != nil {
		t.Fatal(err)
	}
	for round, want := range []int{1, 1, 0} {
		for i, name := range names {
			clear(prober.probes)
			if _, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{karaoke.PluginID: karaoke.New()}, nil, nil, Request{LibraryID: library.ID, Root: roots[i]}); err != nil {
				t.Fatal(err)
			}
			if prober.probes[name] != want || len(prober.probes) != want {
				t.Errorf("round %d, root %d: probes = %v, want %d of %s", round, i, prober.probes, want, name)
			}
		}
	}
}

// Repairs and later fast scans keep the original group. Only a successful
// read of the primary part's tags can replace its stored title.
func TestRescanKeepsTaggedParts(t *testing.T) {
	const bad, good = "Udo J\uFFFDrgens", "Udo Jürgens"
	for _, tc := range []struct {
		name, folder, secondArtist, album, want string
		failing                                 string
		removeFirst, repairBeforeRemoval        bool
	}{
		{name: "first probe fails", folder: "album", secondArtist: good, failing: "1.mp3", want: bad},
		{name: "second probe fails", folder: "album", secondArtist: good, failing: "2.mp3", want: good},
		{name: "different tags", folder: "album", secondArtist: bad, want: good},
		{name: "missing first", folder: "album", secondArtist: good, removeFirst: true, repairBeforeRemoval: true, want: good},
		{name: "missing first with artist", folder: "album", secondArtist: good, removeFirst: true, want: good},
		{name: "missing first without artist", folder: "album", removeFirst: true, want: bad},
		{name: "matching folder both parts", folder: good, secondArtist: good, want: good},
		{name: "matching folder missing first", folder: good, secondArtist: good, removeFirst: true, want: good},
		{name: "matching album without artist", folder: good, album: good, removeFirst: true, want: bad},
		{name: "matching album and artist", folder: good, album: good, secondArtist: good, removeFirst: true, want: good},
		{name: "matching folder without artist", folder: good, removeFirst: true, want: bad},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			prober := &artistProber{artists: map[string]string{}, probes: map[string]int{}}
			names := []string{"1.mp3", "2.mp3"}
			for _, name := range names {
				writeScanFile(t, root, filepath.Join(tc.folder, name), []byte(name))
				prober.artists[name] = bad
			}
			st := storetest.Open(t)
			library, err := st.CreateLibrary(ctx, "Albums", false, "test.albums", "profile-default")
			if err != nil {
				t.Fatal(err)
			}
			filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}, Revealed: true}
			var id store.MediaID
			scan := func(step, title string) {
				t.Helper()
				clear(prober.probes)
				result, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{"test.albums": albumParser{}}, nil, nil, Request{LibraryID: library.ID, Root: root})
				if err != nil || len(result.Files) != len(names) {
					t.Fatalf("%s: scan = %+v, err = %v", step, result, err)
				}
				if id == "" {
					id = result.Files[0].MediaID
				}
				media, err := st.Media(ctx, id, filter)
				if err != nil {
					t.Fatal(err)
				}
				files, err := st.MediaFilesForMedia(ctx, id, filter)
				if err != nil {
					t.Fatal(err)
				}
				present := 0
				for _, file := range files {
					if file.MissingAt.IsZero() {
						present++
					}
				}
				if media.Title != title || present != len(names) {
					t.Errorf("%s: title = %q with %d present parts, want %q with %d", step, media.Title, present, title, len(names))
				}
			}
			scan("damaged", bad)
			prober.artists["1.mp3"] = good
			prober.artists["2.mp3"] = tc.secondArtist
			prober.album = tc.album
			if tc.failing != "" {
				delete(prober.artists, tc.failing)
			}
			if tc.removeFirst {
				if tc.repairBeforeRemoval {
					scan("repair", good)
				}
				if err := os.Remove(filepath.Join(root, tc.folder, "1.mp3")); err != nil {
					t.Fatal(err)
				}
				names = names[1:]
			}
			scan("rescan", tc.want)
			if !tc.repairBeforeRemoval && prober.probes[names[0]] == 0 {
				t.Fatal("primary part was not probed")
			}
			want := tc.want
			if tc.failing != "" {
				prober.artists[tc.failing] = good
				want = good
				scan("retried", want)
			}
			if tc.repairBeforeRemoval {
				// Removing the first part also invalidates its timeline.
				scan("refresh timeline", want)
			}
			scan("settled", want)
			if len(prober.probes) != 0 {
				t.Errorf("settled probes = %v, want none", prober.probes)
			}
		})
	}
}

// versionArtistParser reads "<n>.<label>.mp3" as a labelled Version of one
// song whose artist field is the file's artist tag.
type versionArtistParser struct{ encodingParser }

func (versionArtistParser) Parse(path string, probe ParseProbe) (ParsedMedia, bool) {
	// A filename-only directory lookup lacks the tag-derived group key.
	title := "Song"
	if probe.Tags["artist"] != "" {
		title = "Album track"
	}
	return ParsedMedia{Title: title, Class: "audio", VersionLabel: strings.Split(filepath.Base(path), ".")[1]}, true
}

func (versionArtistParser) ParseMediaFields(_ string, probe ParseProbe) []ParsedTextField {
	return []ParsedTextField{{Name: "artist", Text: probe.Tags["artist"]}}
}

// TestRescanRepairsDamagedArtistFromFirstVersion: the Media's parser fields
// follow its first Version in label order, as its title does (CORE-5044). An
// attached Version that is first repairs the artist, whichever file the walk
// reaches first, and a Version that is not first never writes it.
func TestRescanRepairsDamagedArtistFromFirstVersion(t *testing.T) {
	const firstBad, firstGood = "Udo J\uFFFDrgens", "Udo Jürgens"
	const otherBad, otherGood = "Other J\uFFFDrgens", "Other Jürgens"
	for _, tc := range []struct {
		name         string
		first, other string // file names; label FLAC sorts before MP3
		otherAfter   string
	}{
		{"first Version walked second", "2.FLAC.mp3", "1.MP3.mp3", otherGood},
		{"first Version walked first (control)", "1.FLAC.mp3", "2.MP3.mp3", otherGood},
		{"first Version walked second, other still damaged", "2.FLAC.mp3", "1.MP3.mp3", otherBad},
		{"first Version walked first, other still damaged (control)", "1.FLAC.mp3", "2.MP3.mp3", otherBad},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			prober := &artistProber{artists: map[string]string{tc.first: firstBad, tc.other: otherBad}, probes: map[string]int{}}
			for name := range prober.artists {
				writeScanFile(t, root, name, []byte(name))
			}
			st := storetest.Open(t)
			library, err := st.CreateLibrary(ctx, "Encodings", false, "test.versionartist", "profile-default")
			if err != nil {
				t.Fatal(err)
			}
			filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}, Revealed: true}
			parsers := map[string]FilenameParser{"test.versionartist": versionArtistParser{}}
			scan := func() store.MediaID {
				t.Helper()
				result, err := Scan(ctx, st, prober, nil, parsers, nil, nil, Request{LibraryID: library.ID, Root: root})
				if err != nil || len(result.Files) != 2 || result.Files[0].MediaID != result.Files[1].MediaID {
					t.Fatalf("scan = %+v, err = %v, want two Versions of one Media", result, err)
				}
				return result.Files[0].MediaID
			}
			artist := func(id store.MediaID) string {
				t.Helper()
				fields, err := st.MediaFields(ctx, id, filter)
				if err != nil {
					t.Fatal(err)
				}
				for _, field := range fields {
					if field.Name == "artist" {
						return field.Text
					}
				}
				return ""
			}
			id := scan()
			both := map[string]int{tc.first: 1, tc.other: 1}
			if got := artist(id); !strings.ContainsRune(got, '\uFFFD') || !maps.Equal(prober.probes, both) {
				t.Fatalf("initial artist = %q, probes = %v, want damaged text and one probe per file", got, prober.probes)
			}
			clear(prober.probes)
			prober.artists[tc.first], prober.artists[tc.other] = firstGood, tc.otherAfter
			if again := scan(); again != id {
				t.Fatalf("media id = %q, want %q", again, id)
			}
			if prober.probes[tc.first] != 1 || (tc.other < tc.first && !maps.Equal(prober.probes, both)) {
				t.Errorf("repair probes = %v, want the first Version and any earlier file", prober.probes)
			}
			if got := artist(id); got != firstGood {
				t.Errorf("repaired artist = %q, want the first Version's %q", got, firstGood)
			}
			// A settled rescan reads no tags again.
			clear(prober.probes)
			if again := scan(); again != id || artist(again) != firstGood {
				t.Errorf("settled rescan did not preserve the repaired Media and artist")
			}
			if len(prober.probes) != 0 {
				t.Errorf("settled rescan probes = %v, want none", prober.probes)
			}
		})
	}
}

type contextualArtistParser struct{ episodeParser }

func (p contextualArtistParser) ParseWithContext(path string, probe ParseProbe, _ ParseContext) (ParsedMedia, bool) {
	return p.Parse(path, probe)
}

type directoryArtistParser struct {
	episodeParser
	decline bool
}

func (p directoryArtistParser) ParseDirectory(_ string, probes map[string]ParseProbe, _ bool) (map[string]ParsedMedia, string, bool) {
	if p.decline {
		return nil, "", false
	}
	parsed := make(map[string]ParsedMedia)
	for path, probe := range probes {
		parsed[path], _ = p.Parse(path, probe)
	}
	return parsed, "", true
}

// A failed second read must not discard the only usable copy of repaired tags.
func TestRescanDamagedDirectoryProbesOnce(t *testing.T) {
	for _, tc := range []struct {
		name   string
		parser FilenameParser
		single bool
	}{
		{"context", contextualArtistParser{}, false},
		{"directory", directoryArtistParser{}, false},
		{"declined", directoryArtistParser{decline: true}, false},
		{"single", contextualArtistParser{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			const bad, good = "Udo J\uFFFDrgens", "Udo Jürgens"
			prober := &artistProber{artists: map[string]string{"1.mp3": bad}, probes: map[string]int{}}
			if !tc.single {
				prober.artists["2.mp3"] = "Other"
			}
			for name := range prober.artists {
				writeScanFile(t, root, name, []byte(name))
			}
			st := storetest.Open(t)
			library, err := st.CreateLibrary(ctx, "Songs", false, "test.directoryartist", "profile-default")
			if err != nil {
				t.Fatal(err)
			}
			scan := func() store.Media {
				t.Helper()
				result, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{"test.directoryartist": tc.parser}, nil, nil, Request{LibraryID: library.ID, Root: root})
				if err != nil || len(result.Files) != len(prober.artists) {
					t.Fatalf("scan files=%d, err=%v", len(result.Files), err)
				}
				m, err := st.Media(ctx, result.Files[0].MediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
				if err != nil {
					t.Fatal(err)
				}
				return m
			}
			before := scan()
			if before.Title != bad {
				t.Fatalf("initial title=%q, want %q", before.Title, bad)
			}
			clear(prober.probes)
			prober.failRepeat = true
			prober.artists["1.mp3"] = good
			after := scan()
			if prober.probes["1.mp3"] != 1 || after.ID != before.ID || after.Title != good {
				t.Errorf("repair probes=%v, title=%q, same ID=%t; want one read and %q", prober.probes, after.Title, after.ID == before.ID, good)
			}
		})
	}
}

// artistTagParser titles a file by its artist tag like episodeParser. It is
// neither a context nor a directory parser and has no hydration marker, so a
// lone file's damaged text is repaired by the plain worker probe.
type artistTagParser struct{}

func (artistTagParser) Parse(path string, probe ParseProbe) (ParsedMedia, bool) {
	return episodeParser{}.Parse(path, probe)
}

func (artistTagParser) ReadsEmbeddedTags() {}

// TestRescanDurationOnlyProbeKeepsDamagedTitle: a probe that found a duration
// but no stream and no tag neither replaces the stored title nor settles the
// damaged text, so a later read with real tags still repairs it. The direct
// worker and the deferred sibling probes behave the same.
func TestRescanDurationOnlyProbeKeepsDamagedTitle(t *testing.T) {
	const bad, good = "J\uFFFDrgens", "Jürgens"
	tagged := func(title string) ffmpeg.Probe {
		return ffmpeg.Probe{AudioCodec: "mp3", DurationSeconds: 60, Tags: map[string]string{"artist": title}}
	}
	for _, tc := range []struct {
		name   string
		parser FilenameParser
		files  []string
	}{
		{"direct", artistTagParser{}, []string{"1.mp3"}},
		{"context", contextualArtistParser{}, []string{"1.mp3", "2.mp3"}},
		{"directory", directoryArtistParser{}, []string{"1.mp3", "2.mp3"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			for _, name := range tc.files {
				writeScanFile(t, root, name, []byte(name))
			}
			prober := &settableProber{}
			st := storetest.Open(t)
			library, err := st.CreateLibrary(ctx, "Songs", false, "test.directoryartist", "profile-default")
			if err != nil {
				t.Fatal(err)
			}
			for _, step := range []struct {
				name  string
				probe ffmpeg.Probe
				title string
			}{
				{"damaged", tagged(bad), bad},
				{"duration only", ffmpeg.Probe{DurationSeconds: 60}, bad},
				{"repaired", tagged(good), good},
			} {
				prober.value = step.probe
				result, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{"test.directoryartist": tc.parser}, nil, nil, Request{LibraryID: library.ID, Root: root})
				if err != nil || len(result.Files) != len(tc.files) {
					t.Fatalf("%s scan = %+v, err = %v", step.name, result, err)
				}
				for _, file := range result.Files {
					media, err := st.Media(ctx, file.MediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
					if err != nil {
						t.Fatal(err)
					}
					if media.Title != step.title {
						t.Errorf("%s: title = %q, want %q", step.name, media.Title, step.title)
					}
				}
			}
		})
	}
}

// TestRescanDurationOnlyRepairKeepsStreamInventory: a damaged-text repair
// read that saw only a duration settles nothing, so it must not replace the
// stored stream and font inventory with empty lists. A read that saw a stream
// or a tag still replaces the inventory (CORE-5044).
func TestRescanDurationOnlyRepairKeepsStreamInventory(t *testing.T) {
	const bad, good = "J\uFFFDrgens", "Jürgens"
	ctx := context.Background()
	root := t.TempDir()
	writeScanFile(t, root, "1.mp3", []byte("1"))
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Songs", false, "test.directoryartist", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	full := func(artist string, subtitleCodec string) ffmpeg.Probe {
		return ffmpeg.Probe{
			AudioCodec: "mp3", DurationSeconds: 60, Tags: map[string]string{"artist": artist},
			Streams: []ffmpeg.ProbeStream{
				{Index: 0, Type: "audio", Codec: "mp3"},
				{Index: 1, Type: "subtitle", Codec: subtitleCodec},
			},
			FontAttachments: []ffmpeg.FontAttachment{{Filename: "a.ttf", MimeType: "font/ttf"}},
		}
	}
	prober := &settableProber{}
	parsers := map[string]FilenameParser{"test.directoryartist": artistTagParser{}}
	var fingerprint string
	for _, step := range []struct {
		name        string
		probe       ffmpeg.Probe
		wantStreams []string
	}{
		{"damaged", full(bad, "subrip"), []string{"mp3", "subrip"}},
		{"duration only", ffmpeg.Probe{DurationSeconds: 60}, []string{"mp3", "subrip"}},
		{"repaired", full(good, "ass"), []string{"mp3", "ass"}},
	} {
		prober.value = step.probe
		result, err := Scan(ctx, st, prober, nil, parsers, nil, nil, Request{LibraryID: library.ID, Root: root})
		if err != nil || len(result.Files) != 1 {
			t.Fatalf("%s scan = %+v, err = %v", step.name, result, err)
		}
		fingerprint = result.Files[0].ContentFingerprint
		streams, err := st.MediaFileStreams(ctx, fingerprint)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, stream := range streams {
			got = append(got, stream.Codec)
		}
		if strings.Join(got, ",") != strings.Join(step.wantStreams, ",") {
			t.Errorf("%s: streams = %v, want %v", step.name, got, step.wantStreams)
		}
	}
}

// TestRescanTagsOnlyRepairKeepsInventoryAndStreamsReplaceIt: a repair read
// that saw tags but no stream repairs the text and leaves the stored
// inventory, while one that saw fewer streams still removes the rest.
func TestRescanTagsOnlyRepairKeepsInventoryAndStreamsReplaceIt(t *testing.T) {
	tags := func(artist string) map[string]string { return map[string]string{"artist": artist} }
	both := []ffmpeg.ProbeStream{{Index: 0, Type: "audio", Codec: "mp3"}, {Index: 1, Type: "subtitle", Codec: "subrip"}}
	for _, tc := range []struct {
		name        string
		repair      ffmpeg.Probe
		wantStreams string
		wantCodec   string
		wantSeconds int
	}{
		{"tags only", ffmpeg.Probe{Tags: tags("Jürgens")}, "mp3,subrip", "mp3", 60},
		{"fewer streams", ffmpeg.Probe{Container: "flac", AudioCodec: "flac", DurationSeconds: 61, Tags: tags("Jürgens"), Streams: both[:1]}, "mp3", "flac", 61},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			writeScanFile(t, root, "1.mp3", []byte("1"))
			st := storetest.Open(t)
			library, err := st.CreateLibrary(ctx, "Songs", false, "test.directoryartist", "profile-default")
			if err != nil {
				t.Fatal(err)
			}
			prober := &settableProber{}
			parsers := map[string]FilenameParser{"test.directoryartist": artistTagParser{}}
			for _, step := range []struct {
				probe       ffmpeg.Probe
				title       string
				wantStreams string
				wantCodec   string
				wantSeconds int
			}{
				{ffmpeg.Probe{Container: "mp3", AudioCodec: "mp3", DurationSeconds: 60, Tags: tags("J\uFFFDrgens"), Streams: both}, "J\uFFFDrgens", "mp3,subrip", "mp3", 60},
				{tc.repair, "Jürgens", tc.wantStreams, tc.wantCodec, tc.wantSeconds},
			} {
				prober.value = step.probe
				result, err := Scan(ctx, st, prober, nil, parsers, nil, nil, Request{LibraryID: library.ID, Root: root})
				if err != nil || len(result.Files) != 1 {
					t.Fatalf("scan = %+v, err = %v", result, err)
				}
				media, err := st.Media(ctx, result.Files[0].MediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
				if err != nil {
					t.Fatal(err)
				}
				streams, err := st.MediaFileStreams(ctx, result.Files[0].ContentFingerprint)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, stream := range streams {
					got = append(got, stream.Codec)
				}
				if media.Title != step.title || strings.Join(got, ",") != step.wantStreams ||
					media.Codec != step.wantCodec || media.DurationSeconds != step.wantSeconds || media.Class != store.MediaClassAudio {
					t.Errorf("title = %q streams = %v codec = %q seconds = %d class = %q, want %q %q %q %d audio",
						media.Title, got, media.Codec, media.DurationSeconds, media.Class, step.title, step.wantStreams, step.wantCodec, step.wantSeconds)
				}
			}
		})
	}
}

// numberedAlbumParser makes each folder one multi-part item titled by its
// artist tag, or by the folder when the file has none. A file's part number
// is the digits in its name.
type numberedAlbumParser struct{}

func (numberedAlbumParser) Parse(path string, probe ParseProbe) (ParsedMedia, bool) {
	title := probe.Tags["artist"]
	if title == "" {
		title = filepath.Base(filepath.Dir(path))
	}
	index, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(path), ".mp3"))
	if err != nil {
		return ParsedMedia{}, false
	}
	return ParsedMedia{Title: title, Class: "audio", Index: index, PartGroup: filepath.Dir(path)}, true
}

func (numberedAlbumParser) ReadsEmbeddedTags() {}

// TestRescanNewPartBetweenRepairedPartsKeepsGroup: a repair that reads a new
// title from two unchanged parts keeps them in their stored group when a newly
// found part, titled by its folder, sorts between them. Splitting the group
// would import the later part alone, reuse the Media at part ordinal 0 and
// mark the earlier part missing although its file remains.
func TestRescanNewPartBetweenRepairedPartsKeepsGroup(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	prober := &artistProber{artists: map[string]string{}, probes: map[string]int{}}
	for _, name := range []string{"1.mp3", "3.mp3"} {
		writeScanFile(t, root, filepath.Join("album", name), []byte(name))
		prober.artists[name] = "Udo J\uFFFDrgens"
	}
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Albums", false, "test.albums", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	scan := func() {
		t.Helper()
		clear(prober.probes)
		if _, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{"test.albums": numberedAlbumParser{}}, nil, nil, Request{LibraryID: library.ID, Root: root}); err != nil {
			t.Fatal(err)
		}
	}
	files := func() map[string]store.MediaFile {
		t.Helper()
		all, err := st.MediaFilesForLibrary(ctx, library.ID)
		if err != nil {
			t.Fatal(err)
		}
		byName := map[string]store.MediaFile{}
		for _, file := range all {
			byName[filepath.Base(file.Path)] = file
		}
		return byName
	}
	scan()
	before := files()
	if len(before) != 2 || before["1.mp3"].MediaID != before["3.mp3"].MediaID {
		t.Fatalf("first scan files = %+v, want two parts of one Media", before)
	}
	writeScanFile(t, root, filepath.Join("album", "2.mp3"), []byte("2.mp3"))
	prober.artists["1.mp3"], prober.artists["3.mp3"] = "Udo Jürgens", "Udo Jürgens"
	scan()
	after := files()
	for _, name := range []string{"1.mp3", "2.mp3", "3.mp3"} {
		if file, ok := after[name]; !ok || !file.MissingAt.IsZero() {
			t.Errorf("%s = %+v (present %v), want a file that is not missing", name, file, ok)
		}
	}
	first, third := after["1.mp3"], after["3.mp3"]
	if first.MediaID != before["1.mp3"].MediaID || third.MediaID != first.MediaID {
		t.Errorf("parts 1 and 3 are in %s and %s, want both in the stored group %s", first.MediaID, third.MediaID, before["1.mp3"].MediaID)
	}
	if first.PartOrdinal == third.PartOrdinal || first.PartOrdinal > third.PartOrdinal {
		t.Errorf("part ordinals 1 and 3 = %d and %d, want distinct in walk order", first.PartOrdinal, third.PartOrdinal)
	}
}

// TestSplitStoredGroups: parts import as the stored Media they belong to. A
// repair that gives a part of one stored Media the title of another does not
// join them, while Media that carry exactly the same titles are one regrouped
// item, and a new part joins the one Media that carries its title.
func TestSplitStoredGroups(t *testing.T) {
	part := func(name, key string, media store.MediaID) parsedPartImport {
		return parsedPartImport{key: key, storedOf: media, imported: store.ImportMediaFile{Path: name}}
	}
	for _, tc := range []struct {
		name  string
		parts []parsedPartImport
		want  string
	}{
		{"collision keeps stored groups apart", []parsedPartImport{part("a1", "X", "A"), part("b1", "Y", "B"), part("a2", "Y", "A")}, "a1 a2|b1"},
		{"same keys regroup", []parsedPartImport{part("a1", "K", "A"), part("b1", "K", "B")}, "a1 b1"},
		{"new part between stored parts", []parsedPartImport{part("a1", "X", "A"), part("n", "F", ""), part("a2", "Y", "A")}, "a1 a2|n"},
		{"new part with the stored title joins it", []parsedPartImport{part("a1", "X", "A"), part("n", "X", ""), part("a2", "Y", "A")}, "a1 n a2"},
		{"new part with a title of two stored groups stands alone", []parsedPartImport{part("a1", "X", "A"), part("b1", "Y", "B"), part("a2", "Y", "A"), part("n", "Y", "")}, "a1 a2|b1|n"},
		{"new parts of one title import together", []parsedPartImport{part("a1", "X", "A"), part("n1", "F", ""), part("n2", "F", ""), part("a2", "X", "A")}, "a1 a2|n1 n2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, group := range splitStoredGroups(tc.parts) {
				names := make([]string, len(group))
				for i, p := range group {
					names[i] = p.imported.Path
				}
				got = append(got, strings.Join(names, " "))
			}
			if joined := strings.Join(got, "|"); joined != tc.want {
				t.Errorf("groups = %q, want %q", joined, tc.want)
			}
		})
	}
}

// partGroupSplitFixture stores parts 1 and 3 as one damaged-title Media, then
// adds part 2, whose folder title differs, and repairs the titles of 1 and 3:
// the next scan imports the stored group and the new part as two items of one
// flush.
func partGroupSplitFixture(t *testing.T) (st *store.Store, library store.Library, root string, scan func(ctx context.Context, identifier Identifier) (Result, error)) {
	t.Helper()
	ctx := context.Background()
	root = t.TempDir()
	prober := &artistProber{artists: map[string]string{}, probes: map[string]int{}}
	for _, name := range []string{"1.mp3", "3.mp3"} {
		writeScanFile(t, root, filepath.Join("album", name), []byte(name))
		prober.artists[name] = "Udo J\uFFFDrgens"
	}
	st = storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Albums", false, "test.albums", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	scan = func(ctx context.Context, identifier Identifier) (Result, error) {
		clear(prober.probes)
		return Scan(ctx, st, prober, nil, map[string]FilenameParser{"test.albums": numberedAlbumParser{}}, nil, identifier, Request{LibraryID: library.ID, Root: root})
	}
	if _, err := scan(ctx, nil); err != nil {
		t.Fatal(err)
	}
	writeScanFile(t, root, filepath.Join("album", "2.mp3"), []byte("2.mp3"))
	prober.artists["1.mp3"], prober.artists["3.mp3"] = "Udo Jürgens", "Udo Jürgens"
	return st, library, root, scan
}

// TestScanReportsFlushWhenLastPartGroupIsSkipped: a flush whose last item is
// wholly skipped still reports the items it imported and moves the resume
// point past the flush.
func TestScanReportsFlushWhenLastPartGroupIsSkipped(t *testing.T) {
	ctx := context.Background()
	st, _, _, scan := partGroupSplitFixture(t)
	other := t.TempDir()
	writeScanFile(t, other, "2.mp3", []byte("2.mp3"))
	rival, err := st.CreateLibrary(ctx, "Rival", false, "test.albums", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	prober := &artistProber{artists: map[string]string{"2.mp3": "Anna Netrebko"}, probes: map[string]int{}}
	if _, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{"test.albums": numberedAlbumParser{}}, nil, nil, Request{LibraryID: rival.ID, Root: other}); err != nil {
		t.Fatal(err)
	}
	result, err := scan(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(result.LastPath); got != "3.mp3" || result.FilesSeen != 2 || len(result.Files) != 2 {
		t.Errorf("scan = last path %q, %d files seen, %d reported; want 3.mp3, 2 and 2", got, result.FilesSeen, len(result.Files))
	}
}

// TestRescanChangedPartKeepsStoredGroup: a part changed on disk, here retagged
// with another title, stays in the Media its path belongs to. Importing it
// apart from the unchanged parts around it would reuse that Media and mark
// them missing although their files remain.
func TestRescanChangedPartKeepsStoredGroup(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	prober := &artistProber{artists: map[string]string{}, probes: map[string]int{}}
	for _, name := range []string{"1.mp3", "2.mp3", "3.mp3"} {
		writeScanFile(t, root, filepath.Join("album", name), []byte(name))
		prober.artists[name] = "Udo Jürgens"
	}
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Albums", false, "test.albums", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	scan := func() {
		t.Helper()
		clear(prober.probes)
		if _, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{"test.albums": numberedAlbumParser{}}, nil, nil, Request{LibraryID: library.ID, Root: root}); err != nil {
			t.Fatal(err)
		}
	}
	files := func() map[string]store.MediaFile {
		t.Helper()
		all, err := st.MediaFilesForLibrary(ctx, library.ID)
		if err != nil {
			t.Fatal(err)
		}
		byName := map[string]store.MediaFile{}
		for _, file := range all {
			byName[filepath.Base(file.Path)] = file
		}
		return byName
	}
	scan()
	before := files()
	if len(before) != 3 || before["1.mp3"].MediaID != before["2.mp3"].MediaID || before["2.mp3"].MediaID != before["3.mp3"].MediaID {
		t.Fatalf("first scan files = %+v, want three parts of one Media", before)
	}
	writeScanFile(t, root, filepath.Join("album", "2.mp3"), []byte("2.mp3, changed on disk"))
	prober.artists["2.mp3"] = "Anna Netrebko"
	scan()
	after := files()
	for _, name := range []string{"1.mp3", "2.mp3", "3.mp3"} {
		file, ok := after[name]
		if !ok || !file.MissingAt.IsZero() {
			t.Errorf("%s = %+v (present %v), want a file that is not missing", name, file, ok)
		} else if file.MediaID != before[name].MediaID {
			t.Errorf("%s moved from %s to %s, want its stored Media", name, before[name].MediaID, file.MediaID)
		}
	}
	if first, second, third := after["1.mp3"].PartOrdinal, after["2.mp3"].PartOrdinal, after["3.mp3"].PartOrdinal; first >= second || second >= third {
		t.Errorf("part ordinals = %d, %d, %d, want walk order", first, second, third)
	}
}

// splitPartsFixture seeds two stored Media in one folder, one titled by artist
// X (parts 1-2) and one by artist Y (parts 3-4), and returns a rescan.
func splitPartsFixture(t *testing.T) (st *store.Store, library store.Library, root string, prober *artistProber, scan func(ctx context.Context, identifier Identifier) (Result, error)) {
	t.Helper()
	ctx := context.Background()
	root = t.TempDir()
	prober = &artistProber{artists: map[string]string{}, probes: map[string]int{}}
	for name, artist := range map[string]string{"1.mp3": "Udo Jürgens", "2.mp3": "Udo Jürgens", "3.mp3": "Anna Netrebko", "4.mp3": "Anna Netrebko"} {
		writeScanFile(t, root, filepath.Join("album", name), []byte(name))
		prober.artists[name] = artist
	}
	st = storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Albums", false, "test.albums", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	scan = func(ctx context.Context, identifier Identifier) (Result, error) {
		clear(prober.probes)
		return Scan(ctx, st, prober, nil, map[string]FilenameParser{"test.albums": numberedAlbumParser{}}, nil, identifier, Request{LibraryID: library.ID, Root: root})
	}
	if _, err := scan(ctx, nil); err != nil {
		t.Fatal(err)
	}
	return st, library, root, prober, scan
}

func filesByName(t *testing.T, st *store.Store, library store.Library) map[string]store.MediaFile {
	t.Helper()
	all, err := st.MediaFilesForLibrary(context.Background(), library.ID)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]store.MediaFile{}
	for _, file := range all {
		byName[filepath.Base(file.Path)] = file
	}
	return byName
}

// TestRescanChangedPartTakingAnotherStoredKeyKeepsBothGroups: a part changed on
// disk and retagged with the title of another stored Media stays in the Media
// its path belongs to; neither Media loses a part to the other.
func TestRescanChangedPartTakingAnotherStoredKeyKeepsBothGroups(t *testing.T) {
	ctx := context.Background()
	st, library, root, prober, scan := splitPartsFixture(t)
	before := filesByName(t, st, library)
	if len(before) != 4 || before["1.mp3"].MediaID != before["2.mp3"].MediaID || before["3.mp3"].MediaID != before["4.mp3"].MediaID || before["1.mp3"].MediaID == before["3.mp3"].MediaID {
		t.Fatalf("first scan files = %+v, want two Media of two parts", before)
	}
	writeScanFile(t, root, filepath.Join("album", "2.mp3"), []byte("2.mp3, changed on disk"))
	prober.artists["2.mp3"] = "Anna Netrebko"
	if _, err := scan(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if prober.probes["2.mp3"] == 0 {
		t.Fatal("changed part was not probed; the fixture did not exercise the changed path")
	}
	after := filesByName(t, st, library)
	for _, name := range []string{"1.mp3", "2.mp3", "3.mp3", "4.mp3"} {
		file, ok := after[name]
		if !ok || !file.MissingAt.IsZero() {
			t.Errorf("%s = %+v (present %v), want a file that is not missing", name, file, ok)
		} else if file.MediaID != before[name].MediaID {
			t.Errorf("%s moved from %s to %s, want its stored Media", name, before[name].MediaID, file.MediaID)
		}
	}
	if after["1.mp3"].PartOrdinal >= after["2.mp3"].PartOrdinal || after["3.mp3"].PartOrdinal >= after["4.mp3"].PartOrdinal {
		t.Errorf("part ordinals = %d, %d, %d, %d, want walk order within each Media", after["1.mp3"].PartOrdinal, after["2.mp3"].PartOrdinal, after["3.mp3"].PartOrdinal, after["4.mp3"].PartOrdinal)
	}
}

// TestRescanDeletedPartLeavesSiblingsInStoredGroup: deleting an interior part
// drops only that path; the survivors stay in their Media in walk order.
func TestRescanDeletedPartLeavesSiblingsInStoredGroup(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	prober := &artistProber{artists: map[string]string{}, probes: map[string]int{}}
	for _, name := range []string{"1.mp3", "2.mp3", "3.mp3"} {
		writeScanFile(t, root, filepath.Join("album", name), []byte(name))
		prober.artists[name] = "Udo Jürgens"
	}
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Albums", false, "test.albums", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	scan := func() {
		t.Helper()
		clear(prober.probes)
		if _, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{"test.albums": numberedAlbumParser{}}, nil, nil, Request{LibraryID: library.ID, Root: root}); err != nil {
			t.Fatal(err)
		}
	}
	scan()
	before := filesByName(t, st, library)
	if len(before) != 3 || before["1.mp3"].MediaID != before["2.mp3"].MediaID || before["2.mp3"].MediaID != before["3.mp3"].MediaID {
		t.Fatalf("first scan files = %+v, want three parts of one Media", before)
	}
	if err := os.Remove(filepath.Join(root, "album", "2.mp3")); err != nil {
		t.Fatal(err)
	}
	scan()
	after := filesByName(t, st, library)
	if file, ok := after["2.mp3"]; ok && file.MissingAt.IsZero() {
		t.Errorf("deleted 2.mp3 = %+v, want missing or gone", file)
	}
	for _, name := range []string{"1.mp3", "3.mp3"} {
		file, ok := after[name]
		if !ok || !file.MissingAt.IsZero() || file.MediaID != before[name].MediaID {
			t.Errorf("%s = %+v (present %v), want a present part of its stored Media %s", name, file, ok, before[name].MediaID)
		}
	}
	if after["1.mp3"].PartOrdinal >= after["3.mp3"].PartOrdinal {
		t.Errorf("part ordinals = %d, %d, want walk order", after["1.mp3"].PartOrdinal, after["3.mp3"].PartOrdinal)
	}
}

// cancelAfterTitleIdentifier cancels the scan from inside the auto-identify
// pass of the first item titled title, which runs after that item is imported.
type cancelAfterTitleIdentifier struct {
	title  string
	cancel context.CancelFunc
	calls  []string
}

func (c *cancelAfterTitleIdentifier) AutoIdentify(_ context.Context, _ store.MediaID, _, _ string, parsed ParsedMedia) error {
	c.calls = append(c.calls, parsed.Title)
	if parsed.Title == c.title && c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	return nil
}

// TestScanResumesBetweenPartGroupsOfOneFlush: a scan cancelled after the first
// item of a two-item flush resumes without losing the first item or counting it
// twice, and ends where an uninterrupted scan ends.
func TestScanResumesBetweenPartGroupsOfOneFlush(t *testing.T) {
	run := func(t *testing.T, interrupt bool) (map[string]string, Result) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		root := t.TempDir()
		prober := &artistProber{artists: map[string]string{}, probes: map[string]int{}}
		for _, name := range []string{"1.mp3", "3.mp3"} {
			writeScanFile(t, root, filepath.Join("album", name), []byte(name))
			prober.artists[name] = "Udo J\uFFFDrgens"
		}
		st := storetest.Open(t)
		library, err := st.CreateLibrary(ctx, "Albums", false, "test.albums", "profile-default")
		if err != nil {
			t.Fatal(err)
		}
		parsers := map[string]FilenameParser{"test.albums": numberedAlbumParser{}}
		req := Request{LibraryID: library.ID, Root: root}
		if _, err := Scan(ctx, st, prober, nil, parsers, nil, nil, req); err != nil {
			t.Fatal(err)
		}
		writeScanFile(t, root, filepath.Join("album", "2.mp3"), []byte("2.mp3"))
		prober.artists["1.mp3"], prober.artists["3.mp3"] = "Udo Jürgens", "Udo Jürgens"
		prober.artists["2.mp3"] = "Anna Netrebko"
		started := time.Now().UTC()
		identifier := &cancelAfterTitleIdentifier{title: "Udo Jürgens"}
		checkpoint := jobCheckpoint{}
		if interrupt {
			identifier.cancel = cancel
		}
		result, err := scanFromCheckpoint(ctx, st, prober, nil, parsers, nil, identifier, nil, nil, fixedGovernor(1), nil, req, checkpoint, started, nil)
		if interrupt {
			if !errors.Is(err, context.Canceled) || result.interrupted == nil {
				t.Fatalf("cancelled scan: err=%v interrupted=%v", err, result.interrupted)
			}
			if !slices.Equal(identifier.calls, []string{"Udo Jürgens"}) {
				t.Fatalf("auto-identify calls before cancel = %v, want only the first item", identifier.calls)
			}
			mid, midErr := st.MediaFilesForLibrary(context.Background(), library.ID)
			if midErr != nil {
				t.Fatal(midErr)
			}
			for _, file := range mid {
				if filepath.Base(file.Path) == "2.mp3" {
					t.Fatalf("2.mp3 present before resume: %+v; the cancel did not fall between items", file)
				}
			}
			result, err = scanFromCheckpoint(context.Background(), st, prober, nil, parsers, nil, identifier, nil, nil, fixedGovernor(1), nil, req, *result.interrupted, started, nil)
		}
		if err != nil {
			t.Fatalf("interrupt=%v: final scan: %v (calls %v)", interrupt, err, identifier.calls)
		}
		media := map[string]string{}
		groups := map[store.MediaID][]string{}
		all, err := st.MediaFilesForLibrary(context.Background(), library.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range all {
			if !file.MissingAt.IsZero() {
				t.Errorf("%s is missing", file.Path)
			}
			groups[file.MediaID] = append(groups[file.MediaID], filepath.Base(file.Path))
		}
		for _, names := range groups {
			slices.Sort(names)
			media[strings.Join(names, "+")] = "group"
		}
		return media, result
	}
	control, controlResult := run(t, false)
	resumed, resumedResult := run(t, true)
	if !maps.Equal(control, resumed) {
		t.Errorf("resumed groups = %v, want %v", resumed, control)
	}
	if resumedResult.FilesSeen != controlResult.FilesSeen || resumedResult.MediaImported != controlResult.MediaImported {
		t.Errorf("resumed counters seen=%d imported=%d, want seen=%d imported=%d", resumedResult.FilesSeen, resumedResult.MediaImported, controlResult.FilesSeen, controlResult.MediaImported)
	}
}
