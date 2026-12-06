package playback

import (
	"context"
	"errors"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

// ReasonLiveStreamUnavailable is the sole wire reason for a Live Source whose
// server-side locator/provider/origin path could not produce a safe proxy. It
// deliberately does not identify which internal step failed.
const ReasonLiveStreamUnavailable = "live-stream-unavailable"

// LiveStreamRequest asks the composition root to resolve and register one
// already-authorized Live Source. Filter is the caller's playback filter, not
// its browse filter, so managed-profile locks fail before provider code runs.
type LiveStreamRequest struct {
	MediaID   store.MediaID
	LibraryID store.LibraryID
	Filter    store.LibraryFilter
	ExpiresAt time.Time
}

// LiveStreamRegistrar owns the provider boundary: it reads the stored opaque
// locator, resolves a validated origin, and registers that origin against the
// existing Media in the authenticated proxy. ErrLiveSourceNotFound means this
// file-less Media is not an authorized Live Source; every other failure is a
// recognized Live Source that is currently unavailable.
type LiveStreamRegistrar interface {
	RegisterLiveStream(context.Context, LiveStreamRequest) (LiveStreamRegistration, error)
}

// LiveStreamRegistration is the just-created ephemeral proxy entry. Retire is
// generation-bound and idempotent; playback invokes it if the decision/token
// fails to publish so a secret-bearing slot cannot outlive an absent token.
type LiveStreamRegistration struct {
	MediaID store.MediaID
	Retire  func()
}

// SetLiveStreams wires production Live Source tune resolution. Optional; nil
// leaves live Media unavailable and keeps live-read-v1 structurally inactive.
func (s *Service) SetLiveStreams(registrar LiveStreamRegistrar) {
	s.liveStreams = registrar
}

func (s *Service) liveStreamDecision(ctx context.Context, scope auth.Scope, media store.Media, suffix string, timeline Timeline, profile CapabilityProfile, priority Priority, ov quirkOverlay) (decision, bool, error) {
	if s.liveStreams == nil {
		return decision{}, false, nil
	}
	// Refuse attached-node authority before resolving a provider or retaining
	// any origin secret. Token issuance would refuse later too, but that is too
	// late for a side-effecting server-side tune.
	if err := s.tokens.GuardIssueAuthority(); err != nil {
		return decision{}, true, err
	}
	expiresAt := s.now().Add(time.Hour).UTC()
	registration, err := s.liveStreams.RegisterLiveStream(ctx, LiveStreamRequest{
		MediaID:   media.ID,
		LibraryID: media.LibraryID,
		Filter:    scope.PlaybackFilter(),
		ExpiresAt: expiresAt,
	})
	if errors.Is(err, store.ErrLiveSourceNotFound) {
		return decision{}, false, nil
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return decision{}, true, ctxErr
		}
		return unavailableLiveDecision(media, timeline), true, nil
	}
	if registration.MediaID != media.ID {
		if registration.Retire != nil {
			registration.Retire()
		}
		return unavailableLiveDecision(media, timeline), true, nil
	}
	batch, _ := ctx.Value(decisionGrantsKey{}).(*decisionGrants)
	if batch != nil && registration.Retire != nil {
		batch.abort = append(batch.abort, registration.Retire)
	}
	cleanupUnbatched := func() {
		if batch == nil && registration.Retire != nil {
			registration.Retire()
		}
	}
	restricted, err := s.decisionRestricted(ctx, media.LibraryID)
	if err != nil {
		cleanupUnbatched()
		return decision{}, true, err
	}
	receiverBound := isReceiverCapabilityProfile(profile)
	token, err := s.issueDecisionGrant(ctx, streamtoken.Grant{
		MediaID:                 media.ID,
		DeviceID:                scope.DeviceID,
		SessionID:               scope.SessionID,
		ProfileID:               scope.ProfileID,
		Restricted:              restricted,
		ProfileCapability:       CapabilityFingerprint(profile),
		ReceiverBound:           receiverBound,
		ReceiverProfileResolved: receiverBound && ov.matched,
		Foreground:              priority == PriorityForeground,
		ExpiresAt:               expiresAt,
		Target:                  streamtoken.TargetMediaProxy,
	})
	if err != nil {
		cleanupUnbatched()
		return decision{}, true, err
	}
	return decision{
		media:   media,
		verdict: DecisionDirectPlay,
		streams: []StreamChoice{{
			ID:        "direct-" + suffix,
			Kind:      string(DecisionDirectPlay),
			URL:       "/api/media/proxy/" + token,
			Token:     token,
			ExpiresAt: expiresAt.Format(time.RFC3339),
		}},
		timeline: timeline,
	}, true, nil
}

func unavailableLiveDecision(media store.Media, timeline Timeline) decision {
	return decision{
		media:    media,
		verdict:  DecisionUnavailable,
		reason:   ReasonLiveStreamUnavailable,
		streams:  []StreamChoice{},
		timeline: timeline,
	}
}
