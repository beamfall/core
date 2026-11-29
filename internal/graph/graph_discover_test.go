package graph

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/remoteart"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type categorySearcher struct {
	feedSearchFunc
	categories []FeedCategory
	calls      int
	fn         func(category, region, language string) ([]FeedTrendingResult, error)
}

func (s *categorySearcher) FeedCategories(string) []FeedCategory { return s.categories }

func (s *categorySearcher) CategoryFeeds(_ context.Context, category, region, language string) ([]FeedTrendingResult, error) {
	s.calls++
	return s.fn(category, region, language)
}

func TestFeedCategoriesAndCategoryFeeds(t *testing.T) {
	handler := newTestHandler(t)
	var gotCategory, gotRegion string
	searcher := &categorySearcher{
		categories: []FeedCategory{{ID: "science", Label: "Science"}},
		fn: func(category, region, _ string) ([]FeedTrendingResult, error) {
			gotCategory, gotRegion = category, region
			if category != "science" {
				return nil, ErrUnknownFeedCategory
			}
			return []FeedTrendingResult{
				{Title: "A", FeedURL: "https://feeds.example.com/a.xml", Source: TrendingSourceSearch},
				{Title: "A again", FeedURL: "https://feeds.example.com/a.xml", Source: TrendingSourceSearch},
			}, nil
		},
	}
	handler.SetFeedSearcher(searcher)
	var categories []FeedCategory
	execGraph(t, handler, authorizeViewer, `query { feedCategories(language: "fr") { id label } }`, nil, "feedCategories", &categories)
	if len(categories) != 1 || categories[0].ID != "science" {
		t.Fatalf("categories = %+v", categories)
	}
	var results []FeedTrendingResult
	execGraph(t, handler, authorizeViewer,
		`query C($category: String!, $region: String) { categoryFeeds(category: $category, region: $region) { title feedURL source } }`,
		map[string]any{"category": "science", "region": "CA"}, "categoryFeeds", &results)
	if gotCategory != "science" || gotRegion != "ca" || len(results) != 1 || results[0].Source != TrendingSourceSearch {
		t.Fatalf("category %q region %q results %+v", gotCategory, gotRegion, results)
	}
	_, resp := rawGraph(t, handler, authorizeViewer, `query { categoryFeeds(category: "nope") { title } }`, nil)
	wantGraphError(t, resp, ErrorCodeNotFound, "unknown category")
}

type discoverArtworkSearcher struct{ categorySearcher }

func (s *discoverArtworkSearcher) TrendingFeeds(context.Context, string, string) ([]FeedTrendingResult, error) {
	return s.fn("", "", "")
}

// TestDiscoverResultsCarryServerRelativeArtwork proves no directory artwork
// address reaches a client: public addresses become the server's remote
// artwork path, a private or plain-http address is dropped, and a path the
// server already serves passes through (CORE-2966).
func TestDiscoverResultsCarryServerRelativeArtwork(t *testing.T) {
	art := []string{"https://img.example.com/a.jpg", "https://10.0.0.5/b.jpg", "http://img.example.com/c.jpg", "/api/entity/artwork/e1/poster", "//img.example.com/d.jpg"}
	results := func() []FeedTrendingResult {
		out := make([]FeedTrendingResult, len(art))
		for i, address := range art {
			out[i] = FeedTrendingResult{Title: address, FeedURL: "https://feeds.example.com/" + string(rune('a'+i)) + ".xml", ArtworkURL: address, Source: TrendingSourceIndex}
		}
		return out
	}
	searcher := &discoverArtworkSearcher{categorySearcher{
		feedSearchFunc: func(context.Context, string) ([]FeedSearchResult, error) {
			var out []FeedSearchResult
			for _, r := range results() {
				out = append(out, FeedSearchResult{Title: r.Title, FeedURL: r.FeedURL, ArtworkURL: r.ArtworkURL})
			}
			return out, nil
		},
		categories: []FeedCategory{{ID: "science", Label: "Science"}},
		fn:         func(string, string, string) ([]FeedTrendingResult, error) { return results(), nil },
	}}
	check := func(t *testing.T, handler *Handler, wantPublic func(string) bool) {
		t.Helper()
		var trending, category []FeedTrendingResult
		var search []FeedSearchResult
		execGraph(t, handler, authorizeViewer, `query { trendingFeeds { artworkURL } }`, nil, "trendingFeeds", &trending)
		execGraph(t, handler, authorizeViewer, `query { categoryFeeds(category: "science") { artworkURL } }`, nil, "categoryFeeds", &category)
		execGraph(t, handler, authorizeViewer, `query { searchFeeds(query: "x") { artworkURL } }`, nil, "searchFeeds", &search)
		got := map[string][]string{}
		for _, r := range trending {
			got["trendingFeeds"] = append(got["trendingFeeds"], r.ArtworkURL)
		}
		for _, r := range category {
			got["categoryFeeds"] = append(got["categoryFeeds"], r.ArtworkURL)
		}
		for _, r := range search {
			got["searchFeeds"] = append(got["searchFeeds"], r.ArtworkURL)
		}
		for field, urls := range got {
			if len(urls) != len(art) {
				t.Fatalf("%s artwork = %q", field, urls)
			}
			if !wantPublic(urls[0]) || urls[1] != "" || urls[2] != "" || urls[3] != art[3] || urls[4] != "" {
				t.Fatalf("%s artwork = %q", field, urls)
			}
		}
	}
	t.Run("proxied", func(t *testing.T) {
		handler := newTestHandler(t)
		handler.SetFeedSearcher(searcher)
		handler.remoteArtwork = remoteart.New(scrape.New(), nil)
		check(t, handler, func(got string) bool {
			return strings.HasPrefix(got, remoteart.RoutePrefix) && !strings.Contains(got, "example")
		})
	})
	t.Run("no proxy drops remote artwork", func(t *testing.T) {
		handler := newTestHandler(t)
		handler.SetFeedSearcher(searcher)
		check(t, handler, func(got string) bool { return got == "" })
	})
}

func TestFeedCategoriesEmptyWithoutCategorizer(t *testing.T) {
	handler := newTestHandler(t)
	handler.SetFeedSearcher(feedSearchFunc(func(context.Context, string) ([]FeedSearchResult, error) { return nil, nil }))
	var categories []FeedCategory
	execGraph(t, handler, authorizeViewer, `query { feedCategories { id } }`, nil, "feedCategories", &categories)
	if len(categories) != 0 {
		t.Fatalf("categories = %+v", categories)
	}
}

func TestDiscoverFieldsRejectManagedProfile(t *testing.T) {
	handler := newTestHandler(t)
	for _, query := range []string{
		`query { feedCategories { id } }`,
		`query { categoryFeeds(category: "science") { title } }`,
		`query { followSuggestions { anchorTitle } }`,
	} {
		_, resp := rawGraph(t, handler, authorizeManagedProfile, query, nil)
		if len(resp.Errors) == 0 {
			t.Fatalf("%s: managed profile was allowed", query)
		}
	}
}

// TestFollowSuggestionsSharesRelatedEntitiesOnBox builds a Library whose
// plugin publishes one container per feed; a followed feed's container and
// another feed's container point at the same topic, so the other feed is
// suggested. No feed searcher is installed: suggestions never reach out.
func TestFollowSuggestionsSharesRelatedEntitiesOnBox(t *testing.T) {
	ctx := context.Background()
	bundle := plugin.Bundle{
		ID:          "partkit",
		Version:     "0.1.0",
		DisplayName: plugin.L("Partkit"),
		MediaLabel:  plugin.L("Piece"),
		EntityKinds: []plugin.EntityKind{
			{Name: "part", Archetype: "container", Relations: []plugin.RelationSpec{
				{Name: "holds", ToKind: plugin.MediaKindName, Cardinality: "one"},
				{Name: "about", ToKind: "topic"},
			}},
			{Name: "topic", Archetype: "category", DisplayName: plugin.L("Topic")},
		},
		Layouts: []plugin.LayoutSpec{{ID: "home", Role: "browse", Sections: []plugin.SectionSpec{
			{ID: "all", Kind: "grid", Title: plugin.L("All"), ArtworkSlot: "poster", Source: plugin.SourceSpec{Kind: "all-items"}},
		}}},
	}
	st := storetest.Open(t)
	registry, err := newTestPluginRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry),
		auth.NewService(st),
		st,
		registry,
	)
	handler.feedCatalogue = newFakeSubscriptionCatalogue()
	library, err := st.CreateLibrary(ctx, "Parts", false, "partkit", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	subs := map[string]store.Subscription{}
	for _, name := range []string{"followed", "related", "unrelated"} {
		sub, err := st.AddSubscription(ctx, store.Subscription{
			LibraryID: library.ID, FeedURL: "https://feeds.example.com/" + name + ".xml", Root: "/media/parts", Title: "Feed " + name,
		}, now)
		if err != nil {
			t.Fatal(err)
		}
		subs[name] = sub
		id := identify.SubscriptionContainerID(library.ID, "part", sub.ID)
		if err := st.UpsertEntity(ctx, store.Entity{ID: id, LibraryID: library.ID, Kind: "part", Title: "Feed " + name}); err != nil {
			t.Fatal(err)
		}
	}
	topic := store.EntityID("topic-shared")
	if err := st.UpsertEntity(ctx, store.Entity{ID: topic, LibraryID: library.ID, Kind: "topic", Title: "Deep Sea"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"followed", "related"} {
		from := identify.SubscriptionContainerID(library.ID, "part", subs[name].ID)
		if err := st.UpsertEntityRelation(ctx, store.EntityRelation{FromEntityID: from, Name: "about", ToEntityID: topic}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetFollow(ctx, "profile-default", subs["followed"].ID, true, now); err != nil {
		t.Fatal(err)
	}

	var groups []FeedSuggestionGroup
	query := `query { followSuggestions(limit: 5) { anchorTitle via items { title feedURL source } } }`
	execGraph(t, handler, authorizeViewer, query, nil, "followSuggestions", &groups)
	if len(groups) != 1 || groups[0].AnchorTitle != "Feed followed" || len(groups[0].Via) != 1 || groups[0].Via[0] != "Deep Sea" {
		t.Fatalf("groups = %+v, want one group anchored on the followed feed via Deep Sea", groups)
	}
	items := groups[0].Items
	if len(items) != 1 || items[0].FeedURL != "https://feeds.example.com/related.xml" || items[0].Source != SuggestionSourceLocal {
		t.Fatalf("items = %+v, want only the related feed labelled local", items)
	}

	// Following the related feed too removes it from the suggestions.
	if err := st.SetFollow(ctx, "profile-default", subs["related"].ID, true, now); err != nil {
		t.Fatal(err)
	}
	execGraph(t, handler, authorizeViewer, query, nil, "followSuggestions", &groups)
	if len(groups) != 0 {
		t.Fatalf("groups = %+v, want none once every related feed is followed", groups)
	}
}
