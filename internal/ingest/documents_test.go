package ingest

import (
	"context"
	"errors"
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
