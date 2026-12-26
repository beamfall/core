package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store/storetest"
	feeds "github.com/beamfall/plugin-podcasts"
)

type mapSecrets map[string]string

func (m mapSecrets) Secret(name string) (string, error) {
	if v, ok := m[name]; ok {
		return v, nil
	}
	return "", errors.New("missing")
}

type trendingFixture struct {
	hits          atomic.Int32
	brokenHits    atomic.Int32
	throttledHits atomic.Int32
	lastReq       atomic.Pointer[http.Request]
	base          string
	searcher      *feedDirectorySearcher
}

// trendingSearcher builds a searcher on the loopback-permitting fetcher with
// its own request-budget file, as the compiled hook does.
func trendingSearcher(t *testing.T, secrets app.SecretSource, state *trendingState) *feedDirectorySearcher {
	t.Helper()
	searcher := newFeedDirectorySearcher(scrape.New(scrape.WithInsecureLoopback()), secrets, "", "", filepath.Join(t.TempDir(), "feed-budget.json"), time.Now)
	searcher.trending = state
	return searcher
}

func newTrendingFixture(t *testing.T, secrets mapSecrets, appleChart bool) *trendingFixture {
	t.Helper()
	f := &trendingFixture{}
	mux := http.NewServeMux()
	mux.HandleFunc("/pi", func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.lastReq.Store(r)
		_, _ = w.Write([]byte(`{"feeds":[{"title":"PI Show","url":"https://feeds.example.com/pi.xml","image":"https://img.example.com/pi.jpg","description":"d"}]}`))
	})
	mux.HandleFunc("/chart/api/v2/ca/podcasts/top/25/podcasts.json", func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.lastReq.Store(r)
		_, _ = w.Write([]byte(`{"feed":{"results":[{"id":"11","name":"A"},{"id":"22","name":"B"},{"id":"x","name":"bad"}]}}`))
	})
	mux.HandleFunc("/lookup", func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.lastReq.Store(r)
		_, _ = w.Write([]byte(`{"results":[{"collectionId":22,"collectionName":"B","feedUrl":"https://feeds.example.com/b.xml","artworkUrl600":"https://img.example.com/b.jpg"},{"collectionId":11,"collectionName":"A","feedUrl":"https://feeds.example.com/a.xml"}]}`))
	})
	mux.HandleFunc("/broken/", func(w http.ResponseWriter, _ *http.Request) {
		f.brokenHits.Add(1)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	})
	mux.HandleFunc("/throttled/", func(w http.ResponseWriter, _ *http.Request) {
		f.throttledHits.Add(1)
		http.Error(w, "slow down", http.StatusTooManyRequests)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	f.base = srv.URL
	state := newTrendingState(appleChart)
	state.indexURL = srv.URL + "/pi"
	state.appleChartBase = srv.URL + "/chart"
	state.appleLookupBase = srv.URL
	f.searcher = trendingSearcher(t, secrets, state)
	return f
}

func TestTrendingFeedsDisabledMakesNoRequests(t *testing.T) {
	f := newTrendingFixture(t, mapSecrets{}, false)
	got, err := f.searcher.TrendingFeeds(context.Background(), "ca", "fr")
	if err != nil || len(got) != 0 || f.hits.Load() != 0 {
		t.Fatalf("got %v err %v hits %d, want empty and no requests", got, err, f.hits.Load())
	}
}

func TestTrendingFeedsPodcastIndexSendsOnlyLocaleAndSignedAuth(t *testing.T) {
	f := newTrendingFixture(t, mapSecrets{"podcast-index-key": "k", "podcast-index-secret": "s"}, false)
	got, err := f.searcher.TrendingFeeds(context.Background(), "ca", "fr")
	if err != nil || len(got) != 1 || got[0].Source != graph.TrendingSourceIndex || got[0].ArtworkURL == "" {
		t.Fatalf("got %+v err %v", got, err)
	}
	req := f.lastReq.Load()
	if req.URL.Query().Get("lang") != "fr" || req.Header.Get("X-Auth-Key") != "k" || req.Header.Get("Authorization") == "" {
		t.Fatalf("request %s headers %v", req.URL, req.Header)
	}
	if strings.Contains(req.URL.RawQuery, "ca") && strings.Contains(req.URL.RawQuery, "region") {
		t.Fatalf("unexpected region in %s", req.URL.RawQuery)
	}
	if req.Header.Get("Cookie") != "" || req.Header.Get("Referer") != "" {
		t.Fatalf("identifying headers sent: %v", req.Header)
	}
}

func TestTrendingFeedsAppleChartKeepsOrderAndSkipsBadIDs(t *testing.T) {
	f := newTrendingFixture(t, mapSecrets{}, true)
	got, err := f.searcher.TrendingFeeds(context.Background(), "ca", "en")
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v err %v", got, err)
	}
	if got[0].Title != "A" || got[1].FeedURL != "https://feeds.example.com/b.xml" || got[0].Source != graph.TrendingSourceChart {
		t.Fatalf("order/fields wrong: %+v", got)
	}
	if id := f.lastReq.Load().URL.Query().Get("id"); id != "11,22" {
		t.Fatalf("lookup id = %q, want only numeric ids", id)
	}
}

func TestTrendingFeedsCachesAndDegradesPerSource(t *testing.T) {
	f := newTrendingFixture(t, mapSecrets{"podcast-index-key": "k", "podcast-index-secret": "s"}, true)
	now := time.Unix(1_000_000, 0)
	f.searcher.trending.now = func() time.Time { return now }
	// Break the chart so only Podcast Index results arrive.
	f.searcher.trending.appleChartBase = f.base + "/broken"
	got, _ := f.searcher.TrendingFeeds(context.Background(), "ca", "en")
	if len(got) != 1 || got[0].Source != graph.TrendingSourceIndex {
		t.Fatalf("got %+v, want PI only when chart fails", got)
	}
	if n := f.brokenHits.Load(); n != 1 {
		t.Fatalf("failing chart attempts = %d, want 1", n)
	}
	before := f.hits.Load()
	_, _ = f.searcher.TrendingFeeds(context.Background(), "ca", "en")
	if f.hits.Load() != before || f.brokenHits.Load() != 1 {
		t.Fatalf("second call within TTL hit upstream (hits %d, chart attempts %d)", f.hits.Load()-before, f.brokenHits.Load())
	}
	now = now.Add(trendingFailureTTL + time.Second)
	_, _ = f.searcher.TrendingFeeds(context.Background(), "ca", "en")
	if f.brokenHits.Load() != 2 || f.hits.Load() != before {
		t.Fatalf("after the failure TTL: chart attempts %d (want 2), index hits %d (want 0)", f.brokenHits.Load(), f.hits.Load()-before)
	}
	now = now.Add(2 * time.Hour)
	_, _ = f.searcher.TrendingFeeds(context.Background(), "ca", "en")
	if f.hits.Load() == before {
		t.Fatal("expired entry was not refetched")
	}
}

func TestTrendingFeedsCacheVariesByBothLocaleCodes(t *testing.T) {
	t.Run("Podcast Index varies by region with the same language", func(t *testing.T) {
		f := newTrendingFixture(t, mapSecrets{"podcast-index-key": "k", "podcast-index-secret": "s"}, false)
		_, _ = f.searcher.TrendingFeeds(t.Context(), "ca", "en")
		_, _ = f.searcher.TrendingFeeds(t.Context(), "us", "en")
		_, _ = f.searcher.TrendingFeeds(t.Context(), "us", "en")
		if got := f.hits.Load(); got != 2 {
			t.Fatalf("upstream requests = %d, want one per region/language pair", got)
		}
	})
	t.Run("Apple varies by language with the same region", func(t *testing.T) {
		f := newTrendingFixture(t, mapSecrets{}, true)
		_, _ = f.searcher.TrendingFeeds(t.Context(), "ca", "en")
		_, _ = f.searcher.TrendingFeeds(t.Context(), "ca", "fr")
		_, _ = f.searcher.TrendingFeeds(t.Context(), "ca", "fr")
		if got := f.hits.Load(); got != 4 {
			t.Fatalf("upstream requests = %d, want one chart and lookup per region/language pair", got)
		}
	})
}

func TestTrendingCachePrunesExpiredLocaleEntries(t *testing.T) {
	state := newTrendingState(false)
	now := time.Unix(1_000_000, 0)
	state.now = func() time.Time { return now }
	fetch := func(context.Context) ([]graph.FeedTrendingResult, error) { return nil, nil }
	state.cached(t.Context(), "pi:ca:en", fetch)
	now = now.Add(trendingTTL - time.Minute)
	state.cached(t.Context(), "pi:us:en", fetch)
	now = now.Add(trendingFailureTTL)
	state.cached(t.Context(), "pi:ca:fr", fetch)
	if _, ok := state.cache["pi:ca:en"]; ok {
		t.Fatal("expired cache entry was retained")
	}
	if _, ok := state.cache["pi:us:en"]; !ok {
		t.Fatal("unexpired cache entry was removed")
	}
}

func TestTrendingCacheBoundsLiveLocaleEntries(t *testing.T) {
	state := newTrendingState(false)
	now := time.Unix(1_000_000, 0)
	state.now = func() time.Time { return now }
	fetch := func(context.Context) ([]graph.FeedTrendingResult, error) { return nil, nil }
	for i := range trendingCacheSize + 1 {
		state.cached(t.Context(), fmt.Sprintf("pi:locale-%03d", i), fetch)
		now = now.Add(time.Second)
	}
	if got := len(state.cache); got != trendingCacheSize {
		t.Fatalf("cache entries = %d, want %d", got, trendingCacheSize)
	}
	if _, ok := state.cache["pi:locale-000"]; ok {
		t.Fatal("earliest-expiring locale was retained after capacity eviction")
	}
	if _, ok := state.cache[fmt.Sprintf("pi:locale-%03d", trendingCacheSize)]; !ok {
		t.Fatal("new locale was not admitted at capacity")
	}
}

func TestTrendingCacheBoundsNovelInFlightLocalesAndKeepsJoining(t *testing.T) {
	state := newTrendingState(false)
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	var started atomic.Int32
	fetch := func(ctx context.Context) ([]graph.FeedTrendingResult, error) {
		started.Add(1)
		select {
		case <-release:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	results := make(chan []graph.FeedTrendingResult, trendingInFlightLimit+1)
	for i := range trendingInFlightLimit {
		key := fmt.Sprintf("pi:locale-%03d", i)
		go func() { results <- state.cached(t.Context(), key, fetch) }()
	}
	waitForTrendingWaiters(t, state, trendingInFlightLimit)
	// A registered waiter's fetch runs in its own goroutine and counts itself
	// later, so wait for every fetch to start before asserting none more do
	// (CORE-3893).
	waitForStartedFetches(t, &started, trendingInFlightLimit)
	if got := state.cached(t.Context(), "pi:overflow", fetch); len(got) != 0 {
		t.Fatalf("overflow result = %+v, want empty", got)
	}
	if got := started.Load(); got != trendingInFlightLimit {
		t.Fatalf("overflow started fetch %d, want %d total", got, trendingInFlightLimit)
	}

	// Capacity must never reject a caller for a key already in flight.
	go func() { results <- state.cached(t.Context(), "pi:locale-000", fetch) }()
	waitForTrendingWaiters(t, state, trendingInFlightLimit+1)
	if got := started.Load(); got != trendingInFlightLimit {
		t.Fatalf("joining an existing key started fetch %d, want %d total", got, trendingInFlightLimit)
	}

	close(release)
	for range trendingInFlightLimit + 1 {
		select {
		case <-results:
		case <-time.After(5 * time.Second):
			t.Fatal("bounded in-flight caller did not finish")
		}
	}
}

func TestTrendingFeedsNilSecretsServesOptedInChart(t *testing.T) {
	f := newTrendingFixture(t, nil, true)
	f.searcher.secrets = nil
	got, err := f.searcher.TrendingFeeds(context.Background(), "ca", "en")
	if err != nil || len(got) != 2 || got[0].Source != graph.TrendingSourceChart {
		t.Fatalf("got %+v err %v, want the chart without index credentials", got, err)
	}
}

func TestTrendingFeedsDropsRefusedFeedAddresses(t *testing.T) {
	var hits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/pi", func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"feeds":[{"title":"Creds","url":"https://user:pw@feeds.example.com/c.xml"},{"title":"Token","url":"https://feeds.example.com/t.xml?token=abc"},{"title":"Fine","url":"https://feeds.example.com/ok.xml"}]}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	state := newTrendingState(false)
	state.indexURL = srv.URL + "/pi"
	searcher := trendingSearcher(t, mapSecrets{"podcast-index-key": "k", "podcast-index-secret": "s"}, state)
	for range 2 { // the second read comes from the cache, which holds only the checked entries
		got, err := searcher.TrendingFeeds(context.Background(), "ca", "en")
		if err != nil || len(got) != 1 || got[0].Title != "Fine" {
			t.Fatalf("got %+v err %v, want only the followable address", got, err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("index hits = %d, want 1", hits.Load())
	}
}

func TestTrendingFeedsSpendsTheSearchRequestBudget(t *testing.T) {
	f := newTrendingFixture(t, mapSecrets{"podcast-index-key": "k", "podcast-index-secret": "s"}, true)
	for i := range feedRequestsPerMin {
		if err := f.searcher.admitRequest(); err != nil {
			t.Fatalf("admitRequest %d: %v", i, err)
		}
	}
	got, err := f.searcher.TrendingFeeds(context.Background(), "ca", "en")
	if err != nil || len(got) != 0 || f.hits.Load() != 0 {
		t.Fatalf("got %+v err %v hits %d, want empty and no request once the budget is spent", got, err, f.hits.Load())
	}
	// The refusal is not cached: once the budget refills, well inside the
	// failure TTL, Trending answers again.
	later := time.Now().Add(2 * time.Minute)
	f.searcher.now = func() time.Time { return later }
	got, err = f.searcher.TrendingFeeds(context.Background(), "ca", "en")
	if err != nil {
		t.Fatal(err)
	}
	if index, chart := countTrendingSources(got); index != 1 || chart != 2 {
		t.Fatalf("after the budget refilled: %d index and %d chart results, want 1 and 2", index, chart)
	}
}

func countTrendingSources(results []graph.FeedTrendingResult) (index, chart int) {
	for _, r := range results {
		switch r.Source {
		case graph.TrendingSourceIndex:
			index++
		case graph.TrendingSourceChart:
			chart++
		}
	}
	return index, chart
}

func TestTrendingFeedsLookupRefusedByBudgetIsNotCached(t *testing.T) {
	f := newTrendingFixture(t, mapSecrets{}, true)
	for range feedRequestsPerMin - 1 {
		if err := f.searcher.admitRequest(); err != nil {
			t.Fatal(err)
		}
	}
	// The last token pays for the chart; the lookup is refused.
	if got, err := f.searcher.TrendingFeeds(context.Background(), "ca", "en"); err != nil || len(got) != 0 {
		t.Fatalf("got %+v err %v, want empty when the lookup is refused", got, err)
	}
	later := time.Now().Add(2 * time.Minute)
	f.searcher.now = func() time.Time { return later }
	got, err := f.searcher.TrendingFeeds(context.Background(), "ca", "en")
	if _, chart := countTrendingSources(got); err != nil || chart != 2 {
		t.Fatalf("got %+v err %v after the budget refilled, want the two chart results", got, err)
	}
}

func TestTrendingFeedsCachesAnUpstream429(t *testing.T) {
	f := newTrendingFixture(t, mapSecrets{}, true)
	f.searcher.trending.appleChartBase = f.base + "/throttled"
	for range 2 {
		if got, err := f.searcher.TrendingFeeds(context.Background(), "ca", "en"); err != nil || len(got) != 0 {
			t.Fatalf("got %+v err %v, want empty while the directory throttles", got, err)
		}
	}
	if n := f.throttledHits.Load(); n != 1 {
		t.Fatalf("throttled directory requests = %d, want 1 within the failure TTL", n)
	}
}

// waitForStartedFetches waits until want fetches have started, failing if
// more than want start or the deadline passes first.
func waitForStartedFetches(t *testing.T, started *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := started.Load()
		if got > want {
			t.Fatalf("started fetches = %d, want %d", got, want)
		}
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("started fetches = %d, want %d", got, want)
		}
		time.Sleep(time.Millisecond)
	}
}

// waitForTrendingWaiters waits until the single in-flight trending fetch has
// want callers.
func waitForTrendingWaiters(t *testing.T, state *trendingState, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		state.mu.Lock()
		n := 0
		for _, call := range state.inFlight {
			n += call.waiters
		}
		state.mu.Unlock()
		if n == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("in-flight trending waiters = %d, want %d", n, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestTrendingFeedsSlowRegionDoesNotBlockAnother(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var caHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/chart/api/v2/{region}/podcasts/top/25/podcasts.json", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("region") == "ca" {
			if caHits.Add(1) == 1 {
				close(entered)
			}
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		_, _ = w.Write([]byte(`{"feed":{"results":[{"id":"11","name":"A"}]}}`))
	})
	mux.HandleFunc("/lookup", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"collectionId":11,"collectionName":"A","feedUrl":"https://feeds.example.com/a.xml"}]}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	state := newTrendingState(true)
	state.appleChartBase = srv.URL + "/chart"
	state.appleLookupBase = srv.URL
	searcher := trendingSearcher(t, mapSecrets{}, state)

	slow := make(chan []graph.FeedTrendingResult, 1)
	go func() {
		got, _ := searcher.TrendingFeeds(context.Background(), "ca", "en")
		slow <- got
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("ca chart request never arrived")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if got, err := searcher.TrendingFeeds(ctx, "us", "en"); err != nil || len(got) != 1 {
		t.Fatalf("us chart while ca is in flight: got %+v err %v", got, err)
	}
	// A second ca caller joins the in-flight fetch, and leaving returns at
	// once without waiting on it.
	joined, leave := context.WithCancel(context.Background())
	defer leave()
	second := make(chan []graph.FeedTrendingResult, 1)
	go func() {
		got, _ := searcher.TrendingFeeds(joined, "ca", "en")
		second <- got
	}()
	waitForTrendingWaiters(t, state, 2)
	leave()
	select {
	case got := <-second:
		if len(got) != 0 {
			t.Fatalf("departed waiter got %+v, want empty", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("departed waiter did not return")
	}
	close(release)
	if got := <-slow; len(got) != 1 {
		t.Fatalf("slow ca chart got %+v, want 1 result", got)
	}
	if n := caHits.Load(); n != 1 {
		t.Fatalf("ca chart requests = %d, want 1 shared by both waiters", n)
	}
}

func TestTrendingFeedsCanceledContextDoesNotPoisonCache(t *testing.T) {
	var failFirst atomic.Bool
	failFirst.Store(true)
	mux := http.NewServeMux()
	mux.HandleFunc("/pi", func(w http.ResponseWriter, r *http.Request) {
		if failFirst.Load() {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"feeds":[{"title":"Recovered PI","url":"https://feeds.example.com/pi.xml"}]}`))
	})
	mux.HandleFunc("/chart/api/v2/ca/podcasts/top/25/podcasts.json", func(w http.ResponseWriter, r *http.Request) {
		if failFirst.Load() {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"feed":{"results":[{"id":"11","name":"Recovered Chart"}]}}`))
	})
	mux.HandleFunc("/lookup", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"collectionId":11,"collectionName":"Recovered Chart","feedUrl":"https://feeds.example.com/chart.xml"}]}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	state := newTrendingState(true)
	state.indexURL = srv.URL + "/pi"
	state.appleChartBase = srv.URL + "/chart"
	state.appleLookupBase = srv.URL
	searcher := trendingSearcher(t, mapSecrets{"podcast-index-key": "k", "podcast-index-secret": "s"}, state)

	cancelCtx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(25*time.Millisecond, cancel)
	if got, err := searcher.TrendingFeeds(cancelCtx, "ca", "en"); err != nil || len(got) != 0 {
		t.Fatalf("canceled call got %+v err %v, want empty nil", got, err)
	}

	deadlineCtx, cancelDeadline := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancelDeadline()
	if got, err := searcher.TrendingFeeds(deadlineCtx, "ca", "en"); err != nil || len(got) != 0 {
		t.Fatalf("expired deadline call got %+v err %v, want empty nil", got, err)
	}

	failFirst.Store(false)
	got, err := searcher.TrendingFeeds(context.Background(), "ca", "en")
	if err != nil || len(got) != 2 {
		t.Fatalf("healthy follow-up got %+v err %v, want 2 recovered results", got, err)
	}
	if got[0].Title != "Recovered PI" || got[1].Title != "Recovered Chart" {
		t.Fatalf("unexpected follow-up results: %+v", got)
	}
}

// TestTrendingFeedsLiveServerOverHTTP boots throwaway full beamfall server
// instances (config.Load + app.New + Run) and queries trendingFeeds over real
// HTTP POST /api/graphql against loopback directory fixtures.
func TestTrendingFeedsLiveServerOverHTTP(t *testing.T) {
	var (
		piHits     atomic.Int32
		appleHits  atomic.Int32
		lastPILang atomic.Value
		lastPIKey  atomic.Value
		lastCookie atomic.Value
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/pi", func(w http.ResponseWriter, r *http.Request) {
		piHits.Add(1)
		lastPILang.Store(r.URL.Query().Get("lang"))
		lastPIKey.Store(r.Header.Get("X-Auth-Key"))
		lastCookie.Store(r.Header.Get("Cookie"))
		_, _ = w.Write([]byte(`{"feeds":[{"title":"PI Live","url":"https://feeds.example.com/pi-live.xml","image":"https://img.example.com/pi-live.jpg","description":"From PI"}]}`))
	})
	mux.HandleFunc("/chart/api/v2/ca/podcasts/top/25/podcasts.json", func(w http.ResponseWriter, r *http.Request) {
		appleHits.Add(1)
		_, _ = w.Write([]byte(`{"feed":{"results":[{"id":"101","name":"Chart Live"}]}}`))
	})
	mux.HandleFunc("/lookup", func(w http.ResponseWriter, r *http.Request) {
		appleHits.Add(1)
		if r.URL.Query().Get("id") != "101" || r.URL.Query().Get("country") != "ca" {
			http.Error(w, "unexpected lookup params", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"collectionId":101,"collectionName":"Chart Live","feedUrl":"https://feeds.example.com/chart-live.xml","artworkUrl600":"https://img.example.com/chart-live.jpg"}]}`))
	})
	fixtures := httptest.NewServer(mux)
	t.Cleanup(fixtures.Close)

	t.Run("neither_enabled_makes_no_outbound_request", func(t *testing.T) {
		piHits.Store(0)
		appleHits.Store(0)
		addr := bootTrendingLiveServer(t, storetest.MigratedDataDir(t), map[string]string{"BEAMFALL_PODCAST_APPLE_CHART": "false"}, fixtures.URL)
		got := queryTrendingOverHTTP(t, addr, "CA", "fr")
		if len(got) != 0 || piHits.Load() != 0 || appleHits.Load() != 0 {
			t.Fatalf("got=%+v piHits=%d appleHits=%d, want empty and 0 requests", got, piHits.Load(), appleHits.Load())
		}
	})

	t.Run("podcast_index_key_only", func(t *testing.T) {
		piHits.Store(0)
		appleHits.Store(0)
		dataDir := t.TempDir()
		secretsDir := filepath.Join(dataDir, "secrets")
		if err := os.MkdirAll(secretsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(secretsDir, "podcast-index-key"), []byte("live-key\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(secretsDir, "podcast-index-secret"), []byte("live-secret\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		addr := bootTrendingLiveServer(t, dataDir, map[string]string{"BEAMFALL_PODCAST_APPLE_CHART": "false"}, fixtures.URL)
		got := queryTrendingOverHTTP(t, addr, "CA", "fr")
		if len(got) != 1 || got[0].Title != "PI Live" || got[0].Source != graph.TrendingSourceIndex {
			t.Fatalf("got=%+v, want 1 PI Live entry", got)
		}
		if piHits.Load() != 1 || appleHits.Load() != 0 {
			t.Fatalf("hits pi=%d apple=%d, want 1/0", piHits.Load(), appleHits.Load())
		}
		if lastPILang.Load() != "fr" || lastPIKey.Load() != "live-key" || lastCookie.Load() != "" {
			t.Fatalf("unexpected PI request metadata lang=%v key=%v cookie=%v", lastPILang.Load(), lastPIKey.Load(), lastCookie.Load())
		}
		// Startup moved the pair from the old unscoped refs to the podcasts
		// plugin's scoped refs (CORE-4277).
		for _, ref := range []string{indexCredentialKeyRef, indexCredentialSecretRef} {
			if _, err := os.Stat(filepath.Join(secretsDir, ref)); !os.IsNotExist(err) {
				t.Fatalf("unscoped %s still present: %v", ref, err)
			}
			if _, err := os.Stat(filepath.Join(secretsDir, plugin.ScopedCredentialRef(feeds.Bundle().ID, ref))); err != nil {
				t.Fatalf("scoped %s missing: %v", ref, err)
			}
		}
	})

	t.Run("apple_chart_default_on", func(t *testing.T) {
		piHits.Store(0)
		appleHits.Store(0)
		addr := bootTrendingLiveServer(t, storetest.MigratedDataDir(t), map[string]string{}, fixtures.URL)
		got := queryTrendingOverHTTP(t, addr, "CA", "fr")
		if len(got) != 1 || got[0].Title != "Chart Live" || got[0].Source != graph.TrendingSourceChart || got[0].FeedURL != "https://feeds.example.com/chart-live.xml" {
			t.Fatalf("got=%+v, want 1 Chart Live entry", got)
		}
		if piHits.Load() != 0 || appleHits.Load() != 2 {
			t.Fatalf("hits pi=%d apple=%d, want 0/2", piHits.Load(), appleHits.Load())
		}
	})
}

func bootTrendingLiveServer(t *testing.T, dataDir string, extraEnv map[string]string, fixtureURL string) string {
	t.Helper()
	env := map[string]string{
		"BEAMFALL_ADDR":                   "127.0.0.1:0",
		"BEAMFALL_DATA_DIR":               dataDir,
		"BEAMFALL_SERVER_NAME":            "TrendingLiveCheck",
		"BEAMFALL_DISCOVERY_ENABLED":      "false",
		"BEAMFALL_SEED_PROFILE":           "conformance",
		"BEAMFALL_ALLOW_CONFORMANCE_SEED": "true",
	}
	for k, v := range extraEnv {
		env[k] = v
	}
	cfg, err := config.Load(nil, func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	hooks := firstPartyHooks()
	origNew := hooks.FeedSearcher.New
	hooks.FeedSearcher = &app.FeedSearcherHook{
		PluginID:          hooks.FeedSearcher.PluginID,
		RequiredScraperID: hooks.FeedSearcher.RequiredScraperID,
		New: func(_ *scrape.Engine, secrets app.SecretSource, budgetFile string, opts app.FeedSearcherOptions) graph.FeedSearcher {
			searcher := origNew(scrape.New(scrape.WithInsecureLoopback()), secrets, budgetFile, opts).(*feedDirectorySearcher)
			searcher.trending.indexURL = fixtureURL + "/pi"
			searcher.trending.appleChartBase = fixtureURL + "/chart"
			searcher.trending.appleLookupBase = fixtureURL
			return searcher
		},
	}

	beamfall, err := app.New(context.Background(), cfg, discardLogger(), firstPartyBundles(), hooks)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- beamfall.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-runErr:
			if err != nil {
				t.Errorf("Run returned error: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("Run did not stop within 10s")
		}
	})

	addrCtx, addrCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer addrCancel()
	addr := beamfall.Addr(addrCtx)
	if addr == "" {
		t.Fatal("server did not bind a listener within 5s")
	}
	return addr
}

func queryTrendingOverHTTP(t *testing.T, addr, region, language string) []graph.FeedTrendingResult {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"query":     `query Trending($region: String, $language: String) { trendingFeeds(region: $region, language: $language) { title feedURL artworkURL description source } }`,
		"variables": map[string]any{"region": region, "language": language},
	})
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Data struct {
			TrendingFeeds []graph.FeedTrendingResult `json:"trendingFeeds"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	serveActionGraphQLJSON(t, addr, string(payload), &resp)
	if len(resp.Errors) != 0 {
		t.Fatalf("trendingFeeds over HTTP returned errors: %#v", resp.Errors)
	}
	return resp.Data.TrendingFeeds
}
