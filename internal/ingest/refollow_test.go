package ingest

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// Following a feed again after an unfollow picks up the downloads the first
// follow left: they are neither listed nor downloaded twice. Another feed that
// happens to use the same GUID does not take them.
func TestRefollowKeepsEarlierDownloads(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	fs := newFeedServer(t)
	fs.enclosures["one.mp3"] = []byte("episode-payload")
	fs.setFeed(fs.item("1", "Episode One", "one.mp3"))
	root := t.TempDir()
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	follow := func(feedRoot string) store.SubscriptionEntry {
		t.Helper()
		sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{
			LibraryID: "library-local", FeedURL: fs.server.URL + "/feed.xml", Root: feedRoot,
		}, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		runPoll(t, st, Handler(poller))
		entries, err := st.SubscriptionEntries(ctx, sub.ID)
		if err != nil || len(entries) != 1 {
			t.Fatalf("entries = %+v, %v", entries, err)
		}
		return entries[0]
	}
	unfollow := func(entry store.SubscriptionEntry) {
		t.Helper()
		if _, err := st.RemoveSubscription(ctx, entry.SubscriptionID); err != nil {
			t.Fatal(err)
		}
	}

	first := follow(root)
	// The scan attaches the download to the entry's Media.
	if _, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: filepath.Join(root, "Episode One.mp3"), Title: "Episode One",
		Container: "mp3", Codec: "mp3", Class: store.MediaClassAudio, ContentFingerprint: "sha256:one", SizeBytes: 15, ModTime: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	unfollow(first)

	again := follow(root)
	if again.MediaID != first.MediaID || !again.Downloaded || again.DownloadState != store.EntryDownloadDownloaded {
		t.Fatalf("entry after following again = %+v, want the download of %s", again, first.MediaID)
	}
	if names := dirEntries(t, root); !slices.Equal(names, []string{"Episode One.mp3"}) {
		t.Fatalf("files = %v, want the one download", names)
	}
	unfollow(again)

	fs.setFeed(fs.item("1", "Unrelated Pilot", "one.mp3"))
	if other := follow(t.TempDir()); other.MediaID == first.MediaID {
		t.Fatal("another feed's entry with the same GUID took the download")
	}
}
