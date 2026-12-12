package ingest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type fakeDocumentPublisher struct {
	calls int
	data  []byte
	guids []string
	err   error
}

func (f *fakeDocumentPublisher) PublishDocuments(_ context.Context, _ store.Subscription, data []byte, document scrape.FeedDocument) error {
	f.calls++
	f.data = data
	f.guids = f.guids[:0]
	for _, entry := range document.Entries {
		f.guids = append(f.guids, entry.GUID)
	}
	return f.err
}

func TestPollPublishesItemDocumentsAndRetriesOnFailure(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	fs := newFeedServer(t)
	fs.enclosures["one.mp3"] = []byte("first-payload")
	fs.setFeed(fs.item("guid-1", "First Entry", "one.mp3"))
	sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      t.TempDir(),
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	publisher := &fakeDocumentPublisher{err: errors.New("transcript fetch failed")}
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	poller.SetDocumentPublisher(publisher)
	runPoll(t, st, Handler(poller))

	if publisher.calls != 1 || !strings.Contains(string(publisher.data), "guid-1") || len(publisher.guids) != 1 || publisher.guids[0] != "guid-1" {
		t.Fatalf("publisher = %+v", publisher)
	}
	polled, err := st.Subscription(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if polled.ETag != "" || polled.LastModified != "" {
		t.Fatalf("a failed document pass must drop the validators: %+v", polled)
	}
}

func TestPollBackfillsDocumentsBeforeReusingValidators(t *testing.T) {
	const etag = `"unchanged"`
	const lastModified = "Mon, 02 Jan 2006 15:04:05 GMT"
	type validators struct{ etag, lastModified string }
	requests := make(chan validators, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := validators{r.Header.Get("If-None-Match"), r.Header.Get("If-Modified-Since")}
		requests <- got
		w.Header().Set("ETag", etag)
		w.Header().Set("Last-Modified", lastModified)
		if got.etag == etag || got.lastModified == lastModified {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(`<rss><channel><title>Feed</title><item><guid>one</guid><title>Entry</title></item></channel></rss>`))
	}))
	t.Cleanup(server.Close)

	ctx := context.Background()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	sub := addHealthSubscription(t, st, server.URL)
	engine := scrape.New(scrape.WithInsecureLoopback())
	poll := func(p *Poller, want validators) {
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
			if got != want {
				t.Fatalf("request validators = %+v, want %+v", got, want)
			}
		default:
			t.Fatal("poll made no feed request")
		}
	}

	// A poll from before the publisher was wired leaves real validators.
	poll(NewPoller(st, engine), validators{})
	stored := reloadSubscription(t, st, sub.ID)
	if got := (validators{stored.ETag, stored.LastModified}); got != (validators{etag, lastModified}) {
		t.Fatalf("stored validators = %+v", got)
	}

	publisher := &fakeDocumentPublisher{err: errors.New("incomplete pass")}
	poller := NewPoller(st, engine)
	poller.SetDocumentPublisher(publisher)
	poll(poller, validators{})
	state, ok, err := st.SubscriptionPollState(ctx, sub.ID)
	if err != nil || !ok || state.DocumentsPublished || publisher.calls != 1 {
		t.Fatalf("incomplete poll state = %+v, found %t, error %v, calls %d", state, ok, err, publisher.calls)
	}

	publisher.err = nil
	poll(poller, validators{})
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	state, ok, err = st.SubscriptionPollState(ctx, sub.ID)
	if err != nil || !ok || !state.DocumentsPublished || publisher.calls != 2 {
		t.Fatalf("reopened poll state = %+v, found %t, error %v, calls %d", state, ok, err, publisher.calls)
	}
	restarted := NewPoller(st, engine)
	restarted.SetDocumentPublisher(publisher)
	poll(restarted, validators{etag, lastModified})
	if publisher.calls != 2 {
		t.Fatalf("304 invoked the publisher, got %d total calls", publisher.calls)
	}
}

func TestPollAcrossLibraryEncryptionLeavesNoCatalogState(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	const etag = `"feed"`
	const libraryID store.LibraryID = "library-local"
	requests := make(chan string, 2)
	flipBacking := make(chan struct{}, 1)
	flipBacking <- struct{}{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		validator := r.Header.Get("If-None-Match")
		requests <- validator
		select {
		case <-flipBacking:
			// The first request already passed the initial privacy check.
			if err := st.SetLibraryBacking(r.Context(), libraryID, true, true); err != nil {
				t.Errorf("change library backing: %v", err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		default:
		}
		w.Header().Set("ETag", etag)
		if validator == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(healthyFeed))
	}))
	t.Cleanup(server.Close)
	sub, err := st.AddSubscription(ctx, store.Subscription{
		LibraryID: libraryID, FeedURL: server.URL, Title: "Feed", Root: t.TempDir(),
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	publisher := &fakeDocumentPublisher{}
	poller.SetDocumentPublisher(publisher)
	// The Library turns encrypted while the first fetch is in flight, so its
	// catalog Subscription becomes unreachable (CORE-3811): the poll records
	// no catalog state and publishes nothing.
	if _, err := poller.pollSubscription(ctx, sub); !errors.Is(err, store.ErrSubscriptionNotFound) {
		t.Fatalf("poll across encryption = %v, want ErrSubscriptionNotFound", err)
	}
	if len(requests) != 1 || <-requests != "" {
		t.Fatal("initial poll did not make an unconditional request")
	}
	if _, found, err := st.SubscriptionPollState(ctx, sub.ID); err != nil || found || publisher.calls != 0 {
		t.Fatalf("poll state while encrypted found %t, error %v, calls %d", found, err, publisher.calls)
	}
	if _, err := st.Subscription(ctx, sub.ID); !errors.Is(err, store.ErrSubscriptionNotFound) {
		t.Fatalf("Subscription while encrypted = %v, want ErrSubscriptionNotFound", err)
	}
	if err := st.SetLibraryBacking(ctx, sub.LibraryID, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := poller.pollSubscription(ctx, reloadSubscription(t, st, sub.ID)); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 1 || <-requests != "" || publisher.calls != 1 {
		t.Fatalf("plaintext poll did not run a fresh document pass, calls %d", publisher.calls)
	}
}

type gatedDocumentPublisher struct {
	fakeDocumentPublisher
	available bool
}

func (g *gatedDocumentPublisher) DocumentsAvailable(context.Context, store.Subscription) bool {
	return g.available
}

// TestPollStaysConditionalWhileDocumentPluginIsUnavailable pins that a pending
// body no longer forces a full feed download every poll while the Library's
// plugin cannot repair it, and that repair resumes once the plugin returns.
func TestPollStaysConditionalWhileDocumentPluginIsUnavailable(t *testing.T) {
	const etag = `"unchanged"`
	requests := make(chan string, 8)
	var serverURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/one.mp3" {
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("first-payload"))
			return
		}
		got := r.Header.Get("If-None-Match")
		requests <- got
		w.Header().Set("ETag", etag)
		if got == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(`<rss><channel><title>Feed</title><item><guid>one</guid><title>Entry</title><enclosure url="` + serverURL + `/one.mp3" length="13" type="audio/mpeg"/></item></channel></rss>`))
	}))
	t.Cleanup(server.Close)
	serverURL = server.URL

	ctx := context.Background()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local", FeedURL: server.URL, Root: t.TempDir(),
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	publisher := &gatedDocumentPublisher{available: true}
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	poller.SetDocumentPublisher(publisher)
	poll := func(want string) {
		t.Helper()
		current := reloadSubscription(t, st, sub.ID)
		now := time.Now().UTC()
		if current.Health.NextPollAt.After(now) {
			now = current.Health.NextPollAt
		}
		poller.now = func() time.Time { return now }
		if _, err := poller.pollGuarded(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		if got := <-requests; got != want {
			t.Fatalf("If-None-Match = %q, want %q", got, want)
		}
	}
	poll("")
	entries, err := st.SubscriptionDocumentEntries(ctx, sub.ID)
	if err != nil || len(entries) != 1 || entries[0].MediaID == "" {
		t.Fatalf("document entries = %+v, %v", entries, err)
	}
	storetest.SeedUnpublishedMediaDocument(t, dataDir, store.MediaDocument{
		MediaID: entries[0].MediaID, Kind: "transcript", SourceURL: "https://example.test/t", MediaType: "text/plain",
		Body: []byte("body"), FetchedAt: time.Now().UTC(),
	})

	publisher.available = false
	poll(etag)
	poll(etag)
	publisher.available = true
	poll("")
}
