package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/beamfall/core/internal/store"
)

// GuestHeader carries a guest-link credential (CORE-5112). Only the guest
// routes read it; no other route accepts the credential in any header.
const GuestHeader = "X-Beamfall-Guest"

// GuestLinkHeader repeats the address secret of the link a guest page was
// opened with, so the relay can tell its calls from a stranger's before the
// password is accepted. It authorizes nothing.
const GuestLinkHeader = "X-Beamfall-Guest-Link"

var errGuestCredential = errors.New("a guest link credential is only valid on the guest routes")

// isGuestCredential reports whether a presented value is a guest credential or
// a guest session id. Neither may ever act as another kind of credential.
func isGuestCredential(value string) bool {
	return strings.HasPrefix(value, store.GuestCredentialPrefix) || strings.HasPrefix(value, store.GuestSessionIDPrefix)
}

// GuestFromRequest resolves the guest credential of a guest-route request.
func (s *Service) GuestFromRequest(ctx context.Context, r *http.Request) (store.GuestSession, error) {
	secret := strings.TrimSpace(r.Header.Get(GuestHeader))
	if !strings.HasPrefix(secret, store.GuestCredentialPrefix) || len(secret) > 128 {
		return store.GuestSession{}, store.ErrGuestSessionEnded
	}
	return s.store.GuestSessionBySecret(ctx, store.GuestSecretHash(secret), s.now())
}

// GuestScope is the scope a guest plays under: the shared item's Library,
// never Revealed, never admin. The Device and Profile ids are placeholders
// that match no row, so per-Profile reads find nothing.
func GuestScope(session store.GuestSession) Scope {
	return Scope{
		GuestLinkID: session.Link.ID,
		SessionID:   session.ID,
		DeviceID:    store.DeviceID(session.ID),
		ProfileID:   store.ProfileID(session.ID),
		LibraryIDs:  []store.LibraryID{session.Link.LibraryID},
		ExpiresAt:   session.Link.ExpiresAt.Add(store.GuestLinkFinishWindow),
	}
}

// MediaByteScope resolves the session a verified Stream Token names. It is the
// only path that turns a guest session id into a Scope, and only for the one
// Media that guest is playing, so it belongs to the media byte routes alone.
func (s *Service) MediaByteScope(ctx context.Context, sessionID store.SessionID, mediaID store.MediaID) (Scope, error) {
	if !strings.HasPrefix(string(sessionID), store.GuestSessionIDPrefix) {
		return s.Scope(ctx, sessionID)
	}
	session, err := s.store.TouchGuestPlace(ctx, sessionID, mediaID, s.now())
	if err != nil {
		return Scope{}, err
	}
	return GuestScope(session), nil
}
