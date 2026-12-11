package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/graph"
)

// indexFallbackFixture serves a Podcast Index trending list answering with
// status, and an iTunes genre search, counting the requests each receives.
type indexFallbackFixture struct {
	status   atomic.Int32
	piHits   atomic.Int32
	dirHits  atomic.Int32
	searcher *feedDirectorySearcher
}

func newIndexFallbackFixture(t *testing.T, secrets mapSecrets) *indexFallbackFixture {
	t.Helper()
	f := &indexFallbackFixture{}
	f.status.Store(http.StatusOK)
	mux := http.NewServeMux()
	mux.HandleFunc("/pi", func(w http.ResponseWriter, _ *http.Request) {
		f.piHits.Add(1)
		if code := int(f.status.Load()); code != http.StatusOK {
			http.Error(w, "refused", code)
			return
		}
		_, _ = w.Write([]byte(`{"feeds":[{"title":"PI Show","url":"https://feeds.example.com/pi.xml"}]}`))
	})
	mux.HandleFunc("/search", func(w http.ResponseWriter, _ *http.Request) {
		f.dirHits.Add(1)
		_, _ = w.Write([]byte(`{"results":[{"collectionName":"Dir Show","feedUrl":"https://feeds.example.com/dir.xml"}]}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	state := newTrendingState(false)
	state.indexURL = srv.URL + "/pi"
	f.searcher = trendingSearcher(t, secrets, state)
	f.searcher.endpoint = srv.URL
	f.searcher.template = "/search?term={query}"
	f.searcher.pluginID = "podcasts"
	return f
}

func piPair(key, secret string) mapSecrets {
	return mapSecrets{"podcast-index-key": key, "podcast-index-secret": secret}
}

// TestRevokedIndexKeyFallsBackToITunesWithNotice: a 401 from the index parks
// the pair, so trending stops calling the index and categories use the
// keyless directory, and the Manager sees a degraded row; saving a different
// operator pair resumes the index (CORE-3005).
func TestRevokedIndexKeyFallsBackToITunesWithNotice(t *testing.T) {
	secrets := piPair("bundled-key", "bundled-secret")
	f := newIndexFallbackFixture(t, secrets)
	if notices := f.searcher.DirectoryNotices(); len(notices) != 0 {
		t.Fatalf("notices before any refusal = %+v", notices)
	}
	f.status.Store(http.StatusUnauthorized)
	ctx := context.Background()
	if got, err := f.searcher.TrendingFeeds(ctx, "us", "en"); err != nil || len(got) != 0 {
		t.Fatalf("trending on a 401 = %+v, %v", got, err)
	}
	notices := f.searcher.DirectoryNotices()
	if len(notices) != 1 || notices[0].PluginID != "podcasts" || notices[0].State != "degraded" || !strings.Contains(notices[0].Detail, "401") {
		t.Fatalf("notices after a 401 = %+v", notices)
	}
	assertNoCredentialIn(t, notices, "bundled-key", "bundled-secret")

	if _, err := f.searcher.TrendingFeeds(ctx, "us", "fr"); err != nil {
		t.Fatal(err)
	}
	got, err := f.searcher.CategoryFeeds(ctx, "1303", "us", "en")
	if err != nil || len(got) != 1 || got[0].Source != graph.TrendingSourceSearch {
		t.Fatalf("category after a 401 = %+v, %v; want the keyless directory", got, err)
	}
	if n := f.piHits.Load(); n != 1 {
		t.Fatalf("index requests after a 401 = %d, want only the refused one", n)
	}

	secrets["podcast-index-key"], secrets["podcast-index-secret"] = "operator-key", "operator-secret"
	f.status.Store(http.StatusOK)
	if notices := f.searcher.DirectoryNotices(); len(notices) != 0 {
		t.Fatalf("notices for a new operator pair = %+v", notices)
	}
	if got, err := f.searcher.TrendingFeeds(ctx, "us", "de"); err != nil || len(got) != 1 || got[0].Source != graph.TrendingSourceIndex {
		t.Fatalf("trending with the operator pair = %+v, %v", got, err)
	}
}

// TestRateLimitedIndexKeyPausesForTheCooldown: a 429 parks the pair for the
// cooldown only, then the index is tried again.
func TestRateLimitedIndexKeyPausesForTheCooldown(t *testing.T) {
	f := newIndexFallbackFixture(t, piPair("k", "s"))
	f.status.Store(http.StatusTooManyRequests)
	ctx := context.Background()
	start := time.Now()
	f.searcher.now = func() time.Time { return start }
	if _, err := f.searcher.TrendingFeeds(ctx, "us", "en"); err != nil {
		t.Fatal(err)
	}
	if notices := f.searcher.DirectoryNotices(); len(notices) != 1 || !strings.Contains(notices[0].Detail, "429") {
		t.Fatalf("notices after a 429 = %+v", notices)
	}
	if _, err := f.searcher.TrendingFeeds(ctx, "us", "fr"); err != nil || f.piHits.Load() != 1 {
		t.Fatalf("index requests during the cooldown = %d, %v; want 1", f.piHits.Load(), err)
	}

	f.status.Store(http.StatusOK)
	later := start.Add(indexRateLimitCooldown + time.Minute)
	f.searcher.now = func() time.Time { return later }
	f.searcher.trending.now = f.searcher.now
	if notices := f.searcher.DirectoryNotices(); len(notices) != 0 {
		t.Fatalf("notices after the cooldown = %+v", notices)
	}
	if got, err := f.searcher.TrendingFeeds(ctx, "us", "en"); err != nil || len(got) != 1 {
		t.Fatalf("trending after the cooldown = %+v, %v", got, err)
	}
}

// TestSourceBuildMakesNoIndexRequest: without a pair no index request is
// made and no notice is shown.
func TestSourceBuildMakesNoIndexRequest(t *testing.T) {
	f := newIndexFallbackFixture(t, mapSecrets{})
	if _, err := f.searcher.TrendingFeeds(context.Background(), "us", "en"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.searcher.CategoryFeeds(context.Background(), "1303", "us", "en"); err != nil {
		t.Fatal(err)
	}
	if f.piHits.Load() != 0 || len(f.searcher.DirectoryNotices()) != 0 {
		t.Fatalf("index requests = %d notices = %+v, want none", f.piHits.Load(), f.searcher.DirectoryNotices())
	}
}

func assertNoCredentialIn(t *testing.T, notices []graph.FeedDirectoryNotice, values ...string) {
	t.Helper()
	for _, notice := range notices {
		text := notice.ID + notice.State + notice.Detail + notice.Label["en"] + notice.Label["fr"]
		for _, value := range values {
			if strings.Contains(text, value) {
				t.Fatalf("notice %+v carries a credential", notice)
			}
		}
	}
}
