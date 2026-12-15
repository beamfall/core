package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/reveal"
	"github.com/beamfall/core/internal/store"
)

const (
	householdActivitySettingsPattern = "/api/household-activity/settings"
	householdActivityItemPattern     = "/api/household-activity/item"
	householdActivitySummaryPattern  = "/api/household-activity/summary"
)

type householdActivityStore interface {
	ShareWatchActivity(ctx context.Context, profileID store.ProfileID) (bool, error)
	SetShareWatchActivity(ctx context.Context, profileID store.ProfileID, enabled bool) error
	SharedWatchProfiles(ctx context.Context, excludeProfileID store.ProfileID) ([]store.Profile, error)
	HouseholdItemActivity(ctx context.Context, viewerProfileID store.ProfileID, filter store.LibraryFilter, mediaID store.MediaID, entityID store.EntityID) ([]store.HouseholdViewerActivity, error)
	HouseholdWatchedSummary(ctx context.Context, viewerProfileID store.ProfileID, filter store.LibraryFilter) (store.HouseholdWatchedSummary, error)
}

func (s *Server) registerHouseholdActivityRoutes() {
	s.handle(http.MethodGet, householdActivitySettingsPattern, reveal.ContentJSON, s.getHouseholdActivitySettings)
	s.handle(http.MethodPut, householdActivitySettingsPattern, reveal.ContentJSON, s.putHouseholdActivitySettings)
	s.handle(http.MethodGet, householdActivityItemPattern, reveal.ContentJSON, s.getHouseholdActivityItem)
	s.handle(http.MethodGet, householdActivitySummaryPattern, reveal.ContentJSON, s.getHouseholdActivitySummary)
}

func (s *Server) requireHouseholdActivityViewer(w http.ResponseWriter, r *http.Request) (householdActivityStore, auth.Scope, bool) {
	if r.Method != http.MethodGet && r.Header.Get(auth.CSRFHeader) == "" {
		writeError(w, r, http.StatusForbidden, "missing CSRF header")
		return nil, auth.Scope{}, false
	}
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
	if s.householdActivity == nil {
		writeError(w, r, http.StatusServiceUnavailable, "household activity unavailable")
		return nil, auth.Scope{}, false
	}
	return s.householdActivity, scope, true
}

type householdActivitySettingsResponse struct {
	ShareWatchActivity bool `json:"shareWatchActivity"`
	OptedInProfiles    int  `json:"optedInProfiles"`
}

func (s *Server) getHouseholdActivitySettings(w http.ResponseWriter, r *http.Request) {
	haStore, scope, ok := s.requireHouseholdActivityViewer(w, r)
	if !ok {
		return
	}
	enabled, err := haStore.ShareWatchActivity(r.Context(), scope.ProfileID)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read household activity settings", err)
		return
	}
	shared, err := haStore.SharedWatchProfiles(r.Context(), "")
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not count opted-in profiles", err)
		return
	}
	writeJSON(w, http.StatusOK, householdActivitySettingsResponse{
		ShareWatchActivity: enabled,
		OptedInProfiles:    len(shared),
	})
}

func (s *Server) putHouseholdActivitySettings(w http.ResponseWriter, r *http.Request) {
	defer func() { _ = r.Body.Close() }()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)

	haStore, scope, ok := s.requireHouseholdActivityViewer(w, r)
	if !ok {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	var req struct {
		ShareWatchActivity *bool `json:"shareWatchActivity"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if req.ShareWatchActivity == nil {
		writeError(w, r, http.StatusBadRequest, "shareWatchActivity is required")
		return
	}
	if err := haStore.SetShareWatchActivity(r.Context(), scope.ProfileID, *req.ShareWatchActivity); err != nil {
		var verr store.ValidationError
		if errors.As(err, &verr) {
			writeError(w, r, http.StatusBadRequest, string(verr))
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "could not update household activity settings", err)
		return
	}
	shared, err := haStore.SharedWatchProfiles(r.Context(), "")
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not count opted-in profiles", err)
		return
	}
	writeJSON(w, http.StatusOK, householdActivitySettingsResponse{
		ShareWatchActivity: *req.ShareWatchActivity,
		OptedInProfiles:    len(shared),
	})
}

type householdActivityItemResponse struct {
	Viewers []store.HouseholdViewerActivity `json:"viewers"`
}

func (s *Server) getHouseholdActivityItem(w http.ResponseWriter, r *http.Request) {
	haStore, scope, ok := s.requireHouseholdActivityViewer(w, r)
	if !ok {
		return
	}
	mediaID := store.MediaID(strings.TrimSpace(r.URL.Query().Get("mediaID")))
	entityID := store.EntityID(strings.TrimSpace(r.URL.Query().Get("entityID")))
	if (mediaID == "" && entityID == "") || (mediaID != "" && entityID != "") {
		writeError(w, r, http.StatusBadRequest, "exactly one of mediaID and entityID is required")
		return
	}
	viewers, err := haStore.HouseholdItemActivity(r.Context(), scope.ProfileID, scope.LibraryFilter(), mediaID, entityID)
	if err != nil {
		var verr store.ValidationError
		if errors.As(err, &verr) {
			writeError(w, r, http.StatusBadRequest, string(verr))
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read household item activity", err)
		return
	}
	if viewers == nil {
		viewers = []store.HouseholdViewerActivity{}
	}
	writeJSON(w, http.StatusOK, householdActivityItemResponse{Viewers: viewers})
}

func (s *Server) getHouseholdActivitySummary(w http.ResponseWriter, r *http.Request) {
	haStore, scope, ok := s.requireHouseholdActivityViewer(w, r)
	if !ok {
		return
	}
	summary, err := haStore.HouseholdWatchedSummary(r.Context(), scope.ProfileID, scope.LibraryFilter())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read household activity summary", err)
		return
	}
	if summary.ByMedia == nil {
		summary.ByMedia = map[store.MediaID][]store.HouseholdViewerActivity{}
	}
	if summary.ByEntity == nil {
		summary.ByEntity = map[store.EntityID][]store.HouseholdViewerActivity{}
	}
	writeJSON(w, http.StatusOK, summary)
}
