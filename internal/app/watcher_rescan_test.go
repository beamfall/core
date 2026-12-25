package app

import (
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/watcher"
)

// A request made because files changed gets a scan that starts after a running
// one. The watcher's request for a fresh file joins it: a rescan follows once
// that file settles.
func TestChangeDuringScanGetsAFollowUpScan(t *testing.T) {
	realNewWatcherService := newWatcherService
	var opts watcher.Options
	newWatcherService = func(o watcher.Options) *watcher.Service {
		opts = o
		return watcher.NewService(o)
	}
	t.Cleanup(func() { newWatcherService = realNewWatcherService })
	t.Setenv("BEAMFALL_WATCHER_DISABLED", "true")
	cfg := testConfig(t)
	cfg.SeedDevelopmentData = true
	beamfall, err := New(t.Context(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer beamfall.Close()
	st, root := beamfall.store, t.TempDir()
	planner := newMediaUploadPlanner(st, nil, nil, nil)

	// claim returns the next scan and completes any startup job in the way.
	claim := func() (store.Job, error) {
		for {
			job, err := st.ClaimNextJob(t.Context(), "test", nil, time.Now().UTC().Add(time.Second))
			if err != nil || job.Kind == scanpkg.JobKind {
				return job, err
			}
			if err := st.CompleteJob(t.Context(), job.ID, job.LeaseOwner, time.Now().UTC()); err != nil {
				return job, err
			}
		}
	}
	for name, tc := range map[string]struct {
		change   func()
		followUp bool
	}{
		"watcher scan":   {func() { opts.EnqueueScan(t.Context(), "library-local", root) }, false},
		"watcher rescan": {func() { opts.EnqueueRescan(t.Context(), "library-local", root) }, true},
		"upload": {func() {
			if err := planner.MediaUploadCommitted(t.Context(), "library-local", root); err != nil {
				t.Fatal(err)
			}
		}, true},
		"automation request": {func() {
			if _, err := v1ScanEnqueuer(st, nil)(t.Context(), "library-local", root); err != nil {
				t.Fatal(err)
			}
		}, true},
		"download client": {func() {
			if err := (qbitScanEnqueuer{store: st, logger: beamfall.logger}).EnqueueScan(t.Context(), "library-local", root); err != nil {
				t.Fatal(err)
			}
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			tc.change()
			running, err := claim()
			if err != nil {
				t.Fatal(err)
			}
			tc.change()
			if job, err := claim(); !errors.Is(err, store.ErrNoRunnableJob) {
				t.Fatalf("job %+v overlaps the running scan (%v)", job, err)
			}
			if err := st.CompleteJob(t.Context(), running.ID, running.LeaseOwner, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			next, err := claim()
			if got := err == nil; got != tc.followUp {
				t.Fatalf("follow-up scan = %v (%v), want %v", got, err, tc.followUp)
			}
			if tc.followUp {
				if err := st.CompleteJob(t.Context(), next.ID, next.LeaseOwner, time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
