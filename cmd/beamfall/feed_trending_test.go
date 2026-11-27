package main

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/beamfall/core/internal/scrape"
)

type mapSecrets map[string]string

func (m mapSecrets) Secret(name string) (string, error) {
	if v, ok := m[name]; ok {
		return v, nil
	}
	return "", errors.New("missing")
}

type trendingFixture struct {
	hits     atomic.Int32
	lastReq  atomic.Pointer[http.Request]
	searcher feedDirectorySearcher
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
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	state := newTrendingState(appleChart)
	state.indexURL = srv.URL + "/pi"
	state.appleChartBase = srv.URL + "/chart"
	state.appleLookupBase = srv.URL
	f.searcher = feedDirectorySearcher{engine: scrape.New(scrape.WithInsecureLoopback()), secrets: secrets, trending: state}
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
	f.searcher.trending.appleChartBase = "http://127.0.0.1:1/none"
	got, _ := f.searcher.TrendingFeeds(context.Background(), "ca", "en")
	if len(got) != 1 || got[0].Source != graph.TrendingSourceIndex {
		t.Fatalf("got %+v, want PI only when chart fails", got)
	}
	before := f.hits.Load()
	_, _ = f.searcher.TrendingFeeds(context.Background(), "ca", "en")
	if f.hits.Load() != before {
		t.Fatal("second call within TTL hit upstream")
	}
	now = now.Add(2 * time.Hour)
	_, _ = f.searcher.TrendingFeeds(context.Background(), "ca", "en")
	if f.hits.Load() == before {
		t.Fatal("expired entry was not refetched")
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
	searcher := feedDirectorySearcher{
		engine:   scrape.New(scrape.WithInsecureLoopback()),
		secrets:  mapSecrets{"podcast-index-key": "k", "podcast-index-secret": "s"},
		trending: state,
	}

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
		addr := bootTrendingLiveServer(t, t.TempDir(), map[string]string{}, fixtures.URL)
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
		addr := bootTrendingLiveServer(t, dataDir, map[string]string{}, fixtures.URL)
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
	})

	t.Run("apple_chart_opt_in_only", func(t *testing.T) {
		piHits.Store(0)
		appleHits.Store(0)
		addr := bootTrendingLiveServer(t, t.TempDir(), map[string]string{"BEAMFALL_PODCAST_APPLE_CHART": "true"}, fixtures.URL)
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
