package server

import (
	"net/http"

	"github.com/beamfall/core/internal/store"
)

const remoteArtworkPattern = "/api/remote-artwork/{key}"

// RemoteArtworkServer serves directory artwork the graph registered
// (remoteart.Proxy).
type RemoteArtworkServer interface {
	Serve(w http.ResponseWriter, r *http.Request, key, user string)
}

// SetRemoteArtwork wires the remote artwork proxy. The route is always
// mounted and answers 503 until this is set.
func (s *Server) SetRemoteArtwork(p RemoteArtworkServer) {
	s.remoteArtwork = p
}

// remoteArtworkRoute serves one registered remote image to a signed-in
// session. Developer keys, admin tokens and integration sessions have no use
// for directory artwork and are refused.
func (s *Server) remoteArtworkRoute(w http.ResponseWriter, r *http.Request) {
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil || scope.SessionID == "" || scope.APIKeyID != "" || scope.APITokenID != "" ||
		scope.SessionKind == store.SessionKindIntegration {
		w.Header().Set("Cache-Control", "no-store")
		writeScopeError(w, r, err, "invalid session")
		return
	}
	if s.remoteArtwork == nil {
		writeError(w, r, http.StatusServiceUnavailable, "remote artwork unavailable")
		return
	}
	user := string(scope.ProfileID)
	if user == "" {
		user = string(scope.SessionID)
	}
	s.remoteArtwork.Serve(w, r, r.PathValue("key"), user)
}
