package main

import (
	"context"
	"crypto/sha1" //nolint:gosec // the directory API mandates a SHA-1 request signature; not used for secrecy
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/scrape"
)

// Trending shows (CORE-3554). Two public directories: the keyed index's
// trending list needs the key pair searchFeeds already reads, the operator's
// or the one an official build bundles (CORE-3005); Apple's top-shows chart
// needs the apple-chart operator env var. A request carries the server's fixed
// User-Agent plus a two-letter region and language, nothing about an install,
// Profile or library.
const (
	trendingLimit         = 25
	trendingTTL           = time.Hour
	trendingFailureTTL    = 5 * time.Minute
	trendingCacheSize     = feedSearchCacheSize
	trendingInFlightLimit = feedRequestsPerMin
	indexTrendURL         = "https://api.podcastindex.org/api/1.0/podcasts/trending"
	appleChartBase        = "https://rss.marketingtools.apple.com"
	appleLookupBase       = "https://itunes.apple.com"
)

type trendingEntry struct {
	results []graph.FeedTrendingResult
	expires time.Time
}

// trendingCall is one upstream fetch shared by every caller waiting on its key.
type trendingCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	results []graph.FeedTrendingResult
}

// trendingDocs fetches one directory document. The searcher's FetchDocument
// applies the SSRF-gated fetcher, body cap and request budget search uses.
type trendingDocs interface {
	FetchDocument(ctx context.Context, rawURL string, headers map[string]string) ([]byte, error)
}

// trendingState is the per-server cache and endpoint set. The bases are fields
// so tests point them at loopback fixtures.
type trendingState struct {
	indexURL        string
	appleChartBase  string
	appleLookupBase string
	appleChart      bool
	now             func() time.Time

	mu       sync.Mutex
	cache    map[string]trendingEntry
	inFlight map[string]*trendingCall
	pruneAt  time.Time
}

func newTrendingState(appleChart bool) *trendingState {
	return &trendingState{
		indexURL:        indexTrendURL,
		appleChartBase:  appleChartBase,
		appleLookupBase: appleLookupBase,
		appleChart:      appleChart,
		now:             time.Now,
		cache:           map[string]trendingEntry{},
		inFlight:        map[string]*trendingCall{},
	}
}

// TrendingFeeds returns the keyed index trending list (when keyed) followed by the
// Apple chart (when opted in). One failing source never hides the other, and
// with neither enabled no request is made. Entries whose feed address the
// document fetcher would refuse are dropped, as for search.
func (s *feedDirectorySearcher) TrendingFeeds(ctx context.Context, region, language string) ([]graph.FeedTrendingResult, error) {
	state := s.trending
	if state == nil {
		return []graph.FeedTrendingResult{}, nil
	}
	localeKey := region + ":" + language
	out := []graph.FeedTrendingResult{}
	if key, secret, ok := s.indexCredentials(); ok {
		out = append(out, state.cached(ctx, "pi:"+localeKey, func(ctx context.Context) ([]graph.FeedTrendingResult, error) {
			results, err := state.fetchIndex(ctx, s, key, secret, language, "")
			s.noteIndexResult(key, secret, err)
			return s.validTrendingResults(results), err
		})...)
	}
	if state.appleChart {
		out = append(out, state.cached(ctx, "apple:"+localeKey, func(ctx context.Context) ([]graph.FeedTrendingResult, error) {
			results, err := state.fetchAppleChart(ctx, s, region)
			return s.validTrendingResults(results), err
		})...)
	}
	return out, nil
}

// indexCredentials returns the Podcast Index pair the searcher may use now:
// the configured pair, unless the index refused or rate-limited it
// (CORE-3005), in which case callers stay on the keyless directory.
func (s *feedDirectorySearcher) indexCredentials() (key, secret string, ok bool) {
	key, secret, ok = s.configuredIndexCredentials()
	if !ok || !s.index.usable(key, secret, s.now()) {
		return "", "", false
	}
	return key, secret, true
}

// noteIndexResult parks the pair after an index 401, 403 or 429.
func (s *feedDirectorySearcher) noteIndexResult(key, secret string, err error) {
	s.index.record(key, secret, err, s.now())
}

// configuredIndexCredentials reads the operator's pair, else the pair an
// official build bundled; a source build has neither.
func (s *feedDirectorySearcher) configuredIndexCredentials() (key, secret string, ok bool) {
	if s.secrets == nil {
		return "", "", false
	}
	key, keyErr := s.secrets.Secret(indexCredentialKeyRef)
	secret, secretErr := s.secrets.Secret(indexCredentialSecretRef)
	if keyErr != nil || secretErr != nil || strings.TrimSpace(key) == "" || strings.TrimSpace(secret) == "" {
		return "", "", false
	}
	return strings.TrimSpace(key), strings.TrimSpace(secret), true
}

func (s *feedDirectorySearcher) validTrendingResults(results []graph.FeedTrendingResult) []graph.FeedTrendingResult {
	return slices.DeleteFunc(results, func(result graph.FeedTrendingResult) bool {
		feed, err := url.Parse(result.FeedURL)
		return err != nil || s.engine.CheckDocumentURL(feed) != nil
	})
}

// cached serves a fresh entry, else joins the key's in-flight fetch so
// concurrent readers share one upstream call. The lock covers only cache
// bookkeeping, so one slow source or region never delays another. Each caller
// waits with its own deadline and the last to leave cancels the fetch.
func (st *trendingState) cached(ctx context.Context, key string, fetch func(context.Context) ([]graph.FeedTrendingResult, error)) []graph.FeedTrendingResult {
	if ctx.Err() != nil {
		return nil
	}
	st.mu.Lock()
	now := st.now()
	// Drop expired entries for locales that may never be requested again.
	if !now.Before(st.pruneAt) {
		for cacheKey, entry := range st.cache {
			if !now.Before(entry.expires) {
				delete(st.cache, cacheKey)
			}
		}
		st.pruneAt = now.Add(trendingFailureTTL)
	}
	if entry, ok := st.cache[key]; ok && now.Before(entry.expires) {
		st.mu.Unlock()
		return slices.Clone(entry.results)
	}
	call := st.inFlight[key]
	if call == nil {
		// A valid locale still has a large key space. Bound novel misses so a
		// caller cannot turn that key space into unbounded goroutines and
		// upstream work. Existing callers may always join their shared fetch.
		if len(st.inFlight) >= trendingInFlightLimit {
			st.mu.Unlock()
			return nil
		}
		shared, cancel := context.WithCancel(context.WithoutCancel(ctx))
		call = &trendingCall{done: make(chan struct{}), cancel: cancel}
		st.inFlight[key] = call
		go st.run(shared, key, call, fetch)
	}
	call.waiters++
	st.mu.Unlock()

	select {
	case <-call.done:
		return slices.Clone(call.results)
	case <-ctx.Done():
		st.mu.Lock()
		call.waiters--
		if call.waiters == 0 && st.inFlight[key] == call {
			delete(st.inFlight, key)
			call.cancel()
		}
		st.mu.Unlock()
		return nil
	}
}

// run performs one shared fetch. A failure, an upstream 429 included, is
// cached as empty for a short period so an outage is not retried per request;
// a fetch abandoned by every caller, or refused by the local request budget
// (which refills within a minute), is never cached.
func (st *trendingState) run(ctx context.Context, key string, call *trendingCall, fetch func(context.Context) ([]graph.FeedTrendingResult, error)) {
	defer call.cancel()
	results, err := fetch(ctx)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.inFlight[key] == call {
		delete(st.inFlight, key)
		switch {
		case err == nil:
			st.store(key, trendingEntry{results: results, expires: st.now().Add(trendingTTL)})
		case ctx.Err() == nil && !budgetRefused(err):
			st.store(key, trendingEntry{expires: st.now().Add(trendingFailureTTL)})
		}
	}
	if err == nil {
		call.results = results
	}
	close(call.done)
}

// store keeps the locale cache at a fixed size. Expired rows are normally
// removed by cached's periodic prune; when every retained row is live, evict
// the one closest to expiry before admitting a new locale.
//
// The caller must hold st.mu.
func (st *trendingState) store(key string, entry trendingEntry) {
	if _, replacing := st.cache[key]; !replacing {
		for len(st.cache) >= trendingCacheSize {
			var oldestKey string
			var oldestExpiry time.Time
			for cacheKey, cached := range st.cache {
				if oldestKey == "" || cached.expires.Before(oldestExpiry) ||
					(cached.expires.Equal(oldestExpiry) && cacheKey < oldestKey) {
					oldestKey = cacheKey
					oldestExpiry = cached.expires
				}
			}
			delete(st.cache, oldestKey)
		}
	}
	st.cache[key] = entry
}

// budgetRefused reports a fetch the local request budget refused before any
// request left, as opposed to a directory answering 429.
func budgetRefused(err error) bool {
	return errors.Is(err, graph.ErrFeedSearchThrottled) && !errors.Is(err, scrape.ErrDocumentThrottled)
}

// fetchIndex reads the keyed index trending list, narrowed to one category
// name when category is set.
func (st *trendingState) fetchIndex(ctx context.Context, docs trendingDocs, key, secret, language, category string) ([]graph.FeedTrendingResult, error) {
	unix := strconv.FormatInt(st.now().UTC().Unix(), 10)
	sum := sha1.Sum([]byte(key + secret + unix)) //nolint:gosec // signature scheme mandated by the directory API
	headers := map[string]string{
		"X-Auth-Key":    key,
		"X-Auth-Date":   unix,
		"Authorization": hex.EncodeToString(sum[:]),
	}
	rawURL := fmt.Sprintf("%s?max=%d&lang=%s", st.indexURL, trendingLimit, url.QueryEscape(language))
	if category != "" {
		rawURL += "&cat=" + url.QueryEscape(category)
	}
	data, err := docs.FetchDocument(ctx, rawURL, headers)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Feeds []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Image       string `json:"image"`
			Artwork     string `json:"artwork"`
			Description string `json:"description"`
		} `json:"feeds"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}
	out := make([]graph.FeedTrendingResult, 0, len(parsed.Feeds))
	for _, feed := range parsed.Feeds {
		art := feed.Artwork
		if art == "" {
			art = feed.Image
		}
		out = append(out, graph.FeedTrendingResult{Title: feed.Title, FeedURL: feed.URL, ArtworkURL: art, Description: feed.Description, Source: graph.TrendingSourceIndex})
	}
	return out, nil
}

// fetchAppleChart reads the regional top-shows chart, then resolves the chart's
// ids to feed addresses with one iTunes lookup, keeping the chart's order.
func (st *trendingState) fetchAppleChart(ctx context.Context, docs trendingDocs, region string) ([]graph.FeedTrendingResult, error) {
	chartURL := fmt.Sprintf("%s/api/v2/%s/podcasts/top/%d/podcasts.json", st.appleChartBase, url.PathEscape(region), trendingLimit)
	data, err := docs.FetchDocument(ctx, chartURL, nil)
	if err != nil {
		return nil, err
	}
	var chart struct {
		Feed struct {
			Results []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"results"`
		} `json:"feed"`
	}
	if err := json.Unmarshal(data, &chart); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(chart.Feed.Results))
	for _, item := range chart.Feed.Results {
		if _, err := strconv.ParseUint(item.ID, 10, 64); err == nil {
			ids = append(ids, item.ID)
		}
	}
	if len(ids) == 0 {
		return []graph.FeedTrendingResult{}, nil
	}
	lookupURL := fmt.Sprintf("%s/lookup?id=%s&entity=podcast&country=%s", st.appleLookupBase, strings.Join(ids, ","), url.QueryEscape(region))
	data, err = docs.FetchDocument(ctx, lookupURL, nil)
	if err != nil {
		return nil, err
	}
	var lookup struct {
		Results []struct {
			ID         json.Number `json:"collectionId"`
			Name       string      `json:"collectionName"`
			FeedURL    string      `json:"feedUrl"`
			ArtworkURL string      `json:"artworkUrl600"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &lookup); err != nil {
		return nil, err
	}
	byID := make(map[string]int, len(lookup.Results))
	for i, item := range lookup.Results {
		byID[item.ID.String()] = i
	}
	out := make([]graph.FeedTrendingResult, 0, len(ids))
	for _, id := range ids {
		i, ok := byID[id]
		if !ok || lookup.Results[i].FeedURL == "" {
			continue // an entry without a public feed cannot be followed
		}
		item := lookup.Results[i]
		out = append(out, graph.FeedTrendingResult{Title: item.Name, FeedURL: item.FeedURL, ArtworkURL: item.ArtworkURL, Source: graph.TrendingSourceChart})
	}
	return out, nil
}
