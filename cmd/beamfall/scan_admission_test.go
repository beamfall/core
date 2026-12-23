package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	music "github.com/beamfall/plugin-music"
	feeds "github.com/beamfall/plugin-podcasts"
)

type bundleScanFixture []store.MediaClass

func (f bundleScanFixture) PluginMediaClasses(string) []store.MediaClass { return f }
func (bundleScanFixture) AutoIdentify(context.Context, store.MediaID, string, string, scanpkg.ParsedMedia) error {
	return nil
}
func (bundleScanFixture) Probe(_ context.Context, path string) (ffmpeg.Probe, error) {
	if filepath.Ext(path) == ".mp3" {
		return ffmpeg.Probe{AudioCodec: "mp3", Container: "mp3", DurationSeconds: 90}, nil
	}
	// Both containers have a soundtrack. Only one has moving video.
	return ffmpeg.Probe{AudioCodec: "aac", HasVideo: filepath.Ext(path) == ".mp4", DurationSeconds: 90}, nil
}

func TestBundleScanAdmissionAndReplay(t *testing.T) {
	// feature:scan-pipeline
	bundles := firstPartyBundles()
	hooks := firstPartyHooksForBundles(bundles)
	for _, bundle := range bundles {
		id := string(bundle.ID)
		t.Run(id, func(t *testing.T) {
			ctx := t.Context()
			st := storetest.Open(t)
			root := t.TempDir()
			lib, err := st.CreateLibrary(ctx, "Mixed", false, id, "profile-default")
			if err != nil {
				t.Fatal(err)
			}
			var fixture bundleScanFixture
			for _, class := range bundle.MediaClasses {
				fixture = append(fixture, store.MediaClass(class))
			}
			want := map[string]store.MediaClass{}
			for _, dir := range []string{"North", "South"} {
				if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
					t.Fatal(err)
				}
				for name, class := range map[string]store.MediaClass{"01 - Light.m4a": store.MediaClassAudio, "02 - Light.mp4": store.MediaClassVideo, "Garden.jpg": store.MediaClassImage} {
					path := filepath.Join(root, dir, name)
					if err := os.WriteFile(path, []byte(dir+name), 0600); err != nil {
						t.Fatal(err)
					}
					old := time.Now().Add(-time.Hour)
					if err := os.Chtimes(path, old, old); err != nil {
						t.Fatal(err)
					}
					if slices.Contains(fixture, class) {
						want[path] = class
					}
				}
			}
			job, err := scanpkg.NewJob(scanpkg.JobRequest{ID: "mixed-scan", LibraryID: lib.ID, Root: root, CreatedAt: time.Now().UTC()})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = st.EnqueueJob(ctx, job); err != nil {
				t.Fatal(err)
			}
			owner, err := st.ClaimNextJob(ctx, "owner", nil, time.Now().UTC())
			if err != nil || owner.ID != job.ID {
				t.Fatalf("claim %q: %v", owner.ID, err)
			}
			run := scanpkg.HandlerWithLocalExtractors(st, fixture, nil, hooks.Parsers, nil, fixture, hooks.LocalExtractors)
			stale := owner
			stale.LeaseOwner = "stale"
			if _, err = run(ctx, stale); !errors.Is(err, store.ErrJobLeaseLost) {
				t.Fatalf("stale scan: %v", err)
			}
			partial, err := st.MediaFilesForLibrary(ctx, lib.ID)
			if err != nil || len(partial) != 1 {
				t.Fatalf("rows before replay = %d, error %v", len(partial), err)
			}
			if _, err = run(ctx, owner); err != nil {
				t.Fatal(err)
			}
			files, err := st.MediaFilesForLibrary(ctx, lib.ID)
			if err != nil || len(files) != len(want) {
				t.Fatalf("replayed %d files, want %d: %v", len(files), len(want), err)
			}
			ids := map[string]store.MediaID{}
			for _, file := range files {
				class, err := st.MediaClass(ctx, file.MediaID)
				if err != nil || class != want[file.Path] {
					t.Errorf("%s class = %q, want %q: %v", file.Path, class, want[file.Path], err)
				}
				ids[file.Path] = file.MediaID
			}
			result, err := scanpkg.ScanWithLocalExtractors(ctx, st, fixture, nil, hooks.Parsers, nil, fixture, hooks.LocalExtractors, scanpkg.Request{Root: root, LibraryID: lib.ID})
			if err != nil || result.FilesAdded != 0 || len(result.Files) != len(want) {
				t.Fatalf("rescan added %d, visited %d, want %d: %v", result.FilesAdded, len(result.Files), len(want), err)
			}
			rescanned, err := st.MediaFilesForLibrary(ctx, lib.ID)
			if err != nil || len(rescanned) != len(ids) {
				t.Fatalf("stored rows after rescan = %d, %v", len(rescanned), err)
			}
			for _, file := range rescanned {
				if ids[file.Path] != file.MediaID {
					t.Errorf("rescan changed identity for %s", file.Path)
				}
			}
		})
	}
}

func TestLocalPodcastHooks(t *testing.T) {
	id := string(feeds.Bundle().ID)
	hooks := firstPartyHooks()
	parser, mapper := hooks.Parsers[id], hooks.HydrationMappers[id]
	if parser == nil || mapper == nil || mapper.MarkerField() != feeds.HydratedField {
		t.Fatal("missing local episode hooks")
	}
	path := "/library/Fallback/S02E03 - Mist.mp3"
	tags := map[string]string{"title": "Dawn", "album": "Horizon", "track": "7", "season": "4", "date": "2026-01-12", "description": "Notes"}
	parsed, ok := parser.Parse(path, scanpkg.ParseProbe{HasAudio: true, Tags: tags})
	if !ok || parsed.Title != "Dawn" || parsed.Index != 7 || parsed.Sequence != "4" {
		t.Fatalf("tagged parse = %+v", parsed)
	}
	plan := mapper.MapHydration(tags, path)
	fields := map[string]store.MediaField{}
	for _, field := range plan.MediaFields {
		fields[field.Name] = field
	}
	if !plan.MarkComplete || fields["title"].Text != "Dawn" || fields["show"].Text != "Horizon" || fields["episode-number"].Number != 7 || fields["season"].Number != 4 || fields["description"].Text != "Notes" || fields["date"].Date.Format("2006-01-02") != "2026-01-12" {
		t.Fatalf("tagged plan = %+v", plan)
	}
	if fallback, ok := parser.Parse(path, scanpkg.ParseProbe{}); !ok || fallback.Title != "Mist" {
		t.Fatalf("fallback = %+v", fallback)
	}
}

type distinctEpisodeProber struct{ distinctShows bool }

func (p distinctEpisodeProber) Probe(_ context.Context, path string) (ffmpeg.Probe, error) {
	track, show := "1", "First"
	if filepath.Ext(path) == ".mp3" {
		if p.distinctShows {
			show = "Second"
		} else {
			track = "2"
		}
	}
	return ffmpeg.Probe{AudioCodec: "aac", DurationSeconds: 60, Tags: map[string]string{"track": track, "title": "Intro", "album": show}}, nil
}

func TestTaggedEpisodesWithMatchingFilenamesStaySeparate(t *testing.T) {
	t.Run("different numbers", func(t *testing.T) { checkDistinctEpisodes(t, distinctEpisodeProber{}) })
	t.Run("different shows", func(t *testing.T) { checkDistinctEpisodes(t, distinctEpisodeProber{distinctShows: true}) })
}
func checkDistinctEpisodes(t *testing.T, prober distinctEpisodeProber) {
	// feature:scan-pipeline
	ctx := t.Context()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Local", false, feeds.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, ext := range []string{".mp3", ".m4a"} {
		path := filepath.Join(root, "S01E01 - Intro"+ext)
		if err := os.WriteFile(path, []byte(ext), 0600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]store.MediaID{}
	for pass := range 3 {
		_, err := scanpkg.Scan(ctx, st, prober, nil, firstPartyHooks().Parsers, nil, bundleScanFixture{store.MediaClassAudio}, scanpkg.Request{Root: root, LibraryID: lib.ID})
		if err != nil {
			t.Fatal(err)
		}
		rows, err := st.MediaFilesForLibrary(ctx, lib.ID)
		if err != nil || len(rows) != 2 || rows[0].MediaID == rows[1].MediaID {
			t.Fatalf("pass %d merged episodes: %+v, %v", pass, rows, err)
		}
		for _, row := range rows {
			if pass > 0 && ids[row.Path] != row.MediaID {
				t.Fatal("episode identity changed")
			}
			ids[row.Path] = row.MediaID
		}
	}
}

func TestMusicAddsAlternateEncodingOnLaterScan(t *testing.T) {
	t.Run("unchanged", func(t *testing.T) { checkMusicEncoding(t, false, false) })
	t.Run("retagged", func(t *testing.T) { checkMusicEncoding(t, true, false) })
	t.Run("probe outage", func(t *testing.T) { checkMusicEncoding(t, false, true) })
}

func checkMusicEncoding(t *testing.T, retag, outage bool) {
	// feature:scan-pipeline
	ctx := t.Context()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Tracks", false, music.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	fixture := bundleScanFixture{store.MediaClassAudio}
	var original store.MediaID
	order := []string{".m4a", ".mp3"}
	if retag || outage {
		slices.Reverse(order)
	}
	for i, ext := range order {
		if i == 1 && retag {
			originalPath := filepath.Join(root, "01 - Intro.mp3")
			if err := os.WriteFile(originalPath, []byte("updated tags"), 0600); err != nil {
				t.Fatal(err)
			}
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(originalPath, old, old); err != nil {
				t.Fatal(err)
			}
		}
		path := filepath.Join(root, "01 - Intro"+ext)
		if err := os.WriteFile(path, []byte(ext), 0600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		var prober scanpkg.Prober = fixture
		failed := &failingTagProbe{}
		if outage {
			prober = failed
		}
		_, err := scanpkg.Scan(ctx, st, prober, nil, firstPartyHooks().Parsers, nil, fixture, scanpkg.Request{Root: root, LibraryID: lib.ID})
		if outage && !failed.called.Load() {
			t.Fatal("probe outage was not injected")
		}
		if err != nil {
			t.Fatal(err)
		}
		rows, err := st.MediaFilesForLibrary(ctx, lib.ID)
		if err != nil || len(rows) != i+1 {
			t.Fatalf("pass %d: %+v %v", i, rows, err)
		}
		if i == 0 {
			original = rows[0].MediaID
			resume := true
			if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{ProfileID: "profile-default", MediaID: original, DurationSeconds: 90, PositionSeconds: 37}, false, store.ResumePolicy{Class: store.MediaClassAudio, Override: &resume}); err != nil {
				t.Fatal(err)
			}
		}
		for _, row := range rows {
			if row.MediaID != original {
				t.Fatalf("split encoding: %+v want %s", rows, original)
			}
			if progress, found, err := st.PlaybackProgressFor(ctx, "profile-default", row.MediaID); err != nil || !found || progress.PositionSeconds != 37 {
				t.Fatalf("progress %v, found %v err %v", progress, found, err)
			}
		}
	}
}
