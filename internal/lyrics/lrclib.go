package lyrics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultLRCLIBBaseURL   = "https://lrclib.net"
	defaultLRCLIBUserAgent = "Beamfall/1.0 (https://beamfall.com)"
	defaultLRCLIBTimeout   = 6 * time.Second
	lrclibNegativeTTL      = 24 * time.Hour
	lrclibNegativeCap      = 1024
	lrclibMaxResponseBytes = 2 << 20
	lrclibDurationWindowS  = 15
)

// LookupQuery identifies an audio track for online lyrics resolution.
type LookupQuery struct {
	TrackName       string
	ArtistName      string
	AlbumName       string
	DurationSeconds int
}

// OnlineFetcher looks up synced or plain lyrics for a track from an external
// lyrics service.
type OnlineFetcher interface {
	Lookup(ctx context.Context, q LookupQuery) (rawBody string, mediaType string, doc Document, ok bool)
}

// LRCLIBClient queries LRCLIB's /api/get and /api/search endpoints and caches
// definitive negative misses in memory for 24 hours.
type LRCLIBClient struct {
	BaseURL    string
	HTTPClient *http.Client
	UserAgent  string
	Now        func() time.Time

	mu         sync.Mutex
	negOrder   []string
	negExpires map[string]time.Time
}

// NewLRCLIBClient returns an LRCLIBClient targeting https://lrclib.net with a
// 6-second HTTP timeout.
func NewLRCLIBClient() *LRCLIBClient {
	return &LRCLIBClient{
		BaseURL:    defaultLRCLIBBaseURL,
		HTTPClient: &http.Client{Timeout: defaultLRCLIBTimeout},
		UserAgent:  defaultLRCLIBUserAgent,
		Now:        time.Now,
	}
}

type lrclibRecord struct {
	TrackName    string  `json:"trackName"`
	ArtistName   string  `json:"artistName"`
	AlbumName    string  `json:"albumName"`
	Duration     float64 `json:"duration"`
	Instrumental bool    `json:"instrumental"`
	PlainLyrics  string  `json:"plainLyrics"`
	SyncedLyrics string  `json:"syncedLyrics"`
}

// Lookup queries LRCLIB for synced or plain lyrics matching q. It tries
// /api/get first and falls back to /api/search within a ±15s duration window,
// preferring synced lyrics over plain lyrics and skipping instrumental tracks.
func (c *LRCLIBClient) Lookup(ctx context.Context, q LookupQuery) (string, string, Document, bool) {
	if c == nil {
		return "", "", Document{}, false
	}
	track := strings.TrimSpace(q.TrackName)
	if track == "" {
		return "", "", Document{}, false
	}
	artist := strings.TrimSpace(q.ArtistName)
	album := strings.TrimSpace(q.AlbumName)
	if ctx == nil {
		ctx = context.Background()
	}

	negKey := negativeCacheKey(track, artist, album, q.DurationSeconds)
	if c.isNegativeCached(negKey) {
		return "", "", Document{}, false
	}

	baseURL := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultLRCLIBBaseURL
	}

	getParams := url.Values{}
	getParams.Set("track_name", track)
	if artist != "" {
		getParams.Set("artist_name", artist)
	}
	if album != "" {
		getParams.Set("album_name", album)
	}
	if q.DurationSeconds > 0 {
		getParams.Set("duration", strconv.Itoa(q.DurationSeconds))
	}

	rec, status, err := c.fetchRecord(ctx, baseURL+"/api/get?"+getParams.Encode())
	if err != nil {
		return "", "", Document{}, false
	}
	switch status {
	case http.StatusOK:
		if rec.Instrumental {
			c.recordNegativeMiss(negKey)
			return "", "", Document{}, false
		}
		if raw, mediaType, doc, ok := extractLRCLIBRecordLyrics(rec); ok {
			return raw, mediaType, doc, true
		}
	case http.StatusNotFound, http.StatusBadRequest:
		// Fall through to /api/search.
	default:
		return "", "", Document{}, false
	}

	searchParams := url.Values{}
	searchParams.Set("track_name", track)
	if artist != "" {
		searchParams.Set("artist_name", artist)
	}
	records, searchStatus, err := c.fetchRecords(ctx, baseURL+"/api/search?"+searchParams.Encode())
	if err != nil {
		return "", "", Document{}, false
	}
	switch searchStatus {
	case http.StatusOK:
		if raw, mediaType, doc, ok := pickBestLRCLIBMatch(records, album, q.DurationSeconds); ok {
			return raw, mediaType, doc, true
		}
		c.recordNegativeMiss(negKey)
		return "", "", Document{}, false
	case http.StatusNotFound:
		c.recordNegativeMiss(negKey)
		return "", "", Document{}, false
	default:
		return "", "", Document{}, false
	}
}

func (c *LRCLIBClient) fetchRecord(ctx context.Context, endpoint string) (lrclibRecord, int, error) {
	body, status, err := c.doGET(ctx, endpoint)
	if err != nil || status != http.StatusOK {
		return lrclibRecord{}, status, err
	}
	var rec lrclibRecord
	if err := json.Unmarshal(body, &rec); err != nil {
		return lrclibRecord{}, status, err
	}
	return rec, status, nil
}

func (c *LRCLIBClient) fetchRecords(ctx context.Context, endpoint string) ([]lrclibRecord, int, error) {
	body, status, err := c.doGET(ctx, endpoint)
	if err != nil || status != http.StatusOK {
		return nil, status, err
	}
	var records []lrclibRecord
	if err := json.Unmarshal(body, &records); err != nil {
		return nil, status, err
	}
	return records, status, nil
}

func (c *LRCLIBClient) doGET(ctx context.Context, endpoint string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, err
	}
	ua := strings.TrimSpace(c.UserAgent)
	if ua == "" {
		ua = defaultLRCLIBUserAgent
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json")

	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultLRCLIBTimeout}
	}
	resp, err := client.Do(req) // #nosec G704 -- BaseURL is configured by the operator/app (default https://lrclib.net)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, resp.StatusCode, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, lrclibMaxResponseBytes))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

func extractLRCLIBRecordLyrics(rec lrclibRecord) (string, string, Document, bool) {
	if strings.TrimSpace(rec.SyncedLyrics) != "" {
		doc := ParseLRC(rec.SyncedLyrics)
		if !doc.Empty() {
			if doc.Synced {
				return rec.SyncedLyrics, "text/lrc", doc, true
			}
			if strings.TrimSpace(rec.PlainLyrics) == "" {
				return rec.SyncedLyrics, "text/plain", doc, true
			}
		}
	}
	if strings.TrimSpace(rec.PlainLyrics) != "" {
		doc := ParsePlain(rec.PlainLyrics)
		if !doc.Empty() {
			return rec.PlainLyrics, "text/plain", doc, true
		}
	}
	return "", "", Document{}, false
}

type lrclibCandidate struct {
	raw           string
	mediaType     string
	doc           Document
	synced        bool
	albumMatch    bool
	hasDuration   bool
	durationDelta float64
}

func pickBestLRCLIBMatch(records []lrclibRecord, album string, durationSeconds int) (string, string, Document, bool) {
	var best *lrclibCandidate
	for _, rec := range records {
		if rec.Instrumental {
			continue
		}
		var hasDuration bool
		var delta float64
		if durationSeconds > 0 && rec.Duration > 0 {
			delta = math.Abs(rec.Duration - float64(durationSeconds))
			if delta > lrclibDurationWindowS {
				continue
			}
			hasDuration = true
		}
		raw, mediaType, doc, ok := extractLRCLIBRecordLyrics(rec)
		if !ok {
			continue
		}
		cand := lrclibCandidate{
			raw:           raw,
			mediaType:     mediaType,
			doc:           doc,
			synced:        mediaType == "text/lrc" && doc.Synced,
			albumMatch:    album != "" && strings.EqualFold(strings.TrimSpace(rec.AlbumName), album),
			hasDuration:   hasDuration,
			durationDelta: delta,
		}
		if best == nil || betterLRCLIBCandidate(cand, *best) {
			copyCand := cand
			best = &copyCand
		}
	}
	if best == nil {
		return "", "", Document{}, false
	}
	return best.raw, best.mediaType, best.doc, true
}

func betterLRCLIBCandidate(a, b lrclibCandidate) bool {
	if a.synced != b.synced {
		return a.synced
	}
	if a.albumMatch != b.albumMatch {
		return a.albumMatch
	}
	if a.hasDuration != b.hasDuration {
		return a.hasDuration
	}
	if a.hasDuration && a.durationDelta != b.durationDelta {
		return a.durationDelta < b.durationDelta
	}
	return false
}

func (c *LRCLIBClient) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func negativeCacheKey(track, artist, album string, durationSeconds int) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%d",
		strings.ToLower(track),
		strings.ToLower(artist),
		strings.ToLower(album),
		durationSeconds,
	)
}

func (c *LRCLIBClient) isNegativeCached(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.negExpires) == 0 {
		return false
	}
	exp, ok := c.negExpires[key]
	if !ok {
		return false
	}
	if c.now().Before(exp) {
		return true
	}
	delete(c.negExpires, key)
	return false
}

func (c *LRCLIBClient) recordNegativeMiss(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.negExpires == nil {
		c.negExpires = make(map[string]time.Time)
	}
	now := c.now()
	if _, exists := c.negExpires[key]; exists {
		c.negExpires[key] = now.Add(lrclibNegativeTTL)
		return
	}
	for len(c.negOrder) > 0 {
		head := c.negOrder[0]
		exp, ok := c.negExpires[head]
		if ok && now.Before(exp) {
			break
		}
		c.negOrder = c.negOrder[1:]
		if ok {
			delete(c.negExpires, head)
		}
	}
	for len(c.negExpires) >= lrclibNegativeCap && len(c.negOrder) > 0 {
		oldest := c.negOrder[0]
		c.negOrder = c.negOrder[1:]
		delete(c.negExpires, oldest)
	}
	c.negExpires[key] = now.Add(lrclibNegativeTTL)
	c.negOrder = append(c.negOrder, key)
}
