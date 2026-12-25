package ingest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// A download published while a scan of the same folder is under way, after the
// walk passed its place, is imported by one more scan.
func TestPollScansADownloadARunningScanPassed(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	fs := newFeedServer(t)
	fs.enclosures["one.mp3"] = []byte("episode-payload")
	fs.setFeed(fs.item("guid-1", "A First Entry", "one.mp3"))
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Z Last.mp3"), []byte("older"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local", FeedURL: fs.server.URL + "/feed.xml", Root: root,
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	job, err := scan.NewJob(scan.JobRequest{LibraryID: "library-local", Root: root, CreatedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnqueueJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	running, err := st.ClaimNextJob(ctx, "scan-worker", nil, time.Now().UTC())
	if err != nil || running.Kind != scan.JobKind {
		t.Fatalf("claim = %+v, %v", running, err)
	}
	handler := scan.Handler(st, nil, nil, nil, nil, nil)
	if _, err := handler(ctx, running); err != nil {
		t.Fatal(err)
	}

	// The walk is over but the job is not finished when the download lands.
	runPoll(t, st, Handler(NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))))
	if err := st.CompleteJob(ctx, running.ID, running.LeaseOwner, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	// The scan leaves files written in the last few seconds to a later pass.
	target := filepath.Join(root, "A First Entry.mp3")
	settled := time.Now().Add(-time.Minute)
	if err := os.Chtimes(target, settled, settled); err != nil {
		t.Fatal(err)
	}
	next, err := st.ClaimNextJob(ctx, "scan-worker", nil, time.Now().UTC())
	if err != nil || next.Kind != scan.JobKind {
		t.Fatalf("no scan followed the download: %+v, %v", next, err)
	}
	if _, err := handler(ctx, next); err != nil {
		t.Fatal(err)
	}
	ids, err := st.MediaIDsByFilePath(ctx, target)
	if err != nil || len(ids) != 1 {
		t.Fatalf("download was not imported: %v, %v", ids, err)
	}
}
