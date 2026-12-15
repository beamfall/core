//go:build !beamfall_appstore

package requestbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultSeerrTimeout = 15 * time.Second
	maxSeerrBodyBytes   = 4 << 20
	tmdbPosterBaseURL   = "https://image.tmdb.org/t/p/w342"
)

// ErrBridgeUnavailable is returned when bridge configuration is missing or invalid.
var ErrBridgeUnavailable = errors.New("request bridge is not configured")

// StatusInfo describes the connected request service health.
type StatusInfo struct {
	Version string `json:"version"`
}

// SearchResult is one normalized movie/TV search result returned by the bridge.
type SearchResult struct {
	TMDBID      int    `json:"tmdbID"`
	MediaType   string `json:"mediaType"`
	Title       string `json:"title"`
	Year        int    `json:"year"`
	PosterURL   string `json:"posterURL"`
	Overview    string `json:"overview"`
	SeerrStatus string `json:"status,omitempty"`
}

// CreatedRequest records the remote request created via the bridge.
type CreatedRequest struct {
	ExternalRequestID string `json:"externalRequestID"`
	Status            string `json:"status"`
}

// SyncedRequest represents one remote request entry returned by SyncStatuses.
type SyncedRequest struct {
	ExternalRequestID string `json:"externalRequestID"`
	MediaType         string `json:"mediaType"`
	TMDBID            int    `json:"tmdbID"`
	Status            string `json:"status"`
}

// SeerrClient speaks HTTP to a Seerr / Overseerr / Jellyseerr instance.
type SeerrClient struct {
	HTTP *http.Client
}

// NewSeerrClient returns a SeerrClient with a bounded 15s HTTP timeout.
func NewSeerrClient() *SeerrClient {
	return &SeerrClient{
		HTTP: &http.Client{Timeout: defaultSeerrTimeout},
	}
}

func (c *SeerrClient) httpClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: defaultSeerrTimeout}
}

func validateBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: URL is required", ErrBridgeUnavailable)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid bridge URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Host == "" {
		return "", errors.New("bridge URL must use http or https with a host")
	}
	return strings.TrimRight(trimmed, "/"), nil
}

func (c *SeerrClient) doJSON(ctx context.Context, method, fullURL, apiKey string, reqBody any, out any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		payload, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("X-Api-Key", strings.TrimSpace(apiKey))
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSeerrBodyBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return fmt.Errorf("bridge status %d: %s", resp.StatusCode, msg)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode bridge response: %w", err)
		}
	}
	return nil
}

// TestConnection verifies connectivity and API-key acceptance against GET /api/v1/status.
func (c *SeerrClient) TestConnection(ctx context.Context, baseURL, apiKey string) (StatusInfo, error) {
	base, err := validateBaseURL(baseURL)
	if err != nil {
		return StatusInfo{}, err
	}
	var res struct {
		Version string `json:"version"`
	}
	if err := c.doJSON(ctx, http.MethodGet, base+"/api/v1/status", apiKey, nil, &res); err != nil {
		return StatusInfo{}, err
	}
	return StatusInfo{Version: res.Version}, nil
}

func parseYear(dateStr string) int {
	dateStr = strings.TrimSpace(dateStr)
	if len(dateStr) < 4 {
		return 0
	}
	y, err := strconv.Atoi(dateStr[:4])
	if err != nil || y < 1800 {
		return 0
	}
	return y
}

func buildPosterURL(posterPath string) string {
	p := strings.TrimSpace(posterPath)
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") {
		return p
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return tmdbPosterBaseURL + p
}

func mapSeerrMediaStatus(mediaStatus int) string {
	switch mediaStatus {
	case 2:
		return "pending"
	case 3:
		return "processing"
	case 4, 5:
		return "available"
	default:
		return ""
	}
}

func mapSeerrRequestAndMediaStatus(requestStatus, mediaStatus int) string {
	if requestStatus == 3 {
		return "declined"
	}
	if mediaStatus == 4 || mediaStatus == 5 {
		return "available"
	}
	if mediaStatus == 3 {
		return "processing"
	}
	if requestStatus == 2 {
		return "approved"
	}
	return "pending"
}

// Search queries GET /api/v1/search and normalizes movie/TV results.
func (c *SeerrClient) Search(ctx context.Context, baseURL, apiKey, query string, page int) ([]SearchResult, error) {
	base, err := validateBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return []SearchResult{}, nil
	}
	if page < 1 {
		page = 1
	}
	u := fmt.Sprintf("%s/api/v1/search?query=%s&page=%d", base, url.QueryEscape(q), page)
	var payload struct {
		Results []struct {
			ID           int    `json:"id"`
			MediaType    string `json:"mediaType"`
			Title        string `json:"title"`
			Name         string `json:"name"`
			ReleaseDate  string `json:"releaseDate"`
			FirstAirDate string `json:"firstAirDate"`
			PosterPath   string `json:"posterPath"`
			Overview     string `json:"overview"`
			MediaInfo    *struct {
				Status int `json:"status"`
			} `json:"mediaInfo"`
		} `json:"results"`
	}
	if err := c.doJSON(ctx, http.MethodGet, u, apiKey, nil, &payload); err != nil {
		return nil, err
	}
	out := make([]SearchResult, 0, len(payload.Results))
	for _, item := range payload.Results {
		mt := strings.ToLower(strings.TrimSpace(item.MediaType))
		if mt != "movie" && mt != "tv" {
			continue
		}
		title := strings.TrimSpace(item.Title)
		if title == "" {
			title = strings.TrimSpace(item.Name)
		}
		if title == "" || item.ID <= 0 {
			continue
		}
		year := parseYear(item.ReleaseDate)
		if year == 0 {
			year = parseYear(item.FirstAirDate)
		}
		status := ""
		if item.MediaInfo != nil {
			status = mapSeerrMediaStatus(item.MediaInfo.Status)
		}
		out = append(out, SearchResult{
			TMDBID:      item.ID,
			MediaType:   mt,
			Title:       title,
			Year:        year,
			PosterURL:   buildPosterURL(item.PosterPath),
			Overview:    strings.TrimSpace(item.Overview),
			SeerrStatus: status,
		})
	}
	return out, nil
}

// CreateRequest submits a request to POST /api/v1/request.
func (c *SeerrClient) CreateRequest(ctx context.Context, baseURL, apiKey, mediaType string, tmdbID int, seasons []int) (CreatedRequest, error) {
	base, err := validateBaseURL(baseURL)
	if err != nil {
		return CreatedRequest{}, err
	}
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	if mt != "movie" && mt != "tv" {
		return CreatedRequest{}, errors.New("mediaType must be movie or tv")
	}
	if tmdbID <= 0 {
		return CreatedRequest{}, errors.New("tmdbID must be positive")
	}
	body := map[string]any{
		"mediaType": mt,
		"mediaId":   tmdbID,
	}
	if mt == "tv" {
		if len(seasons) > 0 {
			body["seasons"] = seasons
		} else {
			body["seasons"] = "all"
		}
	}
	var res struct {
		ID     int `json:"id"`
		Status int `json:"status"`
		Media  *struct {
			Status int `json:"status"`
		} `json:"media"`
	}
	if err := c.doJSON(ctx, http.MethodPost, base+"/api/v1/request", apiKey, body, &res); err != nil {
		return CreatedRequest{}, err
	}
	mediaStatus := 0
	if res.Media != nil {
		mediaStatus = res.Media.Status
	}
	return CreatedRequest{
		ExternalRequestID: strconv.Itoa(res.ID),
		Status:            mapSeerrRequestAndMediaStatus(res.Status, mediaStatus),
	}, nil
}

// SyncStatuses fetches recent requests via GET /api/v1/request?take=100.
func (c *SeerrClient) SyncStatuses(ctx context.Context, baseURL, apiKey string) ([]SyncedRequest, error) {
	base, err := validateBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Results []struct {
			ID     int    `json:"id"`
			Status int    `json:"status"`
			Type   string `json:"type"`
			Media  *struct {
				TMDBID    int    `json:"tmdbId"`
				MediaType string `json:"mediaType"`
				Status    int    `json:"status"`
			} `json:"media"`
		} `json:"results"`
	}
	if err := c.doJSON(ctx, http.MethodGet, base+"/api/v1/request?take=100", apiKey, nil, &payload); err != nil {
		return nil, err
	}
	out := make([]SyncedRequest, 0, len(payload.Results))
	for _, item := range payload.Results {
		mediaType := strings.ToLower(strings.TrimSpace(item.Type))
		tmdbID := 0
		mediaStatus := 0
		if item.Media != nil {
			if item.Media.MediaType != "" {
				mediaType = strings.ToLower(strings.TrimSpace(item.Media.MediaType))
			}
			tmdbID = item.Media.TMDBID
			mediaStatus = item.Media.Status
		}
		out = append(out, SyncedRequest{
			ExternalRequestID: strconv.Itoa(item.ID),
			MediaType:         mediaType,
			TMDBID:            tmdbID,
			Status:            mapSeerrRequestAndMediaStatus(item.Status, mediaStatus),
		})
	}
	return out, nil
}
