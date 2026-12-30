package store

import (
	"context"
	"testing"
)

// TestSubscriptionCatalogPersistsShareLinks proves the feed's public links
// survive ingest and come back through MediaShareSource for a visible Media.
func TestSubscriptionCatalogPersistsShareLinks(t *testing.T) {
	t.Parallel()
	st, sub, now := catalogueFixture(t)
	ctx := context.Background()
	filter := LibraryFilter{AllLibraries: true, Revealed: true}
	entries := catalogueEntries(2)
	entries[0].Link = "https://show.example.com/items/0"
	for i := range entries { // ingest stamps the document's link on every row
		entries[i].FeedLink = "https://show.example.com/"
	}
	if _, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, entries, now); err != nil {
		t.Fatal(err)
	}
	mediaID := SubscriptionEntryMediaID(sub.LibraryID, sub.ID, entries[0].GUID)
	source, err := st.MediaShareSource(ctx, mediaID, filter)
	if err != nil {
		t.Fatal(err)
	}
	if !source.FeedEntry || source.PrivateFeed || source.ItemLink != entries[0].Link || source.WebsiteLink != "https://show.example.com/" ||
		source.FeedURL != sub.FeedURL || source.EnclosureURL != entries[0].EnclosureURL {
		t.Fatalf("share source = %+v", source)
	}

	// A later poll refreshes the item link, and a poll whose feed lost its
	// website link clears the stored one.
	entries[0].Link = "https://show.example.com/items/zero"
	entries[0].FeedLink = ""
	entries[1].FeedLink = ""
	if _, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, entries, now.Add(1)); err != nil {
		t.Fatal(err)
	}
	source, err = st.MediaShareSource(ctx, mediaID, filter)
	if err != nil {
		t.Fatal(err)
	}
	if source.ItemLink != "https://show.example.com/items/zero" || source.WebsiteLink != "" {
		t.Fatalf("refreshed share source = %+v", source)
	}

	// Media that is not a feed entry has no share source; unknown Media is refused.
	plain, err := st.MediaShareSource(ctx, "media-alpha", filter)
	if err != nil || plain.FeedEntry {
		t.Fatalf("plain Media share source = %+v, %v", plain, err)
	}
	if _, err := st.MediaShareSource(ctx, "media-missing", filter); err == nil {
		t.Fatal("unknown Media answered a share source")
	}
}
