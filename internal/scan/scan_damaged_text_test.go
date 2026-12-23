package scan

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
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
	mu      sync.Mutex
	artists map[string]string
	probes  map[string]int
}

func (p *artistProber) Probe(_ context.Context, path string) (ffmpeg.Probe, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	name := filepath.Base(path)
	p.probes[name]++
	artist, ok := p.artists[name]
	if !ok {
		return ffmpeg.Probe{}, errors.New("unreadable")
	}
	return ffmpeg.Probe{AudioCodec: "mp3", DurationSeconds: 60, Tags: map[string]string{"artist": artist, "title": "Title by " + artist}}, nil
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
