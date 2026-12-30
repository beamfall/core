package graph

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestBookmarksAreScopedToTheCallersProfile drives the bookmark fields over
// the wire: another Profile cannot list, edit or delete the bookmark, and a
// foreign id answers exactly like an unknown one.
func TestBookmarksAreScopedToTheCallersProfile(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)

	create := `{"query":"mutation C($mediaID:String!,$positionSeconds:Float!,$note:String){ createBookmark(mediaID:$mediaID,positionSeconds:$positionSeconds,note:$note){ id mediaID positionSeconds note } }","variables":{"mediaID":"media-alpha","positionSeconds":42.5,"note":"the hook"}}`
	data, errs := post(t, handler, create, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("createBookmark errors = %#v", errs)
	}
	var created BookmarkInfo
	if err := json.Unmarshal(data["createBookmark"], &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.MediaID != "media-alpha" || created.PositionSeconds != 42.5 || created.Note != "the hook" {
		t.Fatalf("created = %+v", created)
	}

	list := `{"query":"query B($mediaID:String){ bookmarks(mediaID:$mediaID){ total items { id note } } }","variables":{"mediaID":"media-alpha"}}`
	listed := func(authorize func(*http.Request)) BookmarkPageInfo {
		t.Helper()
		data, errs := post(t, handler, list, authorize)
		if len(errs) != 0 {
			t.Fatalf("bookmarks errors = %#v", errs)
		}
		var page BookmarkPageInfo
		if err := json.Unmarshal(data["bookmarks"], &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	if page := listed(authorizeViewer); page.Total != 1 || page.Items[0].ID != created.ID {
		t.Fatalf("owner page = %+v", page)
	}
	if page := listed(authorizeManaged); page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("another Profile lists the bookmark: %+v", page)
	}

	update := `{"query":"mutation U($id:String!,$note:String){ updateBookmark(id:$id,note:$note){ id } }","variables":{"id":"` + created.ID + `","note":"mine now"}}`
	remove := func(id string) string {
		return `{"query":"mutation D($id:String!){ deleteBookmark(id:$id) }","variables":{"id":"` + id + `"}}`
	}
	_, unknownErrs := post(t, handler, remove("bookmark-unknown"), authorizeManaged)
	for name, body := range map[string]string{"update": update, "delete": remove(created.ID)} {
		_, errs := post(t, handler, body, authorizeManaged)
		if len(errs) != 1 || len(unknownErrs) != 1 || errs[0].Message != unknownErrs[0].Message {
			t.Fatalf("foreign %s errors = %#v, unknown id errors = %#v", name, errs, unknownErrs)
		}
	}
	if page := listed(authorizeViewer); page.Total != 1 || page.Items[0].Note != "the hook" {
		t.Fatalf("owner bookmark changed by another Profile: %+v", page)
	}

	data, errs = post(t, handler, remove(created.ID), authorizeViewer)
	if len(errs) != 0 || string(data["deleteBookmark"]) != "true" {
		t.Fatalf("owner delete = %s, %#v", data["deleteBookmark"], errs)
	}
}

func TestMediaShareLinksExposeOnlyPublicLinks(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	seed := func(feedURL, root string, entries []store.FeedCatalogEntry) store.Subscription {
		t.Helper()
		sub, err := st.AddSubscription(ctx, store.Subscription{LibraryID: "library-local", FeedURL: feedURL, Root: root}, now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, entries, now); err != nil {
			t.Fatal(err)
		}
		return sub
	}
	entry := func(guid, link, enclosure string) store.FeedCatalogEntry {
		return store.FeedCatalogEntry{GUID: guid, Title: guid, PublishedAt: now, EnclosureURL: enclosure, EnclosureType: "audio/mpeg", Link: link, FeedLink: "https://show.example.com/"}
	}
	public := seed("https://feeds.example.com/show.xml", t.TempDir(), []store.FeedCatalogEntry{
		entry("linked", "https://show.example.com/items/linked", "https://cdn.example.com/linked.mp3"),
		entry("bare", "", "https://cdn.example.com/bare.mp3"),
	})
	private := seed(secretFeedURL, t.TempDir(), []store.FeedCatalogEntry{
		entry("hidden", "", "https://cdn.example.com/hidden.mp3?sig=secret"),
	})

	links := func(mediaID store.MediaID) MediaShareLinksInfo {
		t.Helper()
		body := `{"query":"query S($mediaID:String!){ mediaShareLinks(mediaID:$mediaID){ feedURL websiteURL itemURL } }","variables":{"mediaID":"` + string(mediaID) + `"}}`
		data, errs := post(t, handler, body, authorizeViewer)
		if len(errs) != 0 {
			t.Fatalf("mediaShareLinks(%s) errors = %#v", mediaID, errs)
		}
		var info MediaShareLinksInfo
		if err := json.Unmarshal(data["mediaShareLinks"], &info); err != nil {
			t.Fatal(err)
		}
		return info
	}
	value := func(link *string) string {
		if link == nil {
			return "<null>"
		}
		return *link
	}
	for _, tc := range []struct {
		name                    string
		mediaID                 store.MediaID
		feed, website, itemLink string
	}{
		{"item link", store.SubscriptionEntryMediaID("library-local", public.ID, "linked"), "https://feeds.example.com/show.xml", "https://show.example.com/", "https://show.example.com/items/linked"},
		{"enclosure fallback", store.SubscriptionEntryMediaID("library-local", public.ID, "bare"), "https://feeds.example.com/show.xml", "https://show.example.com/", "https://cdn.example.com/bare.mp3"},
		{"credentialed feed", store.SubscriptionEntryMediaID("library-local", private.ID, "hidden"), "<null>", "https://show.example.com/", "<null>"},
		{"not a feed entry", "media-alpha", "<null>", "<null>", "<null>"},
	} {
		got := links(tc.mediaID)
		if value(got.FeedURL) != tc.feed || value(got.WebsiteURL) != tc.website || value(got.ItemURL) != tc.itemLink {
			t.Fatalf("%s: links = feed %s website %s item %s", tc.name, value(got.FeedURL), value(got.WebsiteURL), value(got.ItemURL))
		}
	}
	if _, errs := post(t, handler, `{"query":"{ mediaShareLinks(mediaID:\"media-missing\"){ itemURL } }"}`, authorizeViewer); len(errs) != 1 {
		t.Fatalf("unknown Media errors = %#v", errs)
	}
}

// TestShareLinksFromRefusesPrivateFeeds covers the AuthRef path the wire test
// cannot seed without a secure store.
func TestShareLinksFromRefusesPrivateFeeds(t *testing.T) {
	t.Parallel()
	got := shareLinksFrom(store.MediaShareSource{
		FeedEntry: true, PrivateFeed: true,
		FeedURL: "https://feeds.example.com/private.xml", EnclosureURL: "https://cdn.example.com/a.mp3",
		WebsiteLink: "https://show.example.com/",
	})
	if got.FeedURL != nil || got.ItemURL != nil || got.WebsiteURL == nil {
		t.Fatalf("private feed links = %+v", got)
	}
}
