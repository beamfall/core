package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/plugin"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestIdentifyRunsAsItsOwnLibraryJob (CORE-1205): the server's scan
// identifier records each item for the Library's identify job instead of
// running the identification pipeline inside the scan; two scans share one
// deduped identify job; a handler built after a restart works the persisted
// requests off; and the finish hooks run once, when the job completes.
func TestIdentifyRunsAsItsOwnLibraryJob(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	dir := filepath.Join(root, "Summer Picnic")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	clip := filepath.Join(dir, "clip01.mp4")
	if err := os.WriteFile(clip, []byte("fixture bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(clip, old, old); err != nil {
		t.Fatal(err)
	}
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Field Notes", false, testQueuePluginID, "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	registry, err := plugin.NewRegistry([]plugin.Bundle{testQueueBundle()})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	service := identify.NewService(nil, registry, nil)
	service.SetAutoStores(st, st)
	inline := &scanIdentifier{service: service, registry: registry}
	scanIdentify := &deferredScanIdentifier{scanIdentifier: inline, requests: st}
	parsers := map[string]scanpkg.FilenameParser{
		testQueuePluginID: fixtureFilenameParser{parsed: scanpkg.ParsedMedia{Title: "First Steps", Class: "home-video", Year: 2017}},
	}
	scan := func() scanpkg.Result {
		t.Helper()
		result, err := scanpkg.Scan(ctx, st, nil, nil, parsers, nil, scanIdentify, scanpkg.Request{LibraryID: library.ID, Root: root})
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		return result
	}
	enqueue := func() store.Job {
		t.Helper()
		job, err := newIdentifyJob(library.ID, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		created, err := st.EnqueueJob(ctx, job)
		if err != nil {
			t.Fatalf("EnqueueJob: %v", err)
		}
		return created
	}

	result := scan()
	if len(result.Files) != 1 {
		t.Fatalf("files = %d, want 1", len(result.Files))
	}
	mediaID := result.Files[0].MediaID
	if queued, err := st.IsUnmatched(ctx, mediaID); err != nil || queued {
		t.Fatalf("scan identified inline: unmatched=%v err=%v", queued, err)
	}
	if n, err := st.CountIdentifyRequests(ctx, library.ID); err != nil || n != 1 {
		t.Fatalf("identify requests after scan = %d, %v; want 1", n, err)
	}

	first := enqueue()
	scan()
	if second := enqueue(); second.ID != first.ID {
		t.Fatalf("second scan queued identify job %s, want the shared %s", second.ID, first.ID)
	}
	if n, err := st.CountIdentifyRequests(ctx, library.ID); err != nil || n != 1 {
		t.Fatalf("identify requests after rescan = %d, %v; want 1", n, err)
	}

	// A fresh handler, as after a restart, finds the persisted job and
	// requests and finishes them.
	finished := 0
	handler := identifyJobHandler(st, inline, func(_ context.Context, id store.LibraryID) {
		if id != library.ID {
			t.Errorf("finish hook Library = %s, want %s", id, library.ID)
		}
		finished++
	})
	now := time.Now().UTC()
	for claims := 0; ; claims++ {
		if claims > 5 {
			t.Fatal("identify job did not complete")
		}
		now = now.Add(time.Second)
		job, err := st.ClaimNextJob(ctx, "identify-test", []store.JobClass{store.JobClassBackground}, now)
		if err != nil {
			t.Fatalf("ClaimNextJob: %v", err)
		}
		if job.ID != first.ID {
			t.Fatalf("claimed %s, want identify job %s", job.ID, first.ID)
		}
		res, err := handler(ctx, job)
		if errors.Is(err, jobs.ErrYielded) {
			if err := st.YieldJob(ctx, job.ID, job.LeaseOwner, res.Checkpoint, now, now); err != nil {
				t.Fatalf("YieldJob: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("identify job: %v", err)
		}
		if err := st.CompleteJob(ctx, job.ID, job.LeaseOwner, now); err != nil {
			t.Fatalf("CompleteJob: %v", err)
		}
		break
	}
	if queued, err := st.IsUnmatched(ctx, mediaID); err != nil || !queued {
		t.Fatalf("identify job did not identify the item: unmatched=%v err=%v", queued, err)
	}
	if n, err := st.CountIdentifyRequests(ctx, library.ID); err != nil || n != 0 {
		t.Fatalf("identify requests after job = %d, %v; want 0", n, err)
	}
	if finished != 1 {
		t.Fatalf("finish hooks ran %d times, want 1", finished)
	}
	done, err := st.Job(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.Progress.Message != "Identification complete" {
		t.Fatalf("completed job message = %q", done.Progress.Message)
	}
}
