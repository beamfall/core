package ingest

import (
	"context"
	"slices"

	"testing"
	"time"

	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestPollBatchesNewEntryNotificationsAndDeduplicatesAfterRestart(t *testing.T) {
	ctx := t.Context()
	dir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dir)
	fs := newFeedServer(t)
	now := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)
	sub, err := st.AddSubscription(ctx, store.Subscription{
		LibraryID: "library-local", FeedURL: fs.server.URL + "/feed.xml", Root: t.TempDir(),
	}, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	const profile = "profile-default"
	if err := st.SetFollow(ctx, profile, sub.ID, true, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSubscriptionDownloadPolicy(ctx, sub.ID, store.SubscriptionPolicy{Policy: store.DownloadPolicyStreamOnly}); err != nil {
		t.Fatal(err)
	}
	setFollow := func(on bool) {
		t.Helper()
		if err := st.SetFollowNotifications(ctx, profile, sub.ID, on); err != nil {
			t.Fatal(err)
		}
	}
	setProfile := func(settings store.SubscriptionNotificationSettings) {
		t.Helper()
		if err := st.SetSubscriptionNotificationSettings(ctx, profile, settings); err != nil {
			t.Fatal(err)
		}
	}
	var pushed []store.Notification
	newPoller := func() *Poller {
		p := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
		p.now = func() time.Time { return now }
		p.SetNewEntryNotifier(func(_ context.Context, batch []store.Notification) {
			pushed = append(pushed, batch...)
		})
		return p
	}
	p := newPoller()
	var feed string
	poll := func(items string) {
		t.Helper()
		now = now.Add(time.Minute)
		feed = items + feed
		fs.setFeed(feed)
		if count, err := p.pollSubscription(ctx, sub); err != nil || count != 0 {
			t.Fatalf("stream-only poll downloads=%d, err=%v", count, err)
		}
	}
	visible := store.LibraryFilter{AllowedIDs: []store.LibraryID{sub.LibraryID}}
	inbox := func(want int) []store.Notification {
		t.Helper()
		rows, err := st.ListNotifications(ctx, profile, visible, false, 10)
		if err != nil || len(rows) != want {
			t.Fatalf("inbox rows=%+v, err=%v, want %d rows", rows, err, want)
		}
		return rows
	}

	setFollow(true)
	setProfile(store.SubscriptionNotificationSettings{Enabled: true})
	poll(fs.item("seed", "Back catalogue", "seed.mp3"))
	inbox(0)

	setProfile(store.SubscriptionNotificationSettings{})
	poll(fs.item("global-off", "Global opt-out", "a.mp3"))
	setProfile(store.SubscriptionNotificationSettings{Enabled: true})
	setFollow(false)
	poll(fs.item("follow-off", "Follow opt-out", "b.mp3"))
	inbox(0)
	if len(pushed) != 0 {
		t.Fatalf("before opt-in, pushed %d events", len(pushed))
	}

	setFollow(true)
	poll(fs.item("newest", "Newest", "c.mp3") + fs.item("another", "Another", "d.mp3"))
	n := inbox(1)[0]
	if len(pushed) != 1 || pushed[0].ID != n.ID || n.Kind != store.NotificationSubscriptionNew || n.MediaCount != 2 ||
		n.Ref != string(store.SubscriptionEntryMediaID(sub.LibraryID, sub.ID, "newest")) {
		t.Fatalf("inbox event=%+v, pushes=%+v", n, pushed)
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dir)
	p = newPoller()
	poll("")
	inbox(1)
	if len(pushed) != 1 {
		t.Fatalf("replay after restart pushed %d events", len(pushed))
	}

	// The poll clock is 06:00 local, inside the overnight interval.
	setProfile(store.SubscriptionNotificationSettings{Enabled: true, QuietStart: "22:00", QuietEnd: "07:00", TimeZone: "America/Toronto"})
	poll(fs.item("during-quiet", "Quiet arrival", "q.mp3"))
	inbox(2)
	if len(pushed) != 1 {
		t.Fatalf("quiet hours pushed %d events", len(pushed))
	}

	if err := st.SetFollow(ctx, profile, sub.ID, false, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SetFollow(ctx, profile, sub.ID, true, now); err != nil {
		t.Fatal(err)
	}
	setProfile(store.SubscriptionNotificationSettings{Enabled: true})
	poll(fs.item("after-refollow", "Fresh follow", "f.mp3"))
	inbox(2)
	if len(pushed) != 1 {
		t.Fatalf("refollow incorrectly restored push consent: got %d events", len(pushed))
	}
	setFollow(true)
	if err := st.TrashMedia(ctx, store.MediaID(n.Ref), visible); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.NotificationByID(ctx, n.ID, profile, visible); ok || err != nil {
		t.Fatalf("trashed Media's event is visible: ok=%v, err=%v", ok, err)
	}
	purged, err := st.PurgeTrashedMediaBefore(ctx, time.Now().Add(time.Hour))
	if err != nil || !slices.Contains(purged, store.MediaID(n.Ref)) {
		t.Fatalf("purge did not remove event destination: purged=%v, err=%v", purged, err)
	}
	poll("")
	if _, err := st.Media(ctx, store.MediaID(n.Ref), visible); err != nil {
		t.Fatalf("poll did not recatalogue purged Media: %v", err)
	}
	inbox(1)
	if len(pushed) != 1 {
		t.Fatalf("recataloguing purged Media pushed %d events", len(pushed))
	}
}
