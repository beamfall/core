package scan

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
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
// again when an earlier probe stored U+FFFD, keeps manual edits, retries a
// failed probe, and probes a tag that truly holds U+FFFD only once (CORE-5044).
func TestRescanRepairsDamagedTagText(t *testing.T) {
	ctx := context.Background()
	const bad = "Udo J\uFFFDrgens"
	root := t.TempDir()
	prober := &artistProber{artists: map[string]string{}, probes: map[string]int{}}
	for _, name := range []string{"legacy.mp3", "manual.mp3", "genuine.mp3", "failing.mp3", "clean.mp3"} {
		writeScanFile(t, root, name, []byte(name))
		prober.artists[name] = bad
	}
	prober.artists["clean.mp3"] = "Udo Jürgens"
	dataDir := t.TempDir()
	st := storetest.OpenAt(t, dataDir)
	library, err := st.CreateLibrary(ctx, "Karaoke", false, karaoke.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]store.MediaID{}
	scan := func() {
		t.Helper()
		clear(prober.probes)
		result, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{karaoke.PluginID: karaoke.New()}, nil, nil, Request{LibraryID: library.ID, Root: root})
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range result.Files {
			ids[filepath.Base(file.Path)] = file.MediaID
		}
	}
	wantArtist := func(name, want string) {
		t.Helper()
		fields, err := st.MediaFields(ctx, ids[name], store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}, Revealed: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range fields {
			if field.Name == "artist" {
				if field.Text != want {
					t.Errorf("%s artist = %q, want %q", name, field.Text, want)
				}
				return
			}
		}
		t.Errorf("%s has no artist", name)
	}
	wantProbes := func(when string, want map[string]int) {
		t.Helper()
		for name := range ids {
			if prober.probes[name] != want[name] {
				t.Errorf("%s: %s probed %d times, want %d", when, name, prober.probes[name], want[name])
			}
		}
	}

	// The first scan closes the check with nothing damaged stored yet, so the
	// state of a Library scanned before the fix is an open check.
	scan()
	wantArtist("legacy.mp3", bad)
	if err := st.UpsertMediaFieldsWithSource(ctx, ids["manual.mp3"], []store.MediaField{
		{Name: "artist", Type: store.EntityFieldText, Text: "My edit"},
	}, store.MutationSourceManual); err != nil {
		t.Fatal(err)
	}
	storetest.ReopenHydrationBackfill(t, dataDir, library.ID, damagedTextCheck)

	prober.artists["legacy.mp3"] = "Udo Jürgens"
	prober.artists["manual.mp3"] = "Udo Jürgens"
	delete(prober.artists, "failing.mp3")
	scan()
	wantArtist("legacy.mp3", "Udo Jürgens")
	wantArtist("manual.mp3", "My edit")
	wantArtist("genuine.mp3", bad)
	wantArtist("failing.mp3", bad)
	if prober.probes["clean.mp3"] != 0 {
		t.Error("an undamaged file was probed")
	}

	// The failed probe left the check open.
	prober.artists["failing.mp3"] = "Udo Jürgens"
	scan()
	wantArtist("failing.mp3", "Udo Jürgens")
	wantProbes("retry", map[string]int{"genuine.mp3": 1, "failing.mp3": 1})

	scan()
	wantProbes("settled", nil)
	if paths, err := st.LibraryFilePathsWithDamagedText(ctx, library.ID); err != nil || len(paths) != 1 {
		t.Errorf("damaged paths = %v, %v, want only the genuine one", paths, err)
	} else {
		for path := range paths {
			if !strings.HasSuffix(path, "genuine.mp3") {
				t.Errorf("damaged path %s", path)
			}
		}
	}
}
