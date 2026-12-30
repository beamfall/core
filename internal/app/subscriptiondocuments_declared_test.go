package app

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// TestPublishDocumentsReadsDeclaredDocumentMap runs the production chain with
// no injected extensions: the bundle's ScraperSpec.DocumentMap, read through
// plugin.ScraperExtensionsOf, picks the item elements, and the real scrape
// engine fetches the linked documents from a test server. The compiled-in
// feed plugin's own declaration is exercised in cmd/beamfall, since
// internal/app may not import plugin modules.
func TestPublishDocumentsReadsDeclaredDocumentMap(t *testing.T) {
	t.Parallel()
	fetched := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched[r.URL.Path]++
		switch r.URL.Path {
		case "/a/chapters.json":
			w.Header().Set("Content-Type", "application/json+chapters")
			_, _ = io.WriteString(w, `{"version":"1.2.0","chapters":[{"startTime":0,"title":"Cold open"},{"startTime":95.5,"title":"Main topic"}]}`)
		case "/a/transcript.vtt":
			w.Header().Set("Content-Type", "text/vtt")
			_, _ = io.WriteString(w, "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nWelcome back\n\n00:00:03.000 --> 00:00:04.000\nto the feed\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	feed := `<?xml version="1.0"?>
<rss version="2.0" xmlns:x="urn:test"><channel><title>Feed</title>
<item><guid>a</guid><title>A</title><pubDate>Mon, 02 Jan 2006 15:04:05 GMT</pubDate>
  <x:chapters url="` + server.URL + `/a/chapters.json" type="application/json+chapters"/>
  <x:transcript url="` + server.URL + `/a/transcript.vtt" type="text/vtt"/>
</item>
</channel></rss>`

	bundle := plugin.Bundle{
		Scrapers: []plugin.ScraperSpec{{DocumentMap: map[string]plugin.DocumentMapping{
			plugin.DocumentKindChapters:   {Element: "x:chapters"},
			plugin.DocumentKindTranscript: {Element: "x:transcript", TextField: "transcript"},
		}}},
		MediaFields: []plugin.FieldSpec{{Name: "transcript", Type: "text", Searchable: true}},
	}
	st := newFakeDocumentStore(store.SubscriptionEntry{GUID: "a", MediaID: "m-a", PublishedAt: time.Unix(200, 0)})
	engine := scrape.New(scrape.WithInsecureLoopback())
	p := newSubscriptionDocuments(st, fakeBundles{bundle: bundle}, engine, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := publishDocumentFeed(t, p, feed); err != nil {
		t.Fatal(err)
	}

	if fetched["/a/chapters.json"] != 1 || fetched["/a/transcript.vtt"] != 1 {
		t.Fatalf("fetches = %v", fetched)
	}
	got := st.markers["m-a"][store.ChapterDocumentMarkerMethod]
	if len(got) != 2 || got[0].Title != "Cold open" || got[1].Title != "Main topic" || got[1].StartSeconds != 95.5 {
		t.Fatalf("chapter markers = %+v", got)
	}
	if doc := st.docs["m-a"][store.MediaDocumentChapters]; doc.SourceURL != server.URL+"/a/chapters.json" {
		t.Fatalf("chapters document = %+v", doc)
	}
	fields := st.fields["m-a"]
	if len(fields) != 1 || fields[0].Name != "transcript" || !strings.Contains(fields[0].Text, "Welcome back") {
		t.Fatalf("transcript field = %+v", fields)
	}
}
