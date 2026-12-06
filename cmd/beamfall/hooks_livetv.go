//go:build !beamfall_appstore

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/plugin"
	livetv "github.com/beamfall/plugin-livetv"
)

type liveTVSecretConfig struct {
	PlaylistURL     string            `json:"playlistURL"`
	PlaylistHeaders map[string]string `json:"playlistHeaders,omitempty"`
	GuideURL        string            `json:"guideURL,omitempty"`
	GuideHeaders    map[string]string `json:"guideHeaders,omitempty"`
	Groups          []string          `json:"groups,omitempty"`
	MaxTunes        int               `json:"maxTunes,omitempty"`
}

func addOptionalFirstPartyHooks(hooks *app.Hooks) {
	if hooks.LiveSourceProviderBuilders == nil {
		hooks.LiveSourceProviderBuilders = make(map[string]app.LiveSourceProviderBuilder)
	}
	hooks.LiveSourceProviderBuilders[string(livetv.ID)] = newLiveTVProvider
}

func newLiveTVProvider(raw []byte, fetcher app.LiveSourceDocumentFetcher) (plugin.LiveSourceProvider, error) {
	var secret liveTVSecretConfig
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&secret); err != nil {
		return nil, errors.New("invalid Live TV configuration")
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return nil, errors.New("invalid Live TV configuration")
	}
	return livetv.NewProvider(livetv.Config{
		PlaylistURL: secret.PlaylistURL, PlaylistHeaders: secret.PlaylistHeaders,
		GuideURL: secret.GuideURL, GuideHeaders: secret.GuideHeaders,
		Groups: secret.Groups, MaxTunes: secret.MaxTunes,
	}, fetcher)
}
