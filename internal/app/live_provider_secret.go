package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

const maxLiveSourceConfigBytes = 64 << 10

var (
	errLiveSourceConfigUnavailable = errors.New("live source configuration unavailable")
	errLiveSourceConfigInvalid     = errors.New("live source configuration invalid")
)

// liveSourceSecretRef is a fixed, domain-separated secret-store address.
// Hashing keeps arbitrary IDs out of filenames while binding one config to one
// plugin and Library. Twenty bytes makes collisions infeasible without long
// refs.
func liveSourceSecretRef(pluginID string, libraryID store.LibraryID) string {
	sum := sha256.Sum256([]byte("beamfall/live-source-config/v1\x00" + pluginID + "\x00" + string(libraryID)))
	return "live-source-" + hex.EncodeToString(sum[:20])
}

type boundedLiveSourceSecretSource interface {
	SecretLimited(ref string, maxBytes int64) (string, error)
}

// secretLiveSourceProviderFactories binds executable-owned builders to the
// platform secret store and safe document fetcher. Neither Core nor the
// catalog interprets or persists the plugin-domain configuration.
func secretLiveSourceProviderFactories(builders map[string]LiveSourceProviderBuilder, secrets boundedLiveSourceSecretSource, fetcher LiveSourceDocumentFetcher) map[string]LiveSourceProviderFactory {
	if len(builders) == 0 || secrets == nil || fetcher == nil {
		return nil
	}
	factories := make(map[string]LiveSourceProviderFactory, len(builders))
	for pluginID, builder := range builders {
		if pluginID == "" || builder == nil {
			continue
		}
		pluginID, builder := pluginID, builder
		factories[pluginID] = func(libraryID store.LibraryID) (provider plugin.LiveSourceProvider, err error) {
			if libraryID == "" {
				return nil, errLiveSourceConfigUnavailable
			}
			raw, err := secrets.SecretLimited(liveSourceSecretRef(pluginID, libraryID), maxLiveSourceConfigBytes)
			if err != nil || raw == "" {
				return nil, errLiveSourceConfigUnavailable
			}
			provider, err = builder([]byte(raw), fetcher)
			if err != nil || provider == nil {
				// Builder errors may originate in third-party parsers. Never allow
				// one to quote opaque secret bytes through job/API diagnostics.
				return nil, errLiveSourceConfigInvalid
			}
			return provider, nil
		}
	}
	return factories
}

func mergeLiveSourceProviderFactories(explicit, secret map[string]LiveSourceProviderFactory) (map[string]LiveSourceProviderFactory, error) {
	if len(explicit) == 0 && len(secret) == 0 {
		return nil, nil
	}
	merged := make(map[string]LiveSourceProviderFactory, len(explicit)+len(secret))
	for pluginID, factory := range explicit {
		if pluginID == "" || factory == nil {
			continue
		}
		merged[pluginID] = factory
	}
	for pluginID, factory := range secret {
		if _, exists := merged[pluginID]; exists {
			return nil, fmt.Errorf("live source provider %q has multiple factories", pluginID)
		}
		merged[pluginID] = factory
	}
	return merged, nil
}
