package playback

import (
	"context"
	"log/slog"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

const clientIncidentMaxAge = 15 * time.Minute

func (o *observations) claimClientFailure(key observationKey, now time.Time) (string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	value, ok := o.m[key]
	if !ok || value.clientFailureReported || now.Before(value.at) || now.Sub(value.at) > clientIncidentMaxAge {
		return "", false
	}
	value.clientFailureReported = true
	o.m[key] = value
	return value.Method, true
}

// RecordClientFailure correlates a validated client classification with the
// latest server decision for this enrolled session and item. It logs once per
// decision and carries neither identifier into the diagnostics stream.
func (s *Service) RecordClientFailure(ctx context.Context, scope auth.Scope, mediaID store.MediaID, domain string, code int) {
	if _, err := s.store.Media(ctx, mediaID, scope.PlaybackFilter()); err != nil {
		return
	}
	key := observationKey{session: scope.SessionID, media: mediaID}
	if method, ok := s.observed.claimClientFailure(key, s.now()); ok {
		slog.WarnContext(ctx, "playback incident", "artifact_stage", "player", "play_method", method, "error_domain", domain, "error_code", code)
	}
}
