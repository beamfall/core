package app

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/beamfall/core/internal/liveguide"
	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/plugin"
	schedulepkg "github.com/beamfall/core/internal/schedule"
	"github.com/beamfall/core/internal/store"
)

// liveGuideProviders resolves a live Library's guide provider from the
// LiveSourceProviders hooks, gated on the plugin being active and declaring
// the live-source feature (ADR-0244 D2).
type liveGuideProviders struct {
	st        *store.Store
	registry  *plugin.Registry
	factories map[string]LiveSourceProviderFactory
}

// factory returns the provider factory serving a Library bound to pluginID.
func (p liveGuideProviders) factory(pluginID string) (LiveSourceProviderFactory, bool) {
	factory := p.factories[pluginID]
	if factory == nil {
		return nil, false
	}
	bundle, ok := activeBundle(p.registry, pluginID)
	if !ok || !slices.Contains(bundle.FeatureEligibility, plugin.FeatureLiveSource) {
		return nil, false
	}
	return factory, true
}

// ServesLiveLibrary reports whether the live tune path has a provider for a
// Library: it is bound to an active plugin that declares the live-source
// feature and has a composed provider factory. It backs the visible live
// Library projection (CORE-4128) and never reveals which plugin serves it.
func (p liveGuideProviders) ServesLiveLibrary(ctx context.Context, libraryID store.LibraryID) (bool, error) {
	pluginID, err := p.st.LibraryPluginID(ctx, libraryID)
	if err != nil || pluginID == "" {
		return false, err
	}
	_, ok := p.factory(pluginID)
	return ok, nil
}

func (p liveGuideProviders) resolve(ctx context.Context, libraryID store.LibraryID) (liveguide.Provider, error) {
	provider, err := p.provider(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	return sdkLiveProvider{provider: provider}, nil
}

// provider returns the SDK provider serving a live Library, or
// liveguide.ErrNoProvider when no active live-source plugin serves it.
func (p liveGuideProviders) provider(ctx context.Context, libraryID store.LibraryID) (plugin.LiveSourceProvider, error) {
	pluginID, err := p.st.LibraryPluginID(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	factory, ok := p.factory(pluginID)
	if !ok {
		return nil, liveguide.ErrNoProvider
	}
	provider, err := factory(libraryID)
	if err != nil {
		return nil, err
	}
	if provider == nil {
		return nil, liveguide.ErrNoProvider
	}
	return provider, nil
}

// scheduleSpec is the declared guide refresh schedule: every
// liveguide.DefaultInterval, one refresh job per Library with a provider.
func (p liveGuideProviders) scheduleSpec() schedulepkg.Spec {
	return schedulepkg.Spec{
		ID:             string(liveguide.JobKind),
		JobKind:        liveguide.JobKind,
		DefaultTrigger: schedulepkg.Every(int(liveguide.DefaultInterval/time.Hour), schedulepkg.Hours),
		BuildJobs: func(ctx context.Context, now time.Time) ([]store.Job, error) {
			libraries, err := p.st.Libraries(ctx, store.LibraryFilter{Revealed: true, AllLibraries: true})
			if err != nil {
				return nil, err
			}
			var out []store.Job
			for _, library := range libraries {
				if library.PluginID == nil {
					continue
				}
				if _, ok := p.factory(*library.PluginID); !ok {
					continue
				}
				job, err := liveguide.NewJob(library.ID, now)
				if err != nil {
					return nil, err
				}
				out = append(out, job)
			}
			return out, nil
		},
	}
}

// sdkLiveProvider adapts the SDK provider to liveguide.Provider. The SDK
// guide types mirror livesource field for field.
type sdkLiveProvider struct {
	provider plugin.LiveSourceProvider
}

func (a sdkLiveProvider) Lineup(ctx context.Context) ([]livesource.Source, error) {
	sources, err := a.provider.Lineup(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]livesource.Source, len(sources))
	for i, src := range sources {
		out[i] = livesource.Source(src)
	}
	return out, nil
}

func (a sdkLiveProvider) Schedule(ctx context.Context, window livesource.Window) ([]livesource.Slot, error) {
	slots, err := a.provider.Schedule(ctx, plugin.ScheduleWindow(window))
	if err != nil {
		return nil, err
	}
	out := make([]livesource.Slot, len(slots))
	for i, slot := range slots {
		out[i] = livesource.Slot(slot)
	}
	return out, nil
}

// enqueue queues an immediate guide refresh for a Library a hook serves, so a
// new or restored live Library has a guide before the next scheduled run.
func (p liveGuideProviders) enqueue(ctx context.Context, wake *jobWake, logger *slog.Logger, libraryID store.LibraryID) {
	if len(p.factories) == 0 || p.st == nil {
		return
	}
	pluginID, err := p.st.LibraryPluginID(ctx, libraryID)
	if err == nil {
		if _, ok := p.factory(pluginID); !ok {
			return
		}
		var job store.Job
		if job, err = liveguide.NewJob(libraryID, time.Now().UTC()); err == nil {
			_, err = enqueueAndWake(ctx, p.st, wake, job)
		}
	}
	if err != nil {
		logger.Warn("live guide refresh enqueue failed", "library", string(libraryID), "error", err)
	}
}
