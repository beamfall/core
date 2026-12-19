//go:build beamfall_dev_live && !beamfall_appstore

package app

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/beamfall/core/internal/app/devlive"
	"github.com/beamfall/core/internal/liveguide"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/proxytee"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	sdk "github.com/beamfall/plugin-sdk"
)

// Existing dev deployments persist these identities and station keys.
const devLibrary = "library-live-tv-dev"
const devPlugin = "preview-live"

// DevelopmentBundles adds the private provider only to a full development server.
// A release-stamped binary refuses the fixtures even when built with the tag.
func DevelopmentBundles(bundles []plugin.Bundle, h *Hooks) []plugin.Bundle {
	if !devlive.Unstamped() {
		slog.Warn("Live TV Dev disabled: release-stamped build")
		return bundles
	}
	if h.LiveSourceProviders == nil {
		h.LiveSourceProviders = map[string]LiveSourceProviderFactory{}
	}
	h.LiveSourceProviders[devPlugin] = func(id store.LibraryID) (plugin.LiveSourceProvider, error) {
		if id != devLibrary {
			return nil, liveguide.ErrNoProvider
		}
		return devlive.Provider, nil
	}
	return append(bundles, plugin.Bundle{
		ID: devPlugin, Version: "1.0.0",
		SDKFloor: sdk.Version, SDKCeiling: sdk.Version,
		DisplayName: plugin.L("Live TV Dev"), MediaLabel: plugin.L("Entry"), MediaClasses: []string{"video"},
		Layouts:            []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		FeatureEligibility: []string{plugin.FeatureLiveSource},
	})
}

// RefreshDevelopmentLive retains the owner's grants and honors trash and purge.
func (a *App) RefreshDevelopmentLive(ctx context.Context) error {
	if a.store == nil || a.degraded != nil {
		return nil
	}
	if _, active := activeBundle(a.plugins, devPlugin); !active {
		return nil
	}
	st := a.store
	pid, err := st.LibraryPluginID(ctx, devLibrary)
	if err != nil {
		return err
	}
	if pid == "" {
		if os.Getenv("BEAMFALL_DEV_LIVE_SEED") != "1" {
			return nil
		}
		available, err := st.DevelopmentLibraryIDAvailable(ctx, devLibrary)
		if err != nil || !available {
			return err
		}
		const title = "Live TV Dev"
		_, err = st.CreateOwnerLibraryWithRoots(ctx, title, false, devPlugin, nil, "")
		if errors.Is(err, store.ErrNoOwnerProfile) {
			// Fresh catalogs grant existing libraries when the owner is bootstrapped.
			_, err = st.CreateUngrantedLibraryWithRoots(ctx, title, false, devPlugin, nil, "")
		}
		if err != nil {
			return err
		}
	} else if pid != devPlugin {
		return nil
	}
	visible, err := st.LibraryVisible(ctx, devLibrary, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil || !visible {
		return err
	}
	job, err := liveguide.NewJob(devLibrary, time.Now())
	if err != nil {
		return err
	}
	refresh := liveguide.Handler(a.store, func(context.Context, store.LibraryID) (liveguide.Provider, error) {
		return sdkLiveProvider{provider: devlive.Provider}, nil
	}, nil, time.Now, nil)
	_, err = refresh(ctx, job)
	return err
}

func developmentOrigin(ctx context.Context, raw string) (scrape.OriginResponse, bool, error) {
	return devlive.Open(ctx, raw)
}

func proxyOrigin(engine *scrape.Engine) proxytee.OriginOpener { return developmentProxy{engine} }

type developmentProxy struct{ *scrape.Engine }

func (p developmentProxy) OpenOriginRange(ctx context.Context, raw, r string) (scrape.OriginResponse, error) {
	if stream, ours, err := developmentOrigin(ctx, raw); ours {
		return stream, err
	}
	return p.Engine.OpenOriginRange(ctx, raw, r)
}
