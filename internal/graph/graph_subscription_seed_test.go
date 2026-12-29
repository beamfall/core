package graph

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ingest"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// fakeSeeder records Accept calls and marks the folder accepted in the store,
// as ingest.Seeder does after it commits the matched files.
type fakeSeeder struct {
	st       *store.Store
	accepted []string
}

func (f *fakeSeeder) Accept(ctx context.Context, libraryID store.LibraryID, folder, feedURL string) (store.SeedFolder, error) {
	f.accepted = append(f.accepted, folder+"|"+feedURL)
	row, _, err := f.st.SubscriptionSeedFolder(ctx, libraryID, folder)
	if err != nil {
		return store.SeedFolder{}, err
	}
	row.State = store.SeedFolderAccepted
	row.MatchedCount = row.FileCount
	if _, err := f.st.RecordSubscriptionSeedFolder(ctx, row, time.Now().UTC()); err != nil {
		return store.SeedFolder{}, err
	}
	return row, nil
}

// TestSubscriptionSeedFolderOverGraph pins CORE-2964's review surface: a
// Manager queues a seed of a folder inside a Library root, lists the pending
// proposals with matched and unmatched counts, accepts one on its proposed
// feed and skips another; a folder outside every root and a Viewer are refused.
func TestSubscriptionSeedFolderOverGraph(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{"/media/podcasts"}); err != nil {
		t.Fatal(err)
	}
	for _, row := range []store.SeedFolder{
		{LibraryID: "library-local", Folder: "/media/podcasts/alpha", State: store.SeedFolderPending,
			ProposedFeedURL: "https://feeds.example.com/alpha", ProposedTitle: "Alpha", FileCount: 10, StrongCount: 6, MatchedCount: 7},
		{LibraryID: "library-local", Folder: "/media/podcasts/beta", State: store.SeedFolderPending,
			ProposedFeedURL: "https://feeds.example.com/beta", ProposedTitle: "Beta", FileCount: 4, MatchedCount: 1},
	} {
		if _, err := st.RecordSubscriptionSeedFolder(ctx, row, now); err != nil {
			t.Fatal(err)
		}
	}
	handler := newTestHandlerWithStore(st)
	seeder := &fakeSeeder{st: st}
	handler.seeder = seeder

	seed := `mutation S($l: String!, $f: String!) { seedSubscriptionFolder(libraryID: $l, folder: $f) { id kind } }`
	var job JobInfo
	execGraph(t, handler, authorizeManager, seed, map[string]any{"l": "library-local", "f": "/media/podcasts/"}, "seedSubscriptionFolder", &job)
	if job.ID == "" || job.Kind != string(ingest.SeedJobKind) {
		t.Fatalf("seed job = %+v, want a %s job", job, ingest.SeedJobKind)
	}
	resp := postGraphJSON(t, handler, authorizeManager, seed, map[string]any{"l": "library-local", "f": "/elsewhere"})
	if len(resp.Errors) == 0 || !strings.Contains(resp.Errors[0].Message, "not inside a Library root") {
		t.Fatalf("outside-root seed errors = %+v", resp.Errors)
	}
	resp = postGraphJSON(t, handler, authorizeViewer, seed, map[string]any{"l": "library-local", "f": "/media/podcasts"})
	if len(resp.Errors) == 0 {
		t.Fatal("viewer seed succeeded, want a Manager-only refusal")
	}

	list := `query L($l: String!) { subscriptionSeedFolders(libraryID: $l) { folder state proposedTitle matchedCount unmatchedCount } }`
	var listed []SeedFolderInfo
	execGraph(t, handler, authorizeManager, list, map[string]any{"l": "library-local"}, "subscriptionSeedFolders", &listed)
	if len(listed) != 2 || listed[0].ProposedTitle != "Alpha" || listed[0].MatchedCount != 7 || listed[0].UnmatchedCount != 3 ||
		listed[1].UnmatchedCount != 3 || listed[1].State != string(store.SeedFolderPending) {
		t.Fatalf("seed folders = %+v", listed)
	}

	accept := `mutation A($l: String!, $f: String!) { acceptSubscriptionSeedFolder(libraryID: $l, folder: $f) { folder state unmatchedCount } }`
	var accepted SeedFolderInfo
	execGraph(t, handler, authorizeManager, accept, map[string]any{"l": "library-local", "f": "/media/podcasts/alpha"}, "acceptSubscriptionSeedFolder", &accepted)
	if accepted.State != string(store.SeedFolderAccepted) || accepted.UnmatchedCount != 0 {
		t.Fatalf("accepted = %+v", accepted)
	}
	if len(seeder.accepted) != 1 || seeder.accepted[0] != "/media/podcasts/alpha|https://feeds.example.com/alpha" {
		t.Fatalf("seeder calls = %v, want alpha on its proposed feed", seeder.accepted)
	}
	resp = postGraphJSON(t, handler, authorizeManager, accept, map[string]any{"l": "library-local", "f": "/media/podcasts/alpha"})
	if len(resp.Errors) == 0 || !strings.Contains(resp.Errors[0].Message, "no pending seed folder") {
		t.Fatalf("second accept errors = %+v", resp.Errors)
	}

	skip := `mutation K($l: String!, $f: String!) { skipSubscriptionSeedFolder(libraryID: $l, folder: $f) { folder state } }`
	var skipped SeedFolderInfo
	execGraph(t, handler, authorizeManager, skip, map[string]any{"l": "library-local", "f": "/media/podcasts/beta"}, "skipSubscriptionSeedFolder", &skipped)
	if skipped.State != string(store.SeedFolderSkipped) || skipped.Folder != "/media/podcasts/beta" {
		t.Fatalf("skipped = %+v", skipped)
	}
}
