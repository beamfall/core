package ingest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type fakeContainerPublisher struct {
	missing      bool
	missingCalls int
	publishCalls int
}

func (f *fakeContainerPublisher) PublishContainer(_ context.Context, _ store.Subscription, _ scrape.FeedDocument, _ []scrape.FeedEntry) error {
	f.publishCalls++
	f.missing = false
	return nil
}

func (f *fakeContainerPublisher) ContainerMissing(_ context.Context, _ store.Subscription) (bool, error) {
	f.missingCalls++
	return f.missing, nil
}

func TestPollNotModifiedClearsValidatorsWhenContainerMissing(t *testing.T) {
	const etag = `"v1"`
	const lastModified = "Mon, 02 Jan 2006 15:04:05 GMT"
	type validators struct{ etag, lastModified string }
	var requests []validators

	start := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	body := rssWithDates(`<ttl>120</ttl>`, start.Add(-time.Hour))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := validators{r.Header.Get("If-None-Match"), r.Header.Get("If-Modified-Since")}
		requests = append(requests, got)
		w.Header().Set("ETag", etag)
		w.Header().Set("Last-Modified", lastModified)
		if got.etag == etag || got.lastModified == lastModified {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	ctx := context.Background()
	st := storetest.Open(t)
	sub := addHealthSubscription(t, st, server.URL+"/feed.xml")
	clock := &testClock{now: start}
	engine := scrape.New(scrape.WithInsecureLoopback())

	// Poll 1: before ContainerPublisher existed, stores ETag/Last-Modified and 2h TTL schedule.
	legacyPoller := healthPoller(st, engine, clock)
	if _, err := legacyPoller.pollSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	sub = reloadSubscription(t, st, sub.ID)
	if sub.ETag != etag || sub.LastModified != lastModified {
		t.Fatalf("seed validators = %q, %q, want %q, %q", sub.ETag, sub.LastModified, etag, lastModified)
	}
	if got := sub.Health.NextPollAt.Sub(start); got != 2*time.Hour {
		t.Fatalf("initial interval = %v, want 2h", got)
	}

	publisher := &fakeContainerPublisher{missing: true}
	poller := healthPoller(st, engine, clock)
	poller.SetContainerPublisher(publisher)

	// Poll 2: 304 + container missing clears stored validators while preserving the 2h adaptive interval.
	t2 := start.Add(2 * time.Hour)
	clock.Set(t2)
	if _, err := poller.pollSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	sub = reloadSubscription(t, st, sub.ID)
	if len(requests) != 2 || requests[1] != (validators{etag, lastModified}) {
		t.Fatalf("poll 2 validators = %+v, want %+v", requests, validators{etag, lastModified})
	}
	if publisher.missingCalls != 1 || publisher.publishCalls != 0 {
		t.Fatalf("after 304 missing: missingCalls=%d publishCalls=%d, want 1, 0", publisher.missingCalls, publisher.publishCalls)
	}
	if sub.ETag != "" || sub.LastModified != "" {
		t.Fatalf("304 with missing container kept validators: %q, %q", sub.ETag, sub.LastModified)
	}
	state, ok, err := st.SubscriptionPollState(ctx, sub.ID)
	if err != nil || !ok || state.ETag != "" || state.LastModified != "" {
		t.Fatalf("poll state after clearing validators = %+v, found %t, err %v", state, ok, err)
	}
	if got := sub.Health.NextPollAt.Sub(t2); got != 2*time.Hour {
		t.Fatalf("304 missing-container interval = %v, want 2h", got)
	}

	// Poll 3: next poll fetches the body unconditionally and publishes the container.
	t3 := t2.Add(2 * time.Hour)
	clock.Set(t3)
	if _, err := poller.pollSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	sub = reloadSubscription(t, st, sub.ID)
	if len(requests) != 3 || requests[2] != (validators{}) {
		t.Fatalf("poll 3 validators = %+v, want empty unconditional refetch", requests)
	}
	if publisher.publishCalls != 1 {
		t.Fatalf("publishCalls = %d, want 1", publisher.publishCalls)
	}
	if sub.ETag != etag || sub.LastModified != lastModified {
		t.Fatalf("validators after publish = %q, %q, want %q, %q", sub.ETag, sub.LastModified, etag, lastModified)
	}

	// Poll 4: 304 + container present keeps validators and adaptive interval without republishing.
	t4 := t3.Add(2 * time.Hour)
	clock.Set(t4)
	if _, err := poller.pollSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	sub = reloadSubscription(t, st, sub.ID)
	if len(requests) != 4 || requests[3] != (validators{etag, lastModified}) {
		t.Fatalf("poll 4 validators = %+v, want %+v", requests, validators{etag, lastModified})
	}
	if publisher.missingCalls != 2 || publisher.publishCalls != 1 {
		t.Fatalf("after 304 present: missingCalls=%d publishCalls=%d, want 2, 1", publisher.missingCalls, publisher.publishCalls)
	}
	if sub.ETag != etag || sub.LastModified != lastModified {
		t.Fatalf("304 with container present dropped validators: %q, %q", sub.ETag, sub.LastModified)
	}
	state, ok, err = st.SubscriptionPollState(ctx, sub.ID)
	if err != nil || !ok || state.ETag != etag || state.LastModified != lastModified {
		t.Fatalf("poll state after 304 present = %+v, found %t, err %v", state, ok, err)
	}
	if got := sub.Health.NextPollAt.Sub(t4); got != 2*time.Hour {
		t.Fatalf("304 present-container interval = %v, want 2h", got)
	}
}
