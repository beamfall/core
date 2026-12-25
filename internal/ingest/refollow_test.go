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

type refollowEpisode struct{ guid, title, description, published string }

func (e refollowEpisode) item(server string) string {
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
// follow left, with its playback progress, and does not fetch it again. A feed
// that only resembles the first one gets its own Media.
func TestRefollowTakesOverOnlyItsOwnDownload(t *testing.T) {
	original := refollowEpisode{"1", "Episode 1", "The harbour at night.", "Tue, 10 Nov 2026 23:30:00 -0500"}
	with := func(change func(*refollowEpisode)) refollowEpisode {
		episode := original
		change(&episode)
		return episode
	}
	for name, tc := range map[string]struct {
		again     refollowEpisode
		otherRoot bool
		noDate    bool
		same      bool
	}{
		"same feed":               {again: original, same: true},
		"another show":            {again: with(func(e *refollowEpisode) { e.description = "Bread for beginners." })},
		"another date":            {again: with(func(e *refollowEpisode) { e.published = "Tue, 17 Nov 2026 23:30:00 -0500" })},
		"another title":           {again: with(func(e *refollowEpisode) { e.title = "Pilot" })},
		"another folder":          {again: original, otherRoot: true},
		"no description to match": {again: with(func(e *refollowEpisode) { e.description = "" })},
		"no date in the feed":     {again: with(func(e *refollowEpisode) { e.published = "" })},
		"no date on the download": {again: original, noDate: true},
	} {
		t.Run(name, func(t *testing.T) {
			st := storetest.Open(t)
			ctx := context.Background()
			fs := newFeedServer(t)
			fs.enclosures["one.mp3"] = []byte("episode-payload")
			poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
			follow := func(episode refollowEpisode, root string) store.SubscriptionEntry {
				t.Helper()
				fs.setFeed(episode.item(fs.server.URL))
				sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{
					LibraryID: "library-local", FeedURL: fs.server.URL + "/feed.xml", Root: root,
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
			first := follow(original, root)
			// The scan attaches the download to the entry's Media, and the
			// poll writes the plugin's date field (CORE-3860).
			if _, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
				LibraryID: "library-local", Path: filepath.Join(root, "Episode 1.mp3"), Title: "Episode 1",
				Container: "mp3", Codec: "mp3", Class: store.MediaClassAudio, ContentFingerprint: "sha256:one", SizeBytes: 15, ModTime: time.Now().UTC(),
			}); err != nil {
				t.Fatal(err)
			}
			if !tc.noDate {
				if err := st.UpsertMediaFieldsWithSource(ctx, first.MediaID, []store.MediaField{{
					Name: "date", Type: store.EntityFieldDate, Date: time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC),
				}}, store.MutationSourceHydrated); err != nil {
					t.Fatal(err)
				}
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

			if tc.otherRoot {
				root = t.TempDir()
			}
			second := follow(tc.again, root)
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
			if names := dirEntries(t, root); !slices.Equal(names, []string{"Episode 1.mp3"}) {
				t.Fatalf("files = %v, want the one download", names)
			}
		})
	}
}
