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
	missing   bool
	published int
	checks    int
}

func (f *fakeContainerPublisher) PublishContainer(context.Context, store.Subscription, scrape.FeedDocument, []scrape.FeedEntry) error {
	f.published++
	f.missing = false
	return nil
}

func (f *fakeContainerPublisher) ContainerMissing(context.Context, store.Subscription) (bool, error) {
	f.checks++
	return f.missing, nil
}

// TestPollRefetchesWhenContainerMissing covers CORE-3555: a Subscription
// whose validators predate its container must not keep answering 304.
func TestPollRefetchesWhenContainerMissing(t *testing.T) {
	const etag = `"unchanged"`
	requests := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("If-None-Match")
		requests <- got
		w.Header().Set("ETag", etag)
		if got == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(`<rss><channel><title>Feed</title><item><guid>one</guid><title>Entry</title><enclosure url="https://x/one.mp3" type="audio/mpeg"/></item></channel></rss>`))
	}))
	t.Cleanup(server.Close)

	ctx := context.Background()
	st := storetest.Open(t)
	sub := addHealthSubscription(t, st, server.URL)
	engine := scrape.New(scrape.WithInsecureLoopback())
	poll := func(p *Poller, wantETag string) {
		t.Helper()
		current := reloadSubscription(t, st, sub.ID)
		now := time.Now().UTC()
		if current.Health.NextPollAt.After(now) {
			now = current.Health.NextPollAt
		}
		p.now = func() time.Time { return now }
		if _, err := p.pollGuarded(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-requests:
			if got != wantETag {
				t.Fatalf("If-None-Match = %q, want %q", got, wantETag)
			}
		default:
			t.Fatal("poll made no feed request")
		}
	}

	// A poll from before containers existed leaves real validators.
	poll(NewPoller(st, engine), "")
	if stored := reloadSubscription(t, st, sub.ID); stored.ETag != etag {
		t.Fatalf("stored ETag = %q", stored.ETag)
	}

	containers := &fakeContainerPublisher{missing: true}
	poller := NewPoller(st, engine)
	poller.SetContainerPublisher(containers)
	poll(poller, "")
	if containers.published != 1 {
		t.Fatalf("missing container: published %d times", containers.published)
	}
	if stored := reloadSubscription(t, st, sub.ID); stored.ETag != etag {
		t.Fatalf("validators after publish = %q", stored.ETag)
	}

	// Once the container exists the validators are reused again.
	poll(poller, etag)
	if containers.published != 1 || containers.checks != 2 {
		t.Fatalf("present container: published %d, checks %d", containers.published, containers.checks)
	}
}
