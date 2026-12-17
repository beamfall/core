package main

import (
	"os"
	"os/exec"
	"path/filepath"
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
	ctx := t.Context()
	root := t.TempDir()
	path := filepath.Join(root, "S01E01 - Filename.mp3")
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-metadata", "title=Dawn", "-metadata", "album=Horizon", "-metadata", "track=7", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("audio fixture: %v %s", err, out)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"fresh", "backfill"} {
		t.Run(mode, func(t *testing.T) {
			checkPodcastRestart(t, root, mode == "backfill")
		})
	}
}

func checkPodcastRestart(t *testing.T, root string, backfill bool) {
	t.Helper()
	ctx := t.Context()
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
	for _, jobID := range []store.JobID{"initial", "repeat"} {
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
		filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
		media, err := st.Media(ctx, id, filter)
		if err != nil || media.Title != "Dawn" || media.Class != store.MediaClassAudio {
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
		if got["show"].Text != "Horizon" || got["episode-number"].Number != 7 || !got[feeds.HydratedField].Flag {
			t.Fatalf("episode fields = %+v", fields)
		}
	}
}
