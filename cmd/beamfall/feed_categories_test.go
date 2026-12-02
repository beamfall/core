package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/beamfall/core/internal/graph"
)

type categoryFixture struct {
	hits     atomic.Int32
	lastReq  atomic.Pointer[http.Request]
	searcher *feedDirectorySearcher
}

func newCategoryFixture(t *testing.T, secrets mapSecrets) *categoryFixture {
	t.Helper()
	f := &categoryFixture{}
	mux := http.NewServeMux()
	mux.HandleFunc("/pi", func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.lastReq.Store(r)
		_, _ = w.Write([]byte(`{"feeds":[{"title":"Indexed","url":"https://feeds.example.com/i.xml","artwork":"https://img.example.com/i.jpg"}]}`))
	})
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.lastReq.Store(r)
		_, _ = w.Write([]byte(`{"results":[{"collectionName":"Searched","feedUrl":"https://feeds.example.com/s.xml"},{"collectionName":"Refused","feedUrl":"file:///etc/passwd"}]}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	state := newTrendingState(false)
	state.indexURL = srv.URL + "/pi"
	f.searcher = trendingSearcher(t, secrets, state)
	f.searcher.endpoint = srv.URL
	f.searcher.template = "/search?term={query}"
	return f
}

func TestCategoryFeedsKeylessSearchesTheDirectoryGenre(t *testing.T) {
	f := newCategoryFixture(t, mapSecrets{})
	categories := f.searcher.FeedCategories("fr")
	if len(categories) != len(feedCategoryCatalogue) || categories[0].ID != "1301" {
		t.Fatalf("categories = %+v", categories)
	}
	if science, _ := feedCategoryByID("1533"); science.fr == "" || categoryLabel(categories, "1533") != science.fr {
		t.Fatalf("french label missing: %+v", categories)
	}
	got, err := f.searcher.CategoryFeeds(context.Background(), "1533", "ca", "fr")
	if err != nil || len(got) != 1 || got[0].Title != "Searched" || got[0].Source != graph.TrendingSourceSearch {
		t.Fatalf("got %+v err %v, want one directory-search result", got, err)
	}
	q := f.lastReq.Load().URL.Query()
	if q.Get("genreId") != "1533" || q.Get("country") != "ca" || q.Get("term") != "Science" {
		t.Fatalf("query = %v", q)
	}
	// Cached: a second read makes no request.
	if _, err := f.searcher.CategoryFeeds(context.Background(), "1533", "ca", "fr"); err != nil || f.hits.Load() != 1 {
		t.Fatalf("hits = %d err %v, want the cached result", f.hits.Load(), err)
	}
}

func TestCategoryFeedsKeyedUsesTheIndexCategory(t *testing.T) {
	f := newCategoryFixture(t, mapSecrets{"podcast-index-key": "k", "podcast-index-secret": "s"})
	got, err := f.searcher.CategoryFeeds(context.Background(), "1488", "us", "en")
	if err != nil || len(got) != 1 || got[0].Source != graph.TrendingSourceIndex || got[0].ArtworkURL == "" {
		t.Fatalf("got %+v err %v", got, err)
	}
	req := f.lastReq.Load()
	if req.URL.Path != "/pi" || req.URL.Query().Get("cat") != "True Crime" || req.URL.Query().Get("lang") != "en" || req.Header.Get("X-Auth-Key") != "k" {
		t.Fatalf("request %s headers %v", req.URL, req.Header)
	}
}

func TestCategoryFeedsRejectsUnknownAndNeedsADirectory(t *testing.T) {
	f := newCategoryFixture(t, mapSecrets{})
	if _, err := f.searcher.CategoryFeeds(context.Background(), "nope", "us", "en"); !errors.Is(err, graph.ErrUnknownFeedCategory) {
		t.Fatalf("err = %v, want unknown category", err)
	}
	f.searcher.endpoint = ""
	if got := f.searcher.FeedCategories("en"); len(got) != 0 {
		t.Fatalf("categories without any directory = %+v", got)
	}
	if got, err := f.searcher.CategoryFeeds(context.Background(), "1301", "us", "en"); err != nil || len(got) != 0 || f.hits.Load() != 0 {
		t.Fatalf("got %+v err %v hits %d, want no request", got, err, f.hits.Load())
	}
}

func categoryLabel(categories []graph.FeedCategory, id string) string {
	for _, category := range categories {
		if category.ID == id {
			return category.Label
		}
	}
	return ""
}
