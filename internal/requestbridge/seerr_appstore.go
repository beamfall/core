//go:build beamfall_appstore

package requestbridge

import (
	"context"
	"errors"
)

// ErrBridgeUnavailable is returned in App Store builds where external request
// bridges are compiled out (ADR-0050 / ADR-0256).
var ErrBridgeUnavailable = errors.New("request bridge is disabled in App Store builds")

type StatusInfo struct {
	Version string `json:"version"`
}

type SearchResult struct {
	TMDBID      int    `json:"tmdbID"`
	MediaType   string `json:"mediaType"`
	Title       string `json:"title"`
	Year        int    `json:"year"`
	PosterURL   string `json:"posterURL"`
	Overview    string `json:"overview"`
	SeerrStatus string `json:"status,omitempty"`
}

type CreatedRequest struct {
	ExternalRequestID string `json:"externalRequestID"`
	Status            string `json:"status"`
}

type SyncedRequest struct {
	ExternalRequestID string `json:"externalRequestID"`
	MediaType         string `json:"mediaType"`
	TMDBID            int    `json:"tmdbID"`
	Status            string `json:"status"`
}

type SeerrClient struct{}

func NewSeerrClient() *SeerrClient { return &SeerrClient{} }

func (c *SeerrClient) TestConnection(context.Context, string, string) (StatusInfo, error) {
	return StatusInfo{}, ErrBridgeUnavailable
}

func (c *SeerrClient) Search(context.Context, string, string, string, int) ([]SearchResult, error) {
	return nil, ErrBridgeUnavailable
}

func (c *SeerrClient) CreateRequest(context.Context, string, string, string, int, []int) (CreatedRequest, error) {
	return CreatedRequest{}, ErrBridgeUnavailable
}

func (c *SeerrClient) SyncStatuses(context.Context, string, string) ([]SyncedRequest, error) {
	return nil, ErrBridgeUnavailable
}
