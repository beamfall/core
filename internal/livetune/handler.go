package livetune

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

// RoutePrefix is the live stream route: RoutePrefix + "<token>/<rendition>/<file>".
const RoutePrefix = "/api/media/live/"

// PlaylistPath is the client-facing playlist URL for a minted token.
func PlaylistPath(token string, rendition Rendition) string {
	return RoutePrefix + token + "/" + string(rendition) + "/" + ffmpeg.LivePlaylistName
}

// TuningStore reads a Live Source's tuning facts under a caller's filter.
type TuningStore interface {
	LiveSourceTuning(ctx context.Context, filter store.LibraryFilter, mediaID store.MediaID) (store.LiveTuning, error)
}

// Handler serves live playlists and segments under TargetMediaLive Stream
// Tokens. Every request re-verifies the token against its auth session and
// re-reads the Live Source under that session's Profile filter, so a revoked
// session or a Profile that lost access stops at the next segment.
type Handler struct {
	manager *Manager
	store   TuningStore
	auth    *auth.Service
	tokens  *streamtoken.Service
}

// NewHandler builds the live route handler.
func NewHandler(manager *Manager, st TuningStore, authService *auth.Service, tokens *streamtoken.Service) *Handler {
	return &Handler{manager: manager, store: st, auth: authService, tokens: tokens}
}

// ServeHTTP serves RoutePrefix + "<token>/<rendition>/<file>".
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, RoutePrefix), "/")
	if len(parts) != 3 || parts[0] == "" || !strings.HasPrefix(r.URL.Path, RoutePrefix) {
		http.NotFound(w, r)
		return
	}
	token, rendition, name := parts[0], Rendition(parts[1]), parts[2]
	if !rendition.Valid() || !ValidFileName(name) {
		http.NotFound(w, r)
		return
	}
	authenticated, err := h.tokens.Authenticate(token, streamtoken.TargetMediaLive)
	if err != nil {
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	grant := authenticated.Grant()
	scope, err := h.auth.Scope(r.Context(), grant.SessionID)
	if err != nil {
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	grant, err = h.tokens.VerifyAuthenticated(r.Context(), authenticated, scope)
	if err != nil {
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	// The grant names the rendition playbackInfo tuned; a path naming another
	// would start an encode no decision admitted.
	if grant.LiveRendition() != string(rendition) {
		http.NotFound(w, r)
		return
	}
	tuning, err := h.store.LiveSourceTuning(r.Context(), scope.PlaybackFilter(), grant.MediaID)
	if err != nil {
		http.Error(w, "live source unavailable", http.StatusNotFound)
		return
	}
	key := Key{MediaID: grant.MediaID, Rendition: rendition}
	viewer := string(grant.SessionID)
	err = h.manager.Serve(w, r, key, viewer, name)
	if !errors.Is(err, ErrNoSession) {
		return
	}
	// The session ended (idle past the grace period, or the origin closed)
	// while the token is still valid: a playlist request tunes again, under
	// the same limit as a fresh tune. A segment of an ended session is gone.
	if name != ffmpeg.LivePlaylistName {
		http.NotFound(w, r)
		return
	}
	if _, err := h.manager.Tune(r.Context(), Tune{Tuning: tuning, Rendition: rendition, Viewer: viewer}); err != nil {
		WriteTuneError(w, err)
		return
	}
	if err := h.manager.Serve(w, r, key, viewer, name); err != nil {
		http.Error(w, "live source unavailable", http.StatusServiceUnavailable)
	}
}

// WriteTuneError writes a tune failure without its cause: the limit refusal
// as 429 with its typed message, anything else as a bare 503.
func WriteTuneError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrTuneLimit):
		w.Header().Set("Retry-After", "30")
		http.Error(w, "live tune limit reached", http.StatusTooManyRequests)
	case errors.Is(err, ErrCapacity):
		w.Header().Set("Retry-After", "30")
		http.Error(w, "server busy", http.StatusServiceUnavailable)
	case errors.Is(err, ErrUnknownLocator):
		http.Error(w, "live source unavailable", http.StatusNotFound)
	default:
		http.Error(w, "live source unavailable", http.StatusServiceUnavailable)
	}
}
