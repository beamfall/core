//go:build io_e2e

package ioe2e

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/beamfall/core/internal/apptest"
)

// TestFsIngestMoveJourney configures a feed Subscription over HTTP against a
// loopback RSS + enclosure double, enqueues and drains the durable
// subscription-poll job via App.RunPendingJobs, and asserts the durable
// on-disk effect of ingest's staged atomic move (internal/ingest/ingest.go:
// downloadToStage os.Rename + publishStagedPayload link/cleanup): the
// enclosure lands at its managed target path with the served bytes and no
// staging/temp file remains in the Subscription root.
//
// io:fs-ingest-move
func TestFsIngestMoveJourney(t *testing.T) {
	wantPayload := []byte("ioe2e-ingest-move-enclosure-payload-0123456789")

	var (
		feedHits      atomic.Int32
		enclosureHits atomic.Int32
		srv           *httptest.Server
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/feed.xml", func(w http.ResponseWriter, r *http.Request) {
		feedHits.Add(1)
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>`+
			`<rss version="2.0"><channel><title>Sample Feed</title>`+
			`<item><title>First Entry</title><guid>guid-ingest-move-1</guid>`+
			`<enclosure url="%s/files/one.mp3" type="audio/mpeg" length="%d"/></item>`+
			`</channel></rss>`, srv.URL, len(wantPayload))
	})
	mux.HandleFunc("/files/one.mp3", func(w http.ResponseWriter, r *http.Request) {
		enclosureHits.Add(1)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(wantPayload)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	h := apptest.Boot(t, apptest.WithInsecureLoopbackScrape())
	client := devManagerHeaders(h.Client)

	subRoot := t.TempDir()
	addQuery := `mutation($libraryID:String!,$feedURL:String!,$root:String!){ addSubscription(libraryID:$libraryID, feedURL:$feedURL, root:$root){ id } }`
	resp := client.POST("/api/graphql", "application/json",
		graphqlBody(t, addQuery, map[string]any{
			"libraryID": "library-local",
			"feedURL":   srv.URL + "/feed.xml",
			"root":      subRoot,
		}))
	var added struct {
		Data struct {
			AddSubscription struct {
				ID string `json:"id"`
			} `json:"addSubscription"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	resp.JSON(&added)
	if len(added.Errors) != 0 || added.Data.AddSubscription.ID == "" {
		t.Fatalf("addSubscription failed: %s", resp.Body())
	}
	subID := added.Data.AddSubscription.ID

	if err := h.App.EnqueueSubscriptionPoll(ctx(t)); err != nil {
		t.Fatalf("EnqueueSubscriptionPoll: %v", err)
	}
	n, err := h.App.RunPendingJobs(ctx(t))
	if err != nil {
		t.Fatalf("RunPendingJobs (subscription-poll failed): %v", err)
	}
	if n < 1 {
		t.Fatalf("RunPendingJobs ran %d jobs, want >=1", n)
	}

	if got := feedHits.Load(); got < 1 {
		t.Fatalf("feed double hit %d times, want >=1", got)
	}
	if got := enclosureHits.Load(); got != 1 {
		t.Fatalf("enclosure double hit %d times, want 1", got)
	}

	const wantName = "First Entry.mp3"
	target := filepath.Join(subRoot, wantName)
	gotBytes, err := os.ReadFile(target) // #nosec G304 -- test-owned temp path
	if err != nil {
		t.Fatalf("ingested enclosure missing at %s: %v", target, err)
	}
	if !bytes.Equal(gotBytes, wantPayload) {
		t.Fatalf("ingested file %s holds %d bytes, want served %d bytes", target, len(gotBytes), len(wantPayload))
	}

	entries, err := os.ReadDir(subRoot)
	if err != nil {
		t.Fatalf("read subscription root %s: %v", subRoot, err)
	}
	if len(entries) != 1 || entries[0].Name() != wantName {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Fatalf("subscription root entries = %v, want only [%s] (no leftover temp/staging files)", names, wantName)
	}

	entriesQuery := `query($subscriptionID:String!){ subscriptionEntries(subscriptionID:$subscriptionID){ title } }`
	resp = client.POST("/api/graphql", "application/json",
		graphqlBody(t, entriesQuery, map[string]any{"subscriptionID": subID}))
	var entriesOut struct {
		Data struct {
			SubscriptionEntries []struct {
				Title string `json:"title"`
			} `json:"subscriptionEntries"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	resp.JSON(&entriesOut)
	if len(entriesOut.Errors) != 0 {
		t.Fatalf("subscriptionEntries errors: %+v", entriesOut.Errors)
	}
	if got := entriesOut.Data.SubscriptionEntries; len(got) != 1 || got[0].Title != "First Entry" {
		t.Fatalf("subscriptionEntries = %+v, want 1 entry titled First Entry", got)
	}
}
