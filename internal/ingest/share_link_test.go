package ingest

import (
	"testing"
	"time"

	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

const credentialedWebsite = "https://user:secret@show.example.com/" // #nosec G101 -- test fixture, not a credential

// TestCataloguePersistsOnlyPublicShareLinks proves ingest stores a feed's
// item and website links only after the share-link sanitiser passes them.
func TestCataloguePersistsOnlyPublicShareLinks(t *testing.T) {
	st, sub, poller := healthFixture(t, "https://feeds.example.com/show.xml")
	ctx := t.Context()
	published := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	document := scrape.FeedDocument{
		Title: "Show",
		Link:  credentialedWebsite,
		Entries: []scrape.FeedEntry{
			{GUID: "clean", Title: "Clean", PublishedAt: published, EnclosureURL: "https://cdn.example.com/clean.mp3", Link: "https://show.example.com/items/clean"},
			{GUID: "tokened", Title: "Tokened", PublishedAt: published.Add(time.Hour), EnclosureURL: "https://cdn.example.com/t.mp3", Link: "https://show.example.com/items/t?token=abc123"},
			{GUID: "internal", Title: "Internal", PublishedAt: published.Add(2 * time.Hour), EnclosureURL: "https://cdn.example.com/i.mp3", Link: "http://192.168.1.10/items/i"},
		},
	}
	if _, _, _, err := poller.catalogue(ctx, sub, document, poller.now()); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	want := map[string]string{"clean": "https://show.example.com/items/clean", "tokened": "", "internal": ""}
	for guid, link := range want {
		source, err := st.MediaShareSource(ctx, store.SubscriptionEntryMediaID(sub.LibraryID, sub.ID, guid), filter)
		if err != nil {
			t.Fatal(err)
		}
		if source.ItemLink != link {
			t.Fatalf("%s item link = %q, want %q", guid, source.ItemLink, link)
		}
		if source.WebsiteLink != "" {
			t.Fatalf("credentialed website link persisted: %q", source.WebsiteLink)
		}
	}
}
