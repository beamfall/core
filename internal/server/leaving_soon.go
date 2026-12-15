package server

import (
	"context"
	"net/http"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/reveal"
	"github.com/beamfall/core/internal/store"
)

const leavingSoonDeadlinesPattern = "/api/leaving-soon/deadlines"

type leavingSoonStore interface {
	LeavingSoonDeadlines(ctx context.Context, filter store.LibraryFilter) (bool, map[store.MediaID]time.Time, error)
}

func (s *Server) registerLeavingSoonRoutes() {
	s.handle(http.MethodGet, leavingSoonDeadlinesPattern, reveal.ContentJSON, s.getLeavingSoonDeadlines)
}

type leavingSoonDeadlinesResponse struct {
	Enabled   bool              `json:"enabled"`
	Deadlines map[string]string `json:"deadlines"`
}

func (s *Server) requireLeavingSoonViewer(w http.ResponseWriter, r *http.Request) (leavingSoonStore, auth.Scope, bool) {
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return nil, auth.Scope{}, false
	}
	if scope.SessionID == "" ||
		scope.APITokenID != "" ||
		scope.APIKeyID != "" ||
		scope.IntegrationKeyID != "" ||
		scope.SessionKind == store.SessionKindIntegration ||
		scope.ProfileID == "" {
		writeError(w, r, http.StatusForbidden, "profile session required")
		return nil, auth.Scope{}, false
	}
	if s.leavingSoon == nil {
		writeError(w, r, http.StatusServiceUnavailable, "leaving soon unavailable")
		return nil, auth.Scope{}, false
	}
	return s.leavingSoon, scope, true
}

func (s *Server) getLeavingSoonDeadlines(w http.ResponseWriter, r *http.Request) {
	lsStore, scope, ok := s.requireLeavingSoonViewer(w, r)
	if !ok {
		return
	}
	enabled, deadlines, err := lsStore.LeavingSoonDeadlines(r.Context(), scope.LibraryFilter())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read leaving soon deadlines", err)
		return
	}
	out := make(map[string]string, len(deadlines))
	for id, deadline := range deadlines {
		out[string(id)] = deadline.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, leavingSoonDeadlinesResponse{
		Enabled:   enabled,
		Deadlines: out,
	})
}
