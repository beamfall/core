package ingest

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type refollowEntry struct{ guid, title, description, published string }

func (e refollowEntry) item(server string) string {
	item := fmt.Sprintf(`<item><guid>%s</guid><title>%s</title><enclosure url="%s/files/one.mp3" type="audio/mpeg"/>`, e.guid, e.title, server)
	if e.description != "" {
		item += "<description>" + e.description + "</description>"
	}
	if e.published != "" {
		item += "<pubDate>" + e.published + "</pubDate>"
	}
	return item + "</item>"
}

// Following a feed again after an unfollow picks up the download the first
// follow left, with its playback progress, and does not fetch it again. A
// different feed that reuses the same GUID, title, description, date and
// folder gets its own Media.
func TestRefollowTakesOverOnlyItsOwnDownload(t *testing.T) {
	original := refollowEntry{"1", "Entry 1", "The harbour at night.", "Tue, 10 Nov 2026 23:30:00 -0500"}
	with := func(change func(*refollowEntry)) refollowEntry {
		entry := original
		change(&entry)
		return entry
	}
	for name, tc := range map[string]struct {
		again     refollowEntry
		otherFeed bool
		otherRoot bool
		same      bool
	}{
		"same feed":                          {again: original, same: true},
		"same feed without description/date": {again: with(func(e *refollowEntry) { e.description = ""; e.published = "" }), same: true},
		"same feed updated title":            {again: with(func(e *refollowEntry) { e.title = "Entry 1 (remastered)" }), same: true},
		"different feed identical metadata":  {again: original, otherFeed: true},
		"same feed another folder":           {again: original, otherRoot: true},
	} {
		t.Run(name, func(t *testing.T) {
			st := storetest.Open(t)
			ctx := context.Background()
			fs := newFeedServer(t)
			fs.enclosures["one.mp3"] = []byte("audio-payload")
			poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
			follow := func(srv *feedServer, entry refollowEntry, root string) store.SubscriptionEntry {
				t.Helper()
				srv.setFeed(entry.item(srv.server.URL))
				sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{
					LibraryID: "library-local", FeedURL: srv.server.URL + "/feed.xml", Root: root,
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

			root := t.TempDir()
			first := follow(fs, original, root)
			if _, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
				LibraryID: "library-local", Path: filepath.Join(root, "Entry 1.mp3"), Title: "Entry 1",
				Container: "mp3", Codec: "mp3", Class: store.MediaClassAudio, ContentFingerprint: "sha256:one", SizeBytes: 13, ModTime: time.Now().UTC(),
			}); err != nil {
				t.Fatal(err)
			}
			resume := true
			if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
				ProfileID: "profile-default", MediaID: first.MediaID, PositionSeconds: 600, DurationSeconds: 3600,
			}, false, store.ResumePolicy{Class: store.MediaClassAudio, Override: &resume}); err != nil {
				t.Fatal(err)
			}
			if _, err := st.RemoveSubscription(ctx, first.SubscriptionID); err != nil {
				t.Fatal(err)
			}

			secondServer := fs
			if tc.otherFeed {
				secondServer = newFeedServer(t)
				secondServer.enclosures["one.mp3"] = []byte("other-audio-payload")
			}
			if tc.otherRoot {
				root = t.TempDir()
			}
			second := follow(secondServer, tc.again, root)
			progress, found, err := st.PlaybackProgressFor(ctx, "profile-default", second.MediaID)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.same {
				if second.MediaID == first.MediaID || found {
					t.Fatalf("took over the first feed's download: %+v, progress %+v", second, progress)
				}
				return
			}
			if second.MediaID != first.MediaID || !second.Downloaded || second.DownloadState != store.EntryDownloadDownloaded {
				t.Fatalf("entry after following again = %+v, want the download of %s", second, first.MediaID)
			}
			if !found || progress.PositionSeconds != 600 {
				t.Fatalf("progress = %+v (found %v), want 600 s", progress, found)
			}
			if names := dirEntries(t, root); !slices.Equal(names, []string{"Entry 1.mp3"}) {
				t.Fatalf("files = %v, want the one download", names)
			}
		})
	}
}
