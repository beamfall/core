package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/ffmpeg"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	feeds "github.com/beamfall/plugin-podcasts"
)

// CORE-1150: exercise the actual FFprobe, hook registry, job and durable
// metadata adapter. Reading the catalogue after restart catches rejected fields.
func TestPodcastTagsSurviveServerRestart(t *testing.T) {
	// feature:scan-pipeline
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s unavailable", tool)
		}
	}
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-metadata", "title=Dawn", "-metadata", "album=Horizon", "-metadata", "track=7", "-metadata", "date=2024-01-01", "-metadata", "description=Original", "-f", "mp3", "pipe:1")
	audio, err := cmd.Output()
	if err != nil {
		t.Fatalf("audio fixture: %v", err)
	}
	for _, mode := range []string{"fresh", "backfill"} {
		t.Run(mode, func(t *testing.T) {
			checkPodcastRestart(t, audio, mode == "backfill")
		})
	}
}

type failingTagProbe struct {
	called       atomic.Bool
	durationOnly bool
}

func (p *failingTagProbe) Probe(context.Context, string) (ffmpeg.Probe, error) {
	p.called.Store(true)
	if p.durationOnly {
		return ffmpeg.Probe{DurationSeconds: 1}, nil
	}
	return ffmpeg.Probe{}, errors.New("temporary probe failure")
}

func checkPodcastRestart(t *testing.T, audio []byte, backfill bool) {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	path := filepath.Join(root, "S01E01 - Filename.mp3")
	writeAudio := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	writeAudio(audio)
	cfg := config.Default()
	cfg.DataDir = storetest.MigratedDataDir(t)
	cfg.SeedDevelopmentData = true
	cfg.StreamTokenKey = make([]byte, 32)
	cfg.Discovery.Enabled = false
	cfg.Addr = "127.0.0.1:0"
	st := storetest.OpenAt(t, cfg.DataDir)
	lib, err := st.CreateLibrary(ctx, "Listening", false, feeds.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	var id store.MediaID
	if backfill {
		// Simulate a prior Core release without local parser or hydration hooks.
		initial, err := scanpkg.Scan(ctx, st, ffmpeg.New(), nil, nil, nil, nil, scanpkg.Request{LibraryID: lib.ID, Root: root})
		if err != nil || len(initial.Files) != 1 {
			t.Fatalf("legacy scan: %+v, %v", initial, err)
		}
		id = initial.Files[0].MediaID
	}
	if !backfill {
		failed := &failingTagProbe{}
		initial, err := scanpkg.Scan(ctx, st, failed, nil, firstPartyHooks().Parsers, nil, bundleScanFixture{store.MediaClassAudio}, scanpkg.Request{LibraryID: lib.ID, Root: root})
		if err != nil || !failed.called.Load() || len(initial.Files) != 1 {
			t.Fatalf("new file fallback: %+v, %v", initial, err)
		}
		id = initial.Files[0].MediaID
		if class, err := st.MediaClass(ctx, id); err != nil || class != store.MediaClassAudio {
			t.Fatalf("fallback class %q, %v", class, err)
		}
	}
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	wantTitle, wantShow, wantNumber := "Dawn", "Horizon", float64(7)
	jobs := []store.JobID{"initial", "repeat", "retag", "repeat-retag", "remove", "repeat-remove", "restore", "repeat-restore"}
	if !backfill {
		jobs = append([]store.JobID{"initial", "repeat", "restore-renamed"}, jobs[2:]...)
		jobs = append(jobs, "copy", "repeat-copy", "promote", "repeat-promote", "move", "repeat-move", "new-inode")
	} else {
		jobs = append(jobs[:6], "unlock-remove")
	}
	for _, jobID := range jobs {
		copyPath := filepath.Join(root, "S09E07 - Duplicate.mp3")
		if !backfill && (jobID == "repeat" || jobID == "restore-renamed") {
			if err := st.MarkMediaFileMissing(ctx, lib.ID, path); err != nil {
				t.Fatal(err)
			}
			if fp, err := st.MediaFileFingerprintInLibrary(ctx, lib.ID, path); err != nil || fp.OK {
				t.Fatalf("expected missing file before restore: %+v %v", fp, err)
			}
			if jobID == "restore-renamed" {
				if err := os.Rename(path, filepath.Join(root, ".missing")); err != nil {
					t.Fatal(err)
				}
				path = filepath.Join(root, "S01E01 - Returned.mp3")
				writeAudio(audio)
			}
			probe := &failingTagProbe{}
			_, err := scanpkg.Scan(ctx, st, probe, nil, firstPartyHooks().Parsers, nil, bundleScanFixture{store.MediaClassAudio}, scanpkg.Request{LibraryID: lib.ID, Root: root})
			if err != nil || !probe.called.Load() {
				t.Fatalf("restore failure not injected: %v", err)
			}
			if prior, err := st.Media(ctx, id, filter); err != nil || prior.Title != wantTitle {
				t.Errorf("failed restore probe changed title: %q %v", prior.Title, err)
			}
		}
		if jobID == "copy" {
			if err := os.WriteFile(copyPath, audio, 0600); err != nil {
				t.Fatal(err)
			}
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(copyPath, old, old); err != nil {
				t.Fatal(err)
			}
		}
		if jobID == "promote" {
			if err := os.Rename(path, filepath.Join(root, ".old-primary")); err != nil {
				t.Fatal(err)
			}
			path = copyPath
		}
		if jobID == "move" || jobID == "new-inode" {
			if jobID == "move" {
				moved := filepath.Join(root, "S03E07 - Renamed.mp3")
				if err := os.Rename(path, moved); err != nil {
					t.Fatal(err)
				}
			} else {
				path = filepath.Join(root, "S03E07 - Renamed.mp3")
				replacement := filepath.Join(root, "S04E07 - Restored.mp3")
				if err := os.WriteFile(replacement, audio, 0600); err != nil {
					t.Fatal(err)
				}
				old := time.Now().Add(-time.Hour)
				if err := os.Chtimes(replacement, old, old); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(path, filepath.Join(root, ".old-file")); err != nil {
					t.Fatal(err)
				}
			}
			probe := &failingTagProbe{}
			_, err := scanpkg.Scan(ctx, st, probe, nil, firstPartyHooks().Parsers, nil, bundleScanFixture{store.MediaClassAudio}, scanpkg.Request{LibraryID: lib.ID, Root: root})
			if err != nil || !probe.called.Load() {
				t.Fatalf("move failure not injected %v", err)
			}
			prior, err := st.MediaFileFingerprintByPath(ctx, path)
			if err != nil || !prior.OK || prior.MediaID != id {
				t.Errorf("lost prior row after deferred move: %+v %v", prior, err)
			}
			_, err = scanpkg.Scan(ctx, st, ffmpeg.New(), nil, firstPartyHooks().Parsers, nil, bundleScanFixture{store.MediaClassAudio}, scanpkg.Request{LibraryID: lib.ID, Root: root})
			if err != nil {
				t.Fatal(err)
			}
			pending, err := st.MediaLackingFieldInLibrary(ctx, lib.ID, store.MediaClassAudio, feeds.HydratedField)
			if _, ok := pending[id]; !ok || err != nil {
				t.Errorf("interrupted move kept stale marker: %v", err)
			}
		}
		if jobID == "restore" {
			writeAudio(audio)
			wantTitle, wantShow, wantNumber = "Dawn", "Horizon", 7
		}
		if jobID == "retag" && backfill {
			if _, err := st.SetMediaFieldLock(ctx, id, "year", true, filter); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SetMediaFieldLock(ctx, id, "date", true, filter); err != nil {
				t.Fatal(err)
			}
			if err := st.UpsertMediaFieldsWithSource(ctx, id, []store.MediaField{{Name: "description", Type: store.EntityFieldText, Text: "My notes"}}, store.MutationSourceManual); err != nil {
				t.Fatal(err)
			}
		}
		if jobID == "retag" {
			corrected, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-metadata", "title=Sunrise", "-metadata", "album=New Horizon", "-metadata", "track=8", "-metadata", "date=2025-01-01", "-metadata", "description=Corrected", "-f", "mp3", "pipe:1").Output()
			if err != nil {
				t.Fatal(err)
			}
			writeAudio(corrected)
			if !backfill {
				for _, durationOnly := range []bool{false, true} {
					probe := &failingTagProbe{durationOnly: durationOnly}
					_, err := scanpkg.Scan(ctx, st, probe, nil, firstPartyHooks().Parsers, nil, bundleScanFixture{store.MediaClassAudio}, scanpkg.Request{LibraryID: lib.ID, Root: root})
					if err != nil || !probe.called.Load() {
						t.Fatalf("probe failed to run: %v", err)
					}
					prior, err := st.Media(ctx, id, filter)
					if err != nil || prior.Title != "Dawn" || prior.Year != 2024 {
						t.Errorf("failed probe changed metadata: %q %d, %v", prior.Title, prior.Year, err)
					}
				}
			}
			wantTitle, wantShow, wantNumber = "Sunrise", "New Horizon", 8
		}
		if jobID == "unlock-remove" {
			before, err := st.MediaFileFingerprintInLibrary(ctx, lib.ID, path)
			if err != nil || !before.OK || before.ModTime.IsZero() {
				t.Fatalf("missing stat before unlock: %+v %v", before, err)
			}
			for _, name := range []string{"year", "date", "description"} {
				if _, err := st.SetMediaFieldLock(ctx, id, name, false, filter); err != nil {
					t.Fatal(err)
				}
			}
			after, err := st.MediaFileFingerprintInLibrary(ctx, lib.ID, path)
			if err != nil || !after.ModTime.Equal(before.ModTime) || after.ContentFingerprint != before.ContentFingerprint {
				t.Errorf("unlock changed file stat: %+v %v", after, err)
			}
			result, err := scanpkg.Scan(ctx, st, ffmpeg.New(), nil, firstPartyHooks().Parsers, nil, bundleScanFixture{store.MediaClassAudio}, scanpkg.Request{LibraryID: lib.ID, Root: root})
			if err != nil || result.FilesChanged != 0 {
				t.Errorf("unlock counted %d changed files: %v", result.FilesChanged, err)
			}
			wantTitle, wantShow, wantNumber = "Sunrise", "New Horizon", 8
		}
		if jobID == "remove" {
			stripped, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-metadata", "title=Sunrise", "-metadata", "album=New Horizon", "-metadata", "track=8", "-f", "mp3", "pipe:1").Output()
			if err != nil {
				t.Fatal(err)
			}
			writeAudio(stripped)
			if !backfill {
				// Commit the new fingerprint without a hydrator, as if interrupted
				// after import. A normal restart must finish the missing work.
				partial, err := scanpkg.Scan(ctx, st, ffmpeg.New(), nil, firstPartyHooks().Parsers, nil, bundleScanFixture{store.MediaClassAudio}, scanpkg.Request{LibraryID: lib.ID, Root: root})
				if err != nil || len(partial.Files) != 1 || partial.Files[0].MediaID != id {
					t.Fatalf("partial import: %+v, %v", partial, err)
				}
				pending, err := st.MediaLackingFieldInLibrary(ctx, lib.ID, store.MediaClassAudio, feeds.HydratedField)
				if _, ok := pending[id]; err != nil || !ok {
					t.Errorf("changed fingerprint kept completion marker: %v", err)
				}
			}
		}
		job, err := scanpkg.NewJob(scanpkg.JobRequest{ID: jobID, Backfill: backfill && jobID == "initial", LibraryID: lib.ID, Root: root, CreatedAt: time.Now().UTC()})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = st.EnqueueJob(ctx, job); err != nil {
			t.Fatal(err)
		}
		if err = st.Close(); err != nil {
			t.Fatal(err)
		}
		server, err := app.New(ctx, cfg, discardLogger(), firstPartyBundles(), firstPartyHooks())
		if err != nil {
			t.Fatal(err)
		}
		_, runErr := server.RunPendingJobs(ctx)
		if err = server.Close(); err != nil {
			t.Fatal(err)
		}
		if runErr != nil {
			t.Fatal(runErr)
		}
		st = storetest.OpenAt(t, cfg.DataDir)
		completed, err := st.Job(ctx, jobID)
		if err != nil || completed.Status != store.JobStatusCompleted {
			t.Fatalf("job %s status = %s, %v", jobID, completed.Status, err)
		}
		files, err := st.MediaFilesForLibrary(ctx, lib.ID)
		if err != nil || len(files) != 1 {
			t.Fatalf("files = %+v, %v", files, err)
		}
		if id != "" && files[0].MediaID != id {
			t.Fatal("rescan changed episode identity")
		}
		id = files[0].MediaID
		media, err := st.Media(ctx, id, filter)
		if err != nil || media.Title != wantTitle || media.Class != store.MediaClassAudio {
			t.Fatalf("episode = %+v, %v", media, err)
		}
		fields, err := st.MediaFields(ctx, id, filter)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]store.MediaField{}
		for _, f := range fields {
			got[f.Name] = f
		}
		if wantSeason, check := map[store.JobID]float64{"copy": 1, "repeat-copy": 1, "promote": 9, "repeat-promote": 9, "move": 3, "repeat-move": 3, "new-inode": 4}[jobID]; check {
			if got["season"].Number != wantSeason {
				t.Errorf("%s season %v want %v", jobID, got["season"].Number, wantSeason)
			}
		}
		if got["show"].Text != wantShow || got["episode-number"].Number != wantNumber || !got[feeds.HydratedField].Flag {
			t.Fatalf("episode fields = %+v", fields)
		}

		wantYear, wantDescription := 2024, "Original"
		switch {
		case backfill && jobID != "unlock-remove" && jobID != "initial" && jobID != "repeat":
			wantDescription = "My notes"
		case jobID == "remove" || jobID == "repeat-remove" || jobID == "unlock-remove":
			if media.Year != 0 {
				t.Errorf("%s retained year %d", jobID, media.Year)
			}
			for _, name := range []string{"description", "date"} {
				if field, exists := got[name]; exists {
					t.Errorf("%s retained %s: %+v", jobID, name, field)
				}
			}
			continue
		case wantNumber == 8:
			wantYear, wantDescription = 2025, "Corrected"
		}
		if media.Year != wantYear || got["date"].Date.Year() != wantYear || got["description"].Text != wantDescription {
			t.Fatalf("%s episode fields = %+v", jobID, fields)
		}
	}
}

func TestNumberOnlyEpisodeKeepsTaggedYear(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Listening", false, feeds.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	path := filepath.Join(root, "07.mp3")
	for _, title := range []string{"Dawn", ""} {
		if err := os.WriteFile(path, []byte("tags"+title), 0600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		scan, err := scanpkg.Scan(ctx, st, datedEpisodeProbe(title), nil, firstPartyHooks().Parsers, nil, bundleScanFixture{store.MediaClassAudio}, scanpkg.Request{LibraryID: lib.ID, Root: root})
		if err != nil || len(scan.Files) != 1 {
			t.Fatalf("scan %+v %v", scan, err)
		}
		got, err := st.Media(ctx, scan.Files[0].MediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
		if err != nil || got.Year != 2024 {
			t.Fatalf("title %q year %d %v", title, got.Year, err)
		}
	}
}

type datedEpisodeProbe string

func (p datedEpisodeProbe) Probe(context.Context, string) (ffmpeg.Probe, error) {
	return ffmpeg.Probe{AudioCodec: "mp3", DurationSeconds: 60, Tags: map[string]string{"date": "2024-01-01", "title": string(p)}}, nil
}
