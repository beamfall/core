package app

import (
	"context"
	"errors"
	"net/http"

	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/proxytee"
	"github.com/beamfall/core/internal/store"
)

var errLiveStreamUnavailable = errors.New("live stream unavailable")

// liveStreamRegistrar is the host-owned bridge from a normalized Live Source
// to the authenticated media proxy. Provider/plugin identity, the opaque
// locator and the resolved origin all stop inside this adapter.
type liveStreamRegistrar struct {
	providers liveGuideProviders
	tee       *proxytee.Service
}

func (r liveStreamRegistrar) RegisterLiveStream(ctx context.Context, req playback.LiveStreamRequest) (playback.LiveStreamRegistration, error) {
	// This is the authorization point for the internal locator. It applies the
	// playback gate even when browse intentionally left a managed item visible
	// but locked. Do not inspect or retire an existing registration before this
	// succeeds: a hidden caller must not invalidate another profile's stream.
	locator, err := r.providers.st.LiveSourceLocator(ctx, req.Filter, req.MediaID)
	if err != nil {
		return playback.LiveStreamRegistration{}, err
	}
	lease := r.tee.LiveRegistrationLease(req.MediaID, req.LibraryID)
	retire := func(err error) (playback.LiveStreamRegistration, error) {
		r.tee.RetireLive(lease)
		return playback.LiveStreamRegistration{}, err
	}
	sources, err := r.providers.st.LiveSources(ctx, req.Filter, req.LibraryID)
	if err != nil {
		return retire(errLiveStreamUnavailable)
	}
	maxTunes := -1
	for _, source := range sources {
		if source.MediaID == req.MediaID {
			maxTunes = source.MaxTunes
			break
		}
	}
	if maxTunes < 0 {
		return retire(store.ErrLiveSourceNotFound)
	}

	pluginID, err := r.providers.st.LibraryPluginID(ctx, req.LibraryID)
	if err != nil {
		return retire(errLiveStreamUnavailable)
	}
	factory, ok := r.providers.factory(pluginID)
	if !ok {
		return retire(errLiveStreamUnavailable)
	}
	provider, err := factory(req.LibraryID)
	if err != nil || provider == nil {
		return retire(errLiveStreamUnavailable)
	}
	origin, err := provider.Resolve(ctx, locator)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return playback.LiveStreamRegistration{}, ctxErr
		}
		return retire(errLiveStreamUnavailable)
	}
	if err := origin.Validate(); err != nil {
		return retire(errLiveStreamUnavailable)
	}
	headers := make(http.Header, len(origin.Headers))
	for _, header := range origin.Headers {
		headers.Add(header.Name, header.Value)
	}
	registered, registeredLease, err := r.tee.RegisterLive(ctx, proxytee.LiveRegistration{
		LibraryID:     req.LibraryID,
		MediaID:       req.MediaID,
		OriginURL:     origin.URL,
		OriginHeaders: headers,
		MaxStreams:    maxTunes,
		ExpiresAt:     req.ExpiresAt,
	})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return retire(ctxErr)
		}
		return retire(errLiveStreamUnavailable)
	}
	return playback.LiveStreamRegistration{
		MediaID: registered,
		Retire:  func() { r.tee.RetireLive(registeredLease) },
	}, nil
}
