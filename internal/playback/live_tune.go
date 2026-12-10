package playback

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/livetune"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

// Live tune refusal reasons (ADR-0244 D4). They ride the free-text reason of
// an unavailable verdict, never the origin.
const (
	// ReasonLiveTuneLimit reports that the Live Source's provider is already
	// running its maximum number of concurrent tunes.
	ReasonLiveTuneLimit = "live-tune-limit"
	// ReasonLiveSourceUnavailable reports that a Live Source could not be
	// tuned: it is gone, hidden from the caller, or its origin failed.
	ReasonLiveSourceUnavailable = "live-source-unavailable"
	// ReasonLiveCapacity reports that a new live session would exceed the
	// server's transcode cap, which live shares with playback transcodes.
	ReasonLiveCapacity = "transcode-capacity-reached"
)

// liveGrantTTL bounds a live playlist token. Live has no duration, so the
// token lives as long as a long viewing session; a client re-asks playbackInfo
// after it lapses.
const liveGrantTTL = 6 * time.Hour

// LiveTuner starts or joins a shared live session. *livetune.Manager
// satisfies it.
type LiveTuner interface {
	Tune(ctx context.Context, req livetune.Tune) (livetune.Ticket, error)
}

// SetLiveTuner wires the live session manager so a Live Source Media plays as
// a server-proxied live HLS stream. Optional; nil leaves live Media
// unavailable.
func (s *Service) SetLiveTuner(tuner LiveTuner) {
	s.liveTuner = tuner
}

// liveRendition picks the live encode for a client: remux only when the
// source's video codec is known to be H.264 and the client plays it,
// otherwise the H.264 transcode every HLS client takes.
func liveRendition(media store.Media, profile CapabilityProfile) livetune.Rendition {
	if strings.EqualFold(media.Codec, composedCodec) && profileTakesComposedVideo(profile) {
		return livetune.RenditionRemux
	}
	return livetune.RenditionH264
}

// liveDecision tunes a file-less Live Source Media. ok is false when media is
// not live, so the caller keeps its own verdicts.
func (s *Service) liveDecision(ctx context.Context, scope auth.Scope, media store.Media, suffix string, timeline Timeline, profile CapabilityProfile, priority Priority, ov quirkOverlay) (dec decision, ok bool, err error) {
	if s.liveTuner == nil {
		return decision{}, false, nil
	}
	live, err := s.store.MediaIsLive(ctx, media.ID)
	if err != nil || !live {
		return decision{}, false, err
	}
	unavailable := func(reason string) (decision, bool, error) {
		return decision{media: media, verdict: DecisionUnavailable, reason: reason, streams: []StreamChoice{}, timeline: timeline}, true, nil
	}
	tuning, err := s.store.LiveSourceTuning(ctx, scope.PlaybackFilter(), media.ID)
	if errors.Is(err, store.ErrLiveSourceNotFound) {
		return unavailable(ReasonLiveSourceUnavailable)
	}
	if err != nil {
		return decision{}, false, err
	}
	// Refuse attached-node authority before a tune opens an origin: token
	// issuance would refuse too, but only after the side effect.
	if err := s.tokens.GuardIssueAuthority(); err != nil {
		return decision{}, true, err
	}
	rendition := liveRendition(media, profile)
	if _, err := s.liveTuner.Tune(ctx, livetune.Tune{Tuning: tuning, Rendition: rendition, Viewer: string(scope.SessionID)}); err != nil {
		if errors.Is(err, livetune.ErrTuneLimit) {
			return unavailable(ReasonLiveTuneLimit)
		}
		if errors.Is(err, livetune.ErrCapacity) {
			return unavailable(ReasonLiveCapacity)
		}
		return unavailable(ReasonLiveSourceUnavailable)
	}
	restricted, err := s.decisionRestricted(ctx, media.LibraryID)
	if err != nil {
		return decision{}, false, err
	}
	expiresAt := s.now().Add(liveGrantTTL).UTC()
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
		Target:                  streamtoken.TargetMediaLive,
		LiveRendition:           string(rendition),
	})
	if err != nil {
		return decision{}, false, err
	}
	verdict := DecisionTranscode
	if rendition == livetune.RenditionRemux {
		verdict = DecisionDirectStream
	}
	return decision{
		media:   media,
		verdict: verdict,
		streams: []StreamChoice{{
			ID:        "live-" + suffix,
			Kind:      "hls",
			URL:       livetune.PlaylistPath(token, rendition),
			Token:     token,
			ExpiresAt: expiresAt.Format(time.RFC3339),
		}},
		timeline: timeline,
	}, true, nil
}
