package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/url"
	"strings"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/store"
)

type liveSourceSecretStore interface {
	SetSecret(ref, value string) error
	SecretLimited(ref string, maxBytes int64) (string, error)
}

// liveSourceConfigStore writes owner-entered live-source settings to the
// platform secret store under liveSourceSecretRef, the address the
// executable's provider builder reads. Values never reach logs or errors.
type liveSourceConfigStore struct {
	secrets liveSourceSecretStore
	guide   liveGuideProviders
	wake    *jobWake
	logger  *slog.Logger
}

// liveSourceSecretDocument mirrors the executable's decoder; the decoder
// rejects unknown fields, so keys here must stay in step with it.
type liveSourceSecretDocument struct {
	PlaylistURL     string            `json:"playlistURL"`
	PlaylistHeaders map[string]string `json:"playlistHeaders,omitempty"`
	GuideURL        string            `json:"guideURL,omitempty"`
	GuideHeaders    map[string]string `json:"guideHeaders,omitempty"`
	Groups          []string          `json:"groups,omitempty"`
}

func (s liveSourceConfigStore) SetLiveSourceConfig(ctx context.Context, pluginID string, libraryID store.LibraryID, config graph.LiveSourceConfig) error {
	if s.secrets == nil {
		return errLiveSourceConfigUnavailable
	}
	doc := liveSourceSecretDocument{PlaylistURL: config.PlaylistURL, GuideURL: config.GuideURL, Groups: config.Groups}
	if len(config.Headers) > 0 {
		doc.PlaylistHeaders = make(map[string]string, len(config.Headers))
		for _, header := range config.Headers {
			doc.PlaylistHeaders[header.Name] = header.Value
		}
		// Headers usually carry provider credentials: send them to the
		// guide only when it is served from the playlist's own origin.
		if config.GuideURL != "" && sameOrigin(config.PlaylistURL, config.GuideURL) {
			doc.GuideHeaders = doc.PlaylistHeaders
		}
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return errLiveSourceConfigInvalid
	}
	if len(data) > maxLiveSourceConfigBytes {
		return errLiveSourceConfigInvalid
	}
	if err := s.secrets.SetSecret(liveSourceSecretRef(pluginID, libraryID), string(data)); err != nil {
		if s.logger != nil {
			s.logger.Warn("live source configuration write failed", "library", string(libraryID))
		}
		return errLiveSourceConfigUnavailable
	}
	if s.logger != nil {
		s.guide.enqueue(ctx, s.wake, s.logger, libraryID)
	}
	return nil
}

func (s liveSourceConfigStore) LiveSourceConfigured(_ context.Context, pluginID string, libraryID store.LibraryID) (bool, error) {
	if s.secrets == nil {
		return false, errLiveSourceConfigUnavailable
	}
	value, err := s.secrets.SecretLimited(liveSourceSecretRef(pluginID, libraryID), maxLiveSourceConfigBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, errLiveSourceConfigUnavailable
	}
	return strings.TrimSpace(value) != "", nil
}

func sameOrigin(a, b string) bool {
	left, err := url.Parse(a)
	if err != nil {
		return false
	}
	right, err := url.Parse(b)
	if err != nil {
		return false
	}
	return strings.EqualFold(left.Scheme, right.Scheme) && strings.EqualFold(left.Host, right.Host)
}
