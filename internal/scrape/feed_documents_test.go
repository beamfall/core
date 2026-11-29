package scrape

import (
	"testing"

	"github.com/beamfall/core/internal/plugin"
)

func TestFeedItemDocumentsRSS(t *testing.T) {
	feed := []byte(`<?xml version="1.0"?>
<rss version="2.0" xmlns:podcast="https://podcastindex.org/namespace/1.0">
<channel><title>Feed</title>
<item><guid>a</guid><title>One</title>
  <podcast:chapters url=" https://cdn.example/a.json " type="application/json+chapters"/>
  <podcast:transcript url="https://cdn.example/a.vtt" type="text/vtt"/>
  <podcast:transcript url="https://cdn.example/a.json" type="application/json"/>
  <podcast:transcript type="text/html"/>
</item>
<item><title>No identity</title><podcast:chapters url="https://cdn.example/x.json"/></item>
<item><title>Derived</title><pubDate>Mon, 02 Jan 2006 15:04:05 GMT</pubDate>
  <enclosure url="https://cdn.example/b.mp3" type="audio/mpeg" length="1"/>
  <podcast:chapters url="https://cdn.example/b.json"/>
</item>
</channel></rss>`)
	mappings := map[string]plugin.DocumentMapping{
		plugin.DocumentKindChapters:   {Element: "podcast:chapters"},
		plugin.DocumentKindTranscript: {Element: "podcast:transcript"},
		"unmapped":                    {},
	}
	got, err := FeedItemDocuments(feed, mappings)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseFeed(feed)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Entries) != 2 || len(got) != 2 {
		t.Fatalf("entries = %+v, documents = %+v", parsed.Entries, got)
	}
	a := got["a"]
	if c := a[plugin.DocumentKindChapters]; len(c) != 1 || c[0].URL != "https://cdn.example/a.json" || c[0].MediaType != "application/json+chapters" {
		t.Fatalf("chapters = %+v", c)
	}
	if tr := a[plugin.DocumentKindTranscript]; len(tr) != 2 || tr[0].MediaType != "text/vtt" || tr[1].URL != "https://cdn.example/a.json" {
		t.Fatalf("transcripts = %+v", tr)
	}
	derived := got[parsed.Entries[1].GUID]
	if c := derived[plugin.DocumentKindChapters]; len(c) != 1 || c[0].URL != "https://cdn.example/b.json" {
		t.Fatalf("derived-guid item = %+v (guid %q)", got, parsed.Entries[1].GUID)
	}
}

func TestFeedItemDocumentsAtomAndAttributes(t *testing.T) {
	feed := []byte(`<feed xmlns="http://www.w3.org/2005/Atom"><title>F</title>
<entry><id>urn:1</id><title>E</title><x:notes href="https://cdn.example/n.srt" kind="application/x-subrip"/></entry>
</feed>`)
	got, err := FeedItemDocuments(feed, map[string]plugin.DocumentMapping{
		plugin.DocumentKindTranscript: {Element: "x:notes", URLAttribute: "href", TypeAttribute: "kind"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if tr := got["urn:1"][plugin.DocumentKindTranscript]; len(tr) != 1 || tr[0].URL != "https://cdn.example/n.srt" || tr[0].MediaType != "application/x-subrip" {
		t.Fatalf("documents = %+v", got)
	}
	if out, err := FeedItemDocuments([]byte("<not"), map[string]plugin.DocumentMapping{"chapters": {Element: "c"}}); err == nil || out != nil {
		t.Fatalf("broken feed = %+v, %v", out, err)
	}
	if out, err := FeedItemDocuments(feed, nil); err != nil || out != nil {
		t.Fatalf("no mappings = %+v, %v", out, err)
	}
}
