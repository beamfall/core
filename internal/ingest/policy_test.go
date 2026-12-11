package ingest

import (
	"context"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// addDownloadAllSubscription adds a Subscription with the `everything`
// policy: the download-mechanics tests predate download policies and expect
// the whole feed on disk (the store default, new-only, skips the back
// catalogue).
func addDownloadAllSubscription(ctx context.Context, st *store.Store, subscription store.Subscription, now time.Time) (store.Subscription, error) {
	added, err := st.AddSubscription(ctx, subscription, now)
	if err != nil {
		return added, err
	}
	if err := st.SetSubscriptionDownloadPolicy(ctx, added.ID, store.SubscriptionPolicy{Policy: store.DownloadPolicyEverything}); err != nil {
		return added, err
	}
	return st.Subscription(ctx, added.ID)
}

// advancePollClock moves the poller's clock past the next scheduled poll, so
// a test can poll a healthy feed again right away.
func advancePollClock(p *Poller) {
	at := p.now().Add(DefaultPollInterval + time.Minute)
	p.now = func() time.Time { return at }
}

// Switching to everything downloads entries the feed no longer lists but the
// catalogue still holds; the confirmation counts their bytes (CORE-3042).
func TestEverythingDownloadsCatalogueOnlyEntries(t *testing.T) {
	fs := newFeedServer(t)
	st, sub, poller := healthFixture(t, fs.server.URL+"/feed.xml")
	ctx := t.Context()
	if err := st.SetSubscriptionDownloadPolicy(ctx, sub.ID, store.SubscriptionPolicy{Policy: store.DownloadPolicyStreamOnly}); err != nil {
		t.Fatal(err)
	}
	fs.enclosures["old.mp3"] = []byte("old-payload")
	fs.enclosures["new.mp3"] = []byte("new-payload")
	fs.setFeed(fs.item("g-new", "New", "new.mp3") + fs.item("g-old", "Old", "old.mp3"))
	sub, err := st.Subscription(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := poller.pollSubscription(ctx, sub); err != nil || count != 0 {
		t.Fatalf("stream-only poll count = %d, %v", count, err)
	}

	// The old entry rolls out of the feed; only the catalogue keeps it.
	fs.setFeed(fs.item("g-new", "New", "new.mp3"))
	if err := st.SetSubscriptionDownloadPolicy(ctx, sub.ID, store.SubscriptionPolicy{Policy: store.DownloadPolicyEverything}); err != nil {
		t.Fatal(err)
	}
	advancePollClock(poller)
	sub, err = st.Subscription(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := poller.pollSubscription(ctx, sub); err != nil || count != 2 {
		t.Fatalf("everything poll count = %d, %v; want both entries", count, err)
	}
	if fs.hits("old.mp3") != 1 || fs.hits("new.mp3") != 1 {
		t.Fatalf("hits old = %d, new = %d; want 1 each", fs.hits("old.mp3"), fs.hits("new.mp3"))
	}
	seen, err := st.SubscriptionSeenGUIDs(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !seen["g-old"] || !seen["g-new"] {
		t.Fatalf("seen = %v, want g-old and g-new", seen)
	}
}

// One poll downloads at most pollBudget bytes; the rest wait for the next
// poll, which refetches the full feed instead of taking a 304 (CORE-3043).
func TestPollStopsAtDownloadBudgetAndResumesNextPoll(t *testing.T) {
	fs := newFeedServer(t)
	st, sub, poller := healthFixture(t, fs.server.URL+"/feed.xml")
	ctx := t.Context()
	if err := st.SetSubscriptionDownloadPolicy(ctx, sub.ID, store.SubscriptionPolicy{Policy: store.DownloadPolicyEverything}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one.mp3", "two.mp3", "three.mp3"} {
		fs.enclosures[name] = []byte("ten bytes!")
	}
	fs.setFeed(fs.item("g1", "One", "one.mp3") + fs.item("g2", "Two", "two.mp3") + fs.item("g3", "Three", "three.mp3"))
	poller.pollBudget = 20
	sub, err := st.Subscription(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := poller.pollSubscription(ctx, sub); err != nil || count != 2 {
		t.Fatalf("first poll count = %d, %v; want 2 within the budget", count, err)
	}
	if fs.hits("three.mp3") != 0 {
		t.Fatal("first poll downloaded past its budget")
	}

	advancePollClock(poller)
	sub, err = st.Subscription(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := poller.pollSubscription(ctx, sub); err != nil || count != 1 {
		t.Fatalf("second poll count = %d, %v; want the deferred entry", count, err)
	}
	if fs.hits("one.mp3") != 1 || fs.hits("two.mp3") != 1 || fs.hits("three.mp3") != 1 {
		t.Fatalf("hits = %d/%d/%d, want one each", fs.hits("one.mp3"), fs.hits("two.mp3"), fs.hits("three.mp3"))
	}
}
