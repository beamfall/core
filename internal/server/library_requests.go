package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/requestbridge"
	"github.com/beamfall/core/internal/reveal"
	"github.com/beamfall/core/internal/store"
)

const (
	libraryRequestsStatusPattern       = "/api/library-requests/status"
	libraryRequestsListCreatePattern   = "/api/library-requests"
	libraryRequestsDeletePattern       = "/api/library-requests/{id}"
	libraryRequestsSearchPattern       = "/api/library-requests/search"
	consoleRequestBridgePattern        = "/api/console/request-bridge"
	consoleRequestBridgeTestPattern    = "/api/console/request-bridge/test"
	consoleRequestBridgeSyncPattern    = "/api/console/request-bridge/sync"
	consoleLibraryRequestStatusPattern = "/api/console/library-requests/{id}/status"
)

type libraryRequestStore interface {
	LibraryRequestConfig(ctx context.Context) (store.LibraryRequestConfig, error)
	SetLibraryRequestConfig(ctx context.Context, cfg store.LibraryRequestConfig) (store.LibraryRequestConfig, error)
	CreateLibraryRequest(ctx context.Context, in store.CreateLibraryRequestInput) (store.LibraryRequest, bool, error)
	ListLibraryRequests(ctx context.Context, profileID store.ProfileID) ([]store.LibraryRequest, error)
	GetLibraryRequest(ctx context.Context, id string) (store.LibraryRequest, error)
	UpdateLibraryRequestStatus(ctx context.Context, id, status, note string) (store.LibraryRequest, error)
	SetLibraryRequestExternal(ctx context.Context, id, externalRequestID, status string) (store.LibraryRequest, error)
	DeleteLibraryRequest(ctx context.Context, id string) error
	MatchLibraryCatalogItem(ctx context.Context, mediaType, externalID, title string, year int) (store.CatalogMatch, error)
}

func (s *Server) registerLibraryRequestRoutes() {
	s.handle(http.MethodGet, libraryRequestsStatusPattern, reveal.ContentJSON, s.getLibraryRequestsStatus)
	s.handle(http.MethodGet, libraryRequestsListCreatePattern, reveal.ContentJSON, s.listLibraryRequests)
	s.handle(http.MethodPost, libraryRequestsListCreatePattern, reveal.ContentJSON, s.createLibraryRequest)
	s.handle(http.MethodDelete, libraryRequestsDeletePattern, reveal.ContentJSON, s.deleteLibraryRequest)
	s.handle(http.MethodGet, libraryRequestsSearchPattern, reveal.ContentJSON, s.searchLibraryRequests)
	s.handle(http.MethodGet, consoleRequestBridgePattern, reveal.ContentJSON, s.getConsoleRequestBridge)
	s.handle(http.MethodPut, consoleRequestBridgePattern, reveal.ContentJSON, s.putConsoleRequestBridge)
	s.handle(http.MethodPost, consoleRequestBridgeTestPattern, reveal.ContentJSON, s.testConsoleRequestBridge)
	s.handle(http.MethodPost, consoleRequestBridgeSyncPattern, reveal.ContentJSON, s.syncConsoleRequestBridge)
	s.handle(http.MethodPost, consoleLibraryRequestStatusPattern, reveal.ContentJSON, s.updateConsoleLibraryRequestStatus)
}

func (s *Server) requireLibraryRequestViewer(w http.ResponseWriter, r *http.Request) (libraryRequestStore, auth.Scope, bool) {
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
	if s.libraryRequests == nil {
		writeError(w, r, http.StatusServiceUnavailable, "library requests unavailable")
		return nil, auth.Scope{}, false
	}
	return s.libraryRequests, scope, true
}

func (s *Server) requireConsoleRequestBridgeAdmin(w http.ResponseWriter, r *http.Request) (libraryRequestStore, bool) {
	if libraryRequestsBridgeAppStoreDisabled {
		writeError(w, r, http.StatusForbidden, "request bridge unavailable in App Store builds")
		return nil, false
	}
	if r.Method != http.MethodGet && r.Header.Get(auth.CSRFHeader) == "" {
		writeError(w, r, http.StatusForbidden, "missing CSRF header")
		return nil, false
	}
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return nil, false
	}
	if scope.SessionID == "" ||
		scope.APITokenID != "" ||
		scope.APIKeyID != "" ||
		scope.IntegrationKeyID != "" ||
		scope.SessionKind == store.SessionKindIntegration ||
		scope.DeviceRole != store.DeviceRoleManager ||
		!scope.Admin {
		writeError(w, r, http.StatusForbidden, "admin manager session required")
		return nil, false
	}
	if s.libraryRequests == nil {
		writeError(w, r, http.StatusServiceUnavailable, "request bridge unavailable")
		return nil, false
	}
	return s.libraryRequests, true
}

type libraryRequestsStatusResponse struct {
	Enabled         bool `json:"enabled"`
	SearchSupported bool `json:"searchSupported"`
}

func (s *Server) getLibraryRequestsStatus(w http.ResponseWriter, r *http.Request) {
	lrStore, _, ok := s.requireLibraryRequestViewer(w, r)
	if !ok {
		return
	}
	if libraryRequestsBridgeAppStoreDisabled {
		writeJSON(w, http.StatusOK, libraryRequestsStatusResponse{})
		return
	}
	cfg, err := lrStore.LibraryRequestConfig(r.Context())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read library request status", err)
		return
	}
	if !cfg.Enabled {
		writeJSON(w, http.StatusOK, libraryRequestsStatusResponse{})
		return
	}
	writeJSON(w, http.StatusOK, libraryRequestsStatusResponse{
		Enabled:         true,
		SearchSupported: cfg.Mode == store.RequestBridgeModeSeerr && strings.TrimSpace(cfg.SeerrURL) != "",
	})
}

func (s *Server) listLibraryRequests(w http.ResponseWriter, r *http.Request) {
	lrStore, scope, ok := s.requireLibraryRequestViewer(w, r)
	if !ok {
		return
	}
	if libraryRequestsBridgeAppStoreDisabled {
		writeError(w, r, http.StatusForbidden, "library requests are disabled")
		return
	}
	cfg, err := lrStore.LibraryRequestConfig(r.Context())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read library request config", err)
		return
	}
	if !cfg.Enabled {
		writeError(w, r, http.StatusForbidden, "library requests are disabled")
		return
	}
	var filterProfile store.ProfileID
	if r.URL.Query().Get("mine") == "1" || r.URL.Query().Get("mine") == "true" {
		filterProfile = scope.ProfileID
	}
	items, err := lrStore.ListLibraryRequests(r.Context(), filterProfile)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not list library requests", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"requests": items,
	})
}

func parseTMDBIDFromExternal(raw string) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(trimmed), "tmdb:") {
		trimmed = strings.TrimSpace(trimmed[5:])
	}
	id, err := strconv.Atoi(trimmed)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func (s *Server) createLibraryRequest(w http.ResponseWriter, r *http.Request) {
	defer func() { _ = r.Body.Close() }()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)

	lrStore, scope, ok := s.requireLibraryRequestViewer(w, r)
	if !ok {
		return
	}
	if libraryRequestsBridgeAppStoreDisabled {
		writeError(w, r, http.StatusForbidden, "library requests are disabled")
		return
	}
	cfg, err := lrStore.LibraryRequestConfig(r.Context())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read library request config", err)
		return
	}
	if !cfg.Enabled {
		writeError(w, r, http.StatusForbidden, "library requests are disabled")
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	var body struct {
		MediaType  string `json:"mediaType"`
		ExternalID string `json:"externalID"`
		TMDBID     int    `json:"tmdbID"`
		Title      string `json:"title"`
		Year       int    `json:"year"`
		PosterURL  string `json:"posterURL"`
		Overview   string `json:"overview"`
		Seasons    []int  `json:"seasons"`
		Note       string `json:"note"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	externalID := strings.TrimSpace(body.ExternalID)
	if externalID == "" && body.TMDBID > 0 {
		externalID = strconv.Itoa(body.TMDBID)
	}
	item, created, err := lrStore.CreateLibraryRequest(r.Context(), store.CreateLibraryRequestInput{
		ProfileID:  scope.ProfileID,
		MediaType:  body.MediaType,
		ExternalID: externalID,
		Title:      body.Title,
		Year:       body.Year,
		PosterURL:  body.PosterURL,
		Overview:   body.Overview,
		Seasons:    body.Seasons,
		Note:       body.Note,
	})
	if err != nil {
		var verr store.ValidationError
		if errors.As(err, &verr) {
			writeError(w, r, http.StatusBadRequest, string(verr))
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "could not create library request", err)
		return
	}
	if !created {
		writeJSON(w, http.StatusOK, map[string]any{
			"request": item,
			"created": false,
		})
		return
	}

	if cfg.Mode == store.RequestBridgeModeSeerr && strings.TrimSpace(cfg.SeerrURL) != "" {
		tmdbID := body.TMDBID
		if tmdbID <= 0 {
			if parsed, ok := parseTMDBIDFromExternal(item.ExternalID); ok {
				tmdbID = parsed
			}
		}
		if tmdbID > 0 && s.requestBridge != nil {
			remote, bridgeErr := s.requestBridge.CreateRequest(
				r.Context(),
				cfg.SeerrURL,
				cfg.SeerrAPIKey,
				item.MediaType,
				tmdbID,
				item.Seasons,
			)
			if bridgeErr != nil {
				_ = lrStore.DeleteLibraryRequest(r.Context(), item.ID)
				writeErrorCause(w, r, http.StatusBadGateway, "could not submit library request", bridgeErr)
				return
			}
			nextStatus := remote.Status
			if cfg.AutoApprove && (nextStatus == "" || nextStatus == store.LibraryRequestStatusPending) {
				nextStatus = store.LibraryRequestStatusApproved
			}
			updated, updateErr := lrStore.SetLibraryRequestExternal(r.Context(), item.ID, remote.ExternalRequestID, nextStatus)
			if updateErr == nil {
				item = updated
			}
		}
	} else if cfg.AutoApprove && item.Status == store.LibraryRequestStatusPending {
		if updated, updateErr := lrStore.UpdateLibraryRequestStatus(r.Context(), item.ID, store.LibraryRequestStatusApproved, ""); updateErr == nil {
			item = updated
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"request": item,
		"created": true,
	})
}

func (s *Server) deleteLibraryRequest(w http.ResponseWriter, r *http.Request) {
	lrStore, scope, ok := s.requireLibraryRequestViewer(w, r)
	if !ok {
		return
	}
	if libraryRequestsBridgeAppStoreDisabled {
		writeError(w, r, http.StatusForbidden, "library requests are disabled")
		return
	}
	cfg, err := lrStore.LibraryRequestConfig(r.Context())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read library request config", err)
		return
	}
	if !cfg.Enabled {
		writeError(w, r, http.StatusForbidden, "library requests are disabled")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	existing, err := lrStore.GetLibraryRequest(r.Context(), id)
	if errors.Is(err, store.ErrLibraryRequestNotFound) {
		writeError(w, r, http.StatusNotFound, "library request not found")
		return
	}
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not load library request", err)
		return
	}
	if existing.ProfileID != scope.ProfileID && !scope.Admin {
		writeError(w, r, http.StatusForbidden, "cannot cancel another profile's request")
		return
	}
	if !scope.Admin && existing.Status != store.LibraryRequestStatusPending {
		writeError(w, r, http.StatusConflict, "only pending requests can be cancelled")
		return
	}
	if err := lrStore.DeleteLibraryRequest(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrLibraryRequestNotFound) {
			writeError(w, r, http.StatusNotFound, "library request not found")
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "could not delete library request", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

type librarySearchResultPayload struct {
	TMDBID        int    `json:"tmdbID"`
	MediaType     string `json:"mediaType"`
	ExternalID    string `json:"externalID"`
	Title         string `json:"title"`
	Year          int    `json:"year"`
	PosterURL     string `json:"posterURL"`
	Overview      string `json:"overview"`
	InLibrary     bool   `json:"inLibrary"`
	LocalMediaID  string `json:"localMediaID,omitempty"`
	LocalEntityID string `json:"localEntityID,omitempty"`
	RequestID     string `json:"requestID,omitempty"`
	RequestStatus string `json:"requestStatus,omitempty"`
}

func (s *Server) searchLibraryRequests(w http.ResponseWriter, r *http.Request) {
	lrStore, _, ok := s.requireLibraryRequestViewer(w, r)
	if !ok {
		return
	}
	if libraryRequestsBridgeAppStoreDisabled {
		writeError(w, r, http.StatusForbidden, "library requests are disabled")
		return
	}
	cfg, err := lrStore.LibraryRequestConfig(r.Context())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read library request config", err)
		return
	}
	if !cfg.Enabled {
		writeError(w, r, http.StatusForbidden, "library requests are disabled")
		return
	}
	if cfg.Mode != store.RequestBridgeModeSeerr || strings.TrimSpace(cfg.SeerrURL) == "" || s.requestBridge == nil {
		writeError(w, r, http.StatusBadRequest, "library request search is unavailable in current mode")
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		writeJSON(w, http.StatusOK, map[string]any{"results": []librarySearchResultPayload{}})
		return
	}
	page := 1
	if rawPage := strings.TrimSpace(r.URL.Query().Get("page")); rawPage != "" {
		if parsed, convErr := strconv.Atoi(rawPage); convErr == nil && parsed > 0 {
			page = parsed
		}
	}

	results, err := s.requestBridge.Search(r.Context(), cfg.SeerrURL, cfg.SeerrAPIKey, query, page)
	if err != nil {
		writeErrorCause(w, r, http.StatusBadGateway, "library search unavailable", err)
		return
	}
	existing, err := lrStore.ListLibraryRequests(r.Context(), "")
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read library requests", err)
		return
	}
	byKey := make(map[string]store.LibraryRequest, len(existing))
	for _, reqItem := range existing {
		key := reqItem.MediaType + ":" + reqItem.ExternalID
		if prev, seen := byKey[key]; !seen || isActiveRequestStatus(reqItem.Status) && !isActiveRequestStatus(prev.Status) {
			byKey[key] = reqItem
		}
	}

	out := make([]librarySearchResultPayload, 0, len(results))
	for _, res := range results {
		extID := strconv.Itoa(res.TMDBID)
		match, matchErr := lrStore.MatchLibraryCatalogItem(r.Context(), res.MediaType, extID, res.Title, res.Year)
		payload := librarySearchResultPayload{
			TMDBID:     res.TMDBID,
			MediaType:  res.MediaType,
			ExternalID: extID,
			Title:      res.Title,
			Year:       res.Year,
			PosterURL:  res.PosterURL,
			Overview:   res.Overview,
		}
		if matchErr == nil {
			payload.InLibrary = match.InLibrary
			payload.LocalMediaID = match.LocalMediaID
			payload.LocalEntityID = match.LocalEntityID
		}
		if localReq, found := byKey[res.MediaType+":"+extID]; found {
			payload.RequestID = localReq.ID
			payload.RequestStatus = localReq.Status
		} else if res.SeerrStatus != "" {
			payload.RequestStatus = res.SeerrStatus
		}
		out = append(out, payload)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out})
}

func isActiveRequestStatus(status string) bool {
	return status == store.LibraryRequestStatusPending ||
		status == store.LibraryRequestStatusApproved ||
		status == store.LibraryRequestStatusProcessing
}

func maskAPIKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) <= 4 {
		return "••••"
	}
	return "••••" + trimmed[len(trimmed)-4:]
}

type consoleRequestBridgePayload struct {
	Enabled      bool   `json:"enabled"`
	Mode         string `json:"mode"`
	SeerrURL     string `json:"seerrURL"`
	HasAPIKey    bool   `json:"hasAPIKey"`
	MaskedAPIKey string `json:"maskedAPIKey,omitempty"`
	AutoApprove  bool   `json:"autoApprove"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
}

func toConsoleRequestBridgePayload(cfg store.LibraryRequestConfig) consoleRequestBridgePayload {
	out := consoleRequestBridgePayload{
		Enabled:      cfg.Enabled,
		Mode:         cfg.Mode,
		SeerrURL:     cfg.SeerrURL,
		HasAPIKey:    strings.TrimSpace(cfg.SeerrAPIKey) != "",
		MaskedAPIKey: maskAPIKey(cfg.SeerrAPIKey),
		AutoApprove:  cfg.AutoApprove,
	}
	if !cfg.UpdatedAt.IsZero() {
		out.UpdatedAt = cfg.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z")
	}
	return out
}

func (s *Server) getConsoleRequestBridge(w http.ResponseWriter, r *http.Request) {
	lrStore, ok := s.requireConsoleRequestBridgeAdmin(w, r)
	if !ok {
		return
	}
	cfg, err := lrStore.LibraryRequestConfig(r.Context())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read request bridge config", err)
		return
	}
	items, err := lrStore.ListLibraryRequests(r.Context(), "")
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not list library requests", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config":   toConsoleRequestBridgePayload(cfg),
		"requests": items,
	})
}

func (s *Server) putConsoleRequestBridge(w http.ResponseWriter, r *http.Request) {
	defer func() { _ = r.Body.Close() }()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)

	lrStore, ok := s.requireConsoleRequestBridgeAdmin(w, r)
	if !ok {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	var req struct {
		Enabled     bool   `json:"enabled"`
		Mode        string `json:"mode"`
		SeerrURL    string `json:"seerrURL"`
		SeerrAPIKey string `json:"seerrAPIKey"`
		ClearAPIKey bool   `json:"clearAPIKey"`
		AutoApprove bool   `json:"autoApprove"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}

	existing, err := lrStore.LibraryRequestConfig(r.Context())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read existing request bridge config", err)
		return
	}
	apiKey := strings.TrimSpace(req.SeerrAPIKey)
	if req.ClearAPIKey {
		apiKey = ""
	} else if apiKey == "" || (existing.SeerrAPIKey != "" && apiKey == maskAPIKey(existing.SeerrAPIKey)) {
		apiKey = existing.SeerrAPIKey
	}

	updated, err := lrStore.SetLibraryRequestConfig(r.Context(), store.LibraryRequestConfig{
		Enabled:     req.Enabled,
		Mode:        req.Mode,
		SeerrURL:    req.SeerrURL,
		SeerrAPIKey: apiKey,
		AutoApprove: req.AutoApprove,
	})
	if err != nil {
		var verr store.ValidationError
		if errors.As(err, &verr) {
			writeError(w, r, http.StatusBadRequest, string(verr))
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "could not save request bridge config", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config": toConsoleRequestBridgePayload(updated),
	})
}

func (s *Server) testConsoleRequestBridge(w http.ResponseWriter, r *http.Request) {
	defer func() { _ = r.Body.Close() }()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)

	lrStore, ok := s.requireConsoleRequestBridgeAdmin(w, r)
	if !ok {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	var body struct {
		SeerrURL    string `json:"seerrURL"`
		SeerrAPIKey string `json:"seerrAPIKey"`
	}
	if r.Body != nil && (r.ContentLength != 0 || len(r.TransferEncoding) > 0) {
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			writeDecodeError(w, r, err)
			return
		}
	}
	saved, err := lrStore.LibraryRequestConfig(r.Context())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read request bridge config", err)
		return
	}
	targetURL := strings.TrimSpace(body.SeerrURL)
	if targetURL == "" {
		targetURL = saved.SeerrURL
	}
	targetKey := strings.TrimSpace(body.SeerrAPIKey)
	if targetKey == "" || (saved.SeerrAPIKey != "" && targetKey == maskAPIKey(saved.SeerrAPIKey)) {
		targetKey = saved.SeerrAPIKey
	}
	if s.requestBridge == nil {
		writeError(w, r, http.StatusServiceUnavailable, "request bridge client unavailable")
		return
	}
	info, err := s.requestBridge.TestConnection(r.Context(), targetURL, targetKey)
	if err != nil {
		if errors.Is(err, requestbridge.ErrBridgeUnavailable) {
			writeError(w, r, http.StatusBadRequest, err.Error())
			return
		}
		writeErrorCause(w, r, http.StatusBadGateway, "request bridge connection failed", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"version": info.Version,
	})
}

func (s *Server) syncConsoleRequestBridge(w http.ResponseWriter, r *http.Request) {
	lrStore, ok := s.requireConsoleRequestBridgeAdmin(w, r)
	if !ok {
		return
	}
	cfg, err := lrStore.LibraryRequestConfig(r.Context())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read request bridge config", err)
		return
	}
	if cfg.Mode != store.RequestBridgeModeSeerr || strings.TrimSpace(cfg.SeerrURL) == "" {
		writeError(w, r, http.StatusBadRequest, "Seerr bridge is not configured")
		return
	}
	if s.requestBridge == nil {
		writeError(w, r, http.StatusServiceUnavailable, "request bridge client unavailable")
		return
	}
	remote, err := s.requestBridge.SyncStatuses(r.Context(), cfg.SeerrURL, cfg.SeerrAPIKey)
	if err != nil {
		writeErrorCause(w, r, http.StatusBadGateway, "could not sync request bridge statuses", err)
		return
	}

	byExtReqID := make(map[string]requestbridge.SyncedRequest, len(remote))
	byMediaExt := make(map[string]requestbridge.SyncedRequest, len(remote))
	for _, entry := range remote {
		if entry.ExternalRequestID != "" {
			byExtReqID[entry.ExternalRequestID] = entry
		}
		if entry.MediaType != "" && entry.TMDBID > 0 {
			byMediaExt[entry.MediaType+":"+strconv.Itoa(entry.TMDBID)] = entry
		}
	}

	localItems, err := lrStore.ListLibraryRequests(r.Context(), "")
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not list library requests", err)
		return
	}

	updatedCount := 0
	for _, item := range localItems {
		var match requestbridge.SyncedRequest
		var found bool
		if item.ExternalRequestID != "" {
			match, found = byExtReqID[item.ExternalRequestID]
		}
		if !found {
			if tmdbID, ok := parseTMDBIDFromExternal(item.ExternalID); ok {
				match, found = byMediaExt[item.MediaType+":"+strconv.Itoa(tmdbID)]
			}
		}
		if !found || match.Status == "" {
			continue
		}
		if match.Status != item.Status || (item.ExternalRequestID == "" && match.ExternalRequestID != "") {
			if _, updErr := lrStore.SetLibraryRequestExternal(r.Context(), item.ID, match.ExternalRequestID, match.Status); updErr == nil {
				updatedCount++
			}
		}
	}

	refreshed, err := lrStore.ListLibraryRequests(r.Context(), "")
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not reload library requests", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"synced":   len(remote),
		"updated":  updatedCount,
		"requests": refreshed,
	})
}

func (s *Server) updateConsoleLibraryRequestStatus(w http.ResponseWriter, r *http.Request) {
	defer func() { _ = r.Body.Close() }()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)

	lrStore, ok := s.requireConsoleRequestBridgeAdmin(w, r)
	if !ok {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	updated, err := lrStore.UpdateLibraryRequestStatus(r.Context(), id, body.Status, body.Note)
	if err != nil {
		if errors.Is(err, store.ErrLibraryRequestNotFound) {
			writeError(w, r, http.StatusNotFound, "library request not found")
			return
		}
		var verr store.ValidationError
		if errors.As(err, &verr) {
			writeError(w, r, http.StatusBadRequest, string(verr))
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "could not update library request status", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"request": updated,
	})
}
