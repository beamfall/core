package server

import (
	"net/http"
	"strings"
	"time"

	"github.com/beamfall/core/internal/reveal"
	"github.com/beamfall/core/internal/store"
)

const (
	mediaUploadGrantsPattern = "/api/media/upload-grants"
	mediaUploadGrantPattern  = "/api/media/upload-grants/{id}"
)

// registerMediaUploadGrantRoutes mounts the device upload grant console
// (CORE-3807): an Admin Session mints a grant for its own device session,
// lists every grant and revokes any of them. Using a grant is the job of the
// upload routes and the MediaUploadGrantHeader.
func (s *Server) registerMediaUploadGrantRoutes() {
	s.handle(http.MethodPost, mediaUploadGrantsPattern, reveal.ContentJSON, s.createMediaUploadGrant)
	s.handle(http.MethodGet, mediaUploadGrantsPattern, reveal.ContentJSON, s.listMediaUploadGrants)
	s.handle(http.MethodDelete, mediaUploadGrantPattern, reveal.ContentJSON, s.revokeMediaUploadGrant)
}

type mediaUploadGrantView struct {
	ID         string     `json:"id"`
	LibraryID  string     `json:"libraryID"`
	PathPrefix string     `json:"pathPrefix"`
	DeviceID   string     `json:"deviceID"`
	DeviceName string     `json:"deviceName,omitempty"`
	ProfileID  string     `json:"profileID"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	RevokedAt  *time.Time `json:"revokedAt,omitempty"`
	Active     bool       `json:"active"`
}

func mediaUploadGrantViewOf(g store.MediaUploadGrant, now time.Time) mediaUploadGrantView {
	view := mediaUploadGrantView{
		ID: g.ID, LibraryID: string(g.LibraryID), PathPrefix: g.PathPrefix,
		DeviceID: string(g.DeviceID), DeviceName: g.DeviceName, ProfileID: string(g.ProfileID),
		CreatedAt: g.CreatedAt, ExpiresAt: g.ExpiresAt, Active: g.Active(now),
	}
	if !g.LastUsedAt.IsZero() {
		t := g.LastUsedAt
		view.LastUsedAt = &t
	}
	if !g.RevokedAt.IsZero() {
		t := g.RevokedAt
		view.RevokedAt = &t
	}
	return view
}

func (s *Server) createMediaUploadGrant(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	access, ok := s.mediaUploadScope(w, r, false)
	if !ok {
		return
	}
	var req struct {
		LibraryID     string `json:"libraryID"`
		PathPrefix    string `json:"pathPrefix"`
		ExpiresInDays int    `json:"expiresInDays"`
	}
	if !decodeMediaUploadJSON(w, r, &req) {
		return
	}
	maxDays := int(store.MaxMediaUploadGrantTTL / (24 * time.Hour))
	if req.ExpiresInDays < 0 || req.ExpiresInDays > maxDays {
		writeError(w, r, http.StatusBadRequest, "upload grant lifetime is out of range")
		return
	}
	scope := access.scope
	now := time.Now().UTC()
	grant, token, err := access.uploads.CreateMediaUploadGrant(r.Context(), store.MediaUploadGrantRequest{
		LibraryID:  store.LibraryID(strings.TrimSpace(req.LibraryID)),
		PathPrefix: req.PathPrefix,
		SessionID:  scope.SessionID,
		DeviceID:   scope.DeviceID,
		ProfileID:  scope.ProfileID,
		TTL:        time.Duration(req.ExpiresInDays) * 24 * time.Hour,
	}, scope.LibraryFilter(), now)
	if err != nil {
		writeMediaUploadError(w, r, err)
		return
	}
	s.appendMediaUploadActivity(r.Context(), access.uploads, scope, store.ActivityMediaUploadGrantCreate, "media_upload_grant", grant.ID, grant.LibraryID)
	writeJSON(w, http.StatusCreated, struct {
		Grant mediaUploadGrantView `json:"grant"`
		Token string               `json:"token"`
	}{mediaUploadGrantViewOf(grant, now), token})
}

func (s *Server) listMediaUploadGrants(w http.ResponseWriter, r *http.Request) {
	access, ok := s.mediaUploadScope(w, r, false)
	if !ok {
		return
	}
	grants, err := access.uploads.MediaUploadGrants(r.Context())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "upload grants unavailable", err)
		return
	}
	now := time.Now().UTC()
	views := make([]mediaUploadGrantView, 0, len(grants))
	for _, g := range grants {
		views = append(views, mediaUploadGrantViewOf(g, now))
	}
	writeJSON(w, http.StatusOK, struct {
		Grants []mediaUploadGrantView `json:"grants"`
	}{views})
}

func (s *Server) revokeMediaUploadGrant(w http.ResponseWriter, r *http.Request) {
	access, ok := s.mediaUploadScope(w, r, false)
	if !ok {
		return
	}
	now := time.Now().UTC()
	grant, err := access.uploads.RevokeMediaUploadGrant(r.Context(), r.PathValue("id"), now)
	if err != nil {
		writeMediaUploadError(w, r, err)
		return
	}
	s.appendMediaUploadActivity(r.Context(), access.uploads, access.scope, store.ActivityMediaUploadGrantRevoke, "media_upload_grant", grant.ID, grant.LibraryID)
	writeJSON(w, http.StatusOK, struct {
		Grant mediaUploadGrantView `json:"grant"`
	}{mediaUploadGrantViewOf(grant, now)})
}
