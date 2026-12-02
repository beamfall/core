package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	podcasts "github.com/beamfall/plugin-podcasts"

	"github.com/beamfall/core/internal/chapters"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
)

// TestCompiledInFeedBundleFetchesItemChapters follows a Podcasting 2.0 item
// through the compiled-in podcasts bundle's own scraper declaration
// (CORE-2965): plugin.ScraperExtensionsOf maps its DocumentMap, the feed
// parser finds the chapters link, the scrape engine fetches it from a test
// server and the chapters parser reads it. No mapping is injected.
func TestCompiledInFeedBundleFetchesItemChapters(t *testing.T) {
	var bundle plugin.Bundle
	for _, candidate := range firstPartyBundles() {
		if candidate.ID == podcasts.Bundle().ID {
			bundle = candidate
		}
	}
	if bundle.ID == "" {
		t.Fatal("podcasts bundle is not compiled in")
	}
	mappings := map[string]plugin.DocumentMapping{}
	for _, scraper := range bundle.Scrapers {
		for kind, mapping := range plugin.ScraperExtensionsOf(scraper).Documents {
			if _, taken := mappings[kind]; !taken {
				mappings[kind] = mapping
			}
		}
	}
	if mappings[plugin.DocumentKindChapters].Element == "" || mappings[plugin.DocumentKindTranscript].Element == "" {
		t.Fatalf("compiled-in bundle maps no chapters or transcript documents: %+v", mappings)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ep1/chapters.json" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json+chapters")
		_, _ = io.WriteString(w, `{"version":"1.2.0","chapters":[{"startTime":0,"title":"Cold open"},{"startTime":95.5,"title":"Main topic"}]}`)
	}))
	t.Cleanup(server.Close)
	feed := []byte(`<?xml version="1.0"?>
<rss version="2.0" xmlns:podcast="https://podcastindex.org/namespace/1.0"><channel><title>Feed</title>
<item><guid>ep1</guid><title>Episode 1</title>
  <podcast:chapters url="` + server.URL + `/ep1/chapters.json" type="application/json+chapters"/>
  <podcast:transcript url="` + server.URL + `/ep1/transcript.vtt" type="text/vtt"/>
</item>
</channel></rss>`)

	links, err := scrape.FeedItemDocuments(feed, mappings)
	if err != nil {
		t.Fatal(err)
	}
	chapterLinks := links["ep1"][plugin.DocumentKindChapters]
	if len(chapterLinks) != 1 || len(links["ep1"][plugin.DocumentKindTranscript]) != 1 {
		t.Fatalf("item links = %+v", links)
	}
	body, _, err := scrape.New(scrape.WithInsecureLoopback()).FetchDocumentLimited(context.Background(), chapterLinks[0].URL, nil, 1<<20, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	got := chapters.ParseDocument(body)
	if len(got) != 2 || got[1].Title != "Main topic" || got[1].StartSeconds != 95.5 {
		t.Fatalf("chapters = %+v", got)
	}
}
