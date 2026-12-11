package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/reveal"
	"github.com/beamfall/core/internal/store"
)

// Device upload grants (CORE-3807). A phone manager's photo import stages and
// commits files through /api/media/uploads, which admits an Admin Session, so a
// long import stopped when the 15-minute admin window closed. An Admin Session
// on an enrolled Device may mint a grant for itself: a random secret bound to
// that session, its Device, its Profile and one Library. Presented in
// deviceUploadGrantHeader by that same session, the grant admits only staging,
// resuming and committing uploads it created in that Library, and a commit
// always keeps both files on a name clash. A grant is never an Admin Session:
// no other route reads it, and minting, listing and revoking grants still need
// the admin window. A grant expires after deviceUploadGrantLifetime, dies with
// its session or Device (each request authenticates the session first), dies
// when the admin authority that minted it is revoked (a password reset,
// ownership moving off the Profile, the Device demoted), and an Admin Session
// can list and revoke grants. Only the SHA-256 of the secret is
// held, in memory: a restart drops every grant and the Device elevates again
// to mint another. The secret is never logged or echoed in an error.
const (
	deviceUploadGrantHeader   = "X-Beamfall-Device-Upload-Grant" // #nosec G101 -- a header name, not a credential.
	deviceUploadGrantsPattern = "/api/media/upload-grants"
	deviceUploadGrantPattern  = "/api/media/upload-grants/{id}"
	// deviceUploadGrantLifetime bounds a grant: long enough for a large import
	// over a slow link, short enough that a lost phone's grant lapses the same day.
	deviceUploadGrantLifetime = 6 * time.Hour
	// deviceUploadGrantsMax bounds live grants; a session holds at most one.
	deviceUploadGrantsMax = 256
	// deviceUploadGrantUploadsMax bounds the uploads one grant tracks; a grant
	// commit releases its slot.
	deviceUploadGrantUploadsMax = 4 * store.MaxMediaUploadSessions
)

var (
	errDeviceUploadGrantsFull = errors.New("too many live device upload grants")
	errDeviceUploadGrantGone  = errors.New("device upload grant is no longer live")
	errDeviceUploadGrantFull  = errors.New("device upload grant tracks too many uploads")
)

type deviceUploadGrant struct {
	id        string
	sessionID store.SessionID
	deviceID  store.DeviceID
	profileID store.ProfileID
	libraryID store.LibraryID
	// authority is auth.AdminAuthorityStamp at mint; redemption recomputes it.
	authority string
	created   time.Time
	expires   time.Time
	uploads   map[string]struct{}
}

// deviceUploadGrantRef is what an upload route learns from a redeemed grant.
type deviceUploadGrantRef struct {
	id        string
	libraryID store.LibraryID
	authority string
}

type deviceUploadGrants struct {
	mu     sync.Mutex
	now    func() time.Time
	byHash map[[sha256.Size]byte]*deviceUploadGrant
}

func newDeviceUploadGrants(now func() time.Time) *deviceUploadGrants {
	return &deviceUploadGrants{now: now, byHash: make(map[[sha256.Size]byte]*deviceUploadGrant)}
}

// issue mints a grant for scope's session and Library, replacing any grant the
// session already holds; a replaced grant for the same Library hands its
// unfinished uploads on, so an import that outlives one grant resumes under
// the next. authority is the minting scope's auth.AdminAuthorityStamp. It
// returns the grant and its token.
func (g *deviceUploadGrants) issue(scope auth.Scope, libraryID store.LibraryID, authority string) (deviceUploadGrant, string, error) {
	var secret [32]byte
	var id [8]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return deviceUploadGrant{}, "", err
	}
	if _, err := rand.Read(id[:]); err != nil {
		return deviceUploadGrant{}, "", err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now().UTC()
	g.sweepLocked(now)
	uploads := map[string]struct{}{}
	for hash, grant := range g.byHash {
		if grant.sessionID != scope.SessionID {
			continue
		}
		if grant.deviceID == scope.DeviceID && grant.profileID == scope.ProfileID && grant.libraryID == libraryID {
			uploads = grant.uploads
		}
		delete(g.byHash, hash)
	}
	if len(g.byHash) >= deviceUploadGrantsMax {
		return deviceUploadGrant{}, "", errDeviceUploadGrantsFull
	}
	grant := &deviceUploadGrant{
		id: hex.EncodeToString(id[:]), sessionID: scope.SessionID, deviceID: scope.DeviceID,
		profileID: scope.ProfileID, libraryID: libraryID, authority: authority, created: now.Truncate(time.Millisecond),
		expires: now.Add(deviceUploadGrantLifetime).Truncate(time.Millisecond), uploads: uploads,
	}
	g.byHash[sha256.Sum256(secret[:])] = grant
	return *grant, base64.RawURLEncoding.EncodeToString(secret[:]), nil
}

// redeem resolves a token for the session presenting it. An unknown, expired
// or revoked token, or one minted for another session, Device or Profile,
// answers false.
func (g *deviceUploadGrants) redeem(token string, scope auth.Scope) (deviceUploadGrantRef, bool) {
	secret, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(secret) != 32 {
		return deviceUploadGrantRef{}, false
	}
	hash := sha256.Sum256(secret)
	g.mu.Lock()
	defer g.mu.Unlock()
	grant, ok := g.byHash[hash]
	if !ok {
		return deviceUploadGrantRef{}, false
	}
	if !g.now().Before(grant.expires) {
		delete(g.byHash, hash)
		return deviceUploadGrantRef{}, false
	}
	if grant.sessionID != scope.SessionID || grant.deviceID != scope.DeviceID || grant.profileID != scope.ProfileID {
		return deviceUploadGrantRef{}, false
	}
	return deviceUploadGrantRef{id: grant.id, libraryID: grant.libraryID, authority: grant.authority}, true
}

func (g *deviceUploadGrants) liveLocked(id string) *deviceUploadGrant {
	now := g.now()
	for _, grant := range g.byHash {
		if grant.id == id && now.Before(grant.expires) {
			return grant
		}
	}
	return nil
}

// reserve reports whether a live grant can track one more upload.
func (g *deviceUploadGrants) reserve(id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	grant := g.liveLocked(id)
	if grant == nil {
		return errDeviceUploadGrantGone
	}
	if len(grant.uploads) >= deviceUploadGrantUploadsMax {
		return errDeviceUploadGrantFull
	}
	return nil
}

// track records an upload the grant created, so only it can resume or commit it.
func (g *deviceUploadGrants) track(id, uploadID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	grant := g.liveLocked(id)
	if grant == nil {
		return errDeviceUploadGrantGone
	}
	if len(grant.uploads) >= deviceUploadGrantUploadsMax {
		return errDeviceUploadGrantFull
	}
	grant.uploads[uploadID] = struct{}{}
	return nil
}

func (g *deviceUploadGrants) owns(id, uploadID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	grant := g.liveLocked(id)
	if grant == nil {
		return false
	}
	_, ok := grant.uploads[uploadID]
	return ok
}

func (g *deviceUploadGrants) release(id, uploadID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if grant := g.liveLocked(id); grant != nil {
		delete(grant.uploads, uploadID)
	}
}

// list returns every live grant, newest first.
func (g *deviceUploadGrants) list() []deviceUploadGrant {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepLocked(g.now())
	out := make([]deviceUploadGrant, 0, len(g.byHash))
	for _, grant := range g.byHash {
		out = append(out, *grant)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].created.Equal(out[j].created) {
			return out[i].created.After(out[j].created)
		}
		return out[i].id < out[j].id
	})
	return out
}

// revoke drops a live grant at once; the next request presenting it is refused.
func (g *deviceUploadGrants) revoke(id string) (deviceUploadGrant, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for hash, grant := range g.byHash {
		if grant.id == id {
			delete(g.byHash, hash)
			return *grant, true
		}
	}
	return deviceUploadGrant{}, false
}

func (g *deviceUploadGrants) sweepLocked(now time.Time) {
	for hash, grant := range g.byHash {
		if !now.Before(grant.expires) {
			delete(g.byHash, hash)
		}
	}
}

// mediaUploadAccess is what an upload request acts as: an Admin Session, or a
// device upload grant (grant non-nil) presented by the session it was minted for.
type mediaUploadAccess struct {
	scope   auth.Scope
	uploads mediaUploadStore
	grant   *deviceUploadGrantRef
}

// mediaUploadGrantScope admits what mediaUploadScope admits or, when the
// request presents a device upload grant, the enrolled session the grant was
// minted for. A request that presents a grant is judged by the grant alone,
// even from an Admin Session. Only create, status, chunk and commit call it.
func (s *Server) mediaUploadGrantScope(w http.ResponseWriter, r *http.Request) (mediaUploadAccess, bool) {
	token := strings.TrimSpace(r.Header.Get(deviceUploadGrantHeader))
	if token == "" {
		scope, uploads, ok := s.mediaUploadScope(w, r)
		return mediaUploadAccess{scope: scope, uploads: uploads}, ok
	}
	if r.Header.Get(auth.CSRFHeader) == "" {
		writeError(w, r, http.StatusForbidden, "missing CSRF header")
		return mediaUploadAccess{}, false
	}
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return mediaUploadAccess{}, false
	}
	if !deviceUploadGrantHolder(scope) {
		writeError(w, r, http.StatusForbidden, "upload grant refused")
		return mediaUploadAccess{}, false
	}
	uploads := s.mediaUploads
	if uploads == nil {
		writeError(w, r, http.StatusServiceUnavailable, "media upload unavailable")
		return mediaUploadAccess{}, false
	}
	grant, ok := s.deviceGrants.redeem(token, scope)
	if !ok {
		writeError(w, r, http.StatusForbidden, "upload grant refused")
		return mediaUploadAccess{}, false
	}
	// A grant outlives its Admin Session window, not the authority behind it:
	// once that is revoked the grant is dropped for good, so restoring the
	// role or ownership later does not revive it.
	authority, err := s.auth.AdminAuthorityStamp(r.Context(), scope)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "upload grant check failed", err)
		return mediaUploadAccess{}, false
	}
	if authority == "" || subtle.ConstantTimeCompare([]byte(authority), []byte(grant.authority)) != 1 {
		s.deviceGrants.revoke(grant.id)
		writeError(w, r, http.StatusForbidden, "upload grant refused")
		return mediaUploadAccess{}, false
	}
	return mediaUploadAccess{scope: scope, uploads: uploads, grant: &grant}, true
}

// deviceUploadGrantHolder reports whether scope is an enrolled Device's own
// session: the only kind of caller a grant is minted for or redeemed by.
func deviceUploadGrantHolder(scope auth.Scope) bool {
	return scope.APITokenID == "" && scope.APIKeyID == "" && scope.IntegrationKeyID == "" &&
		scope.SessionKind != store.SessionKindIntegration && scope.SessionID != "" &&
		scope.DeviceID != "" && scope.ProfileID != ""
}

// upload loads a session the caller may touch: a grant sees only the uploads
// it created in its Library, and any other reads as not found.
func (a mediaUploadAccess) upload(r *http.Request, grants *deviceUploadGrants, id string, now time.Time) (store.MediaUpload, error) {
	if a.grant != nil && !grants.owns(a.grant.id, id) {
		return store.MediaUpload{}, store.ErrMediaUploadNotFound
	}
	upload, err := a.uploads.MediaUploadStatus(r.Context(), id, a.scope.LibraryFilter(), now)
	if err == nil && a.grant != nil && upload.LibraryID != a.grant.libraryID {
		return store.MediaUpload{}, store.ErrMediaUploadNotFound
	}
	return upload, err
}

func (s *Server) registerDeviceUploadGrantRoutes() {
	s.handle(http.MethodPost, deviceUploadGrantsPattern, reveal.ContentJSON, s.createDeviceUploadGrant)
	s.handle(http.MethodGet, deviceUploadGrantsPattern, reveal.ContentJSON, s.listDeviceUploadGrants)
	s.handle(http.MethodDelete, deviceUploadGrantPattern, reveal.ContentJSON, s.revokeDeviceUploadGrant)
}

type deviceUploadGrantView struct {
	ID        string    `json:"id"`
	LibraryID string    `json:"libraryID"`
	DeviceID  string    `json:"deviceID"`
	ProfileID string    `json:"profileID"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func deviceUploadGrantViewOf(g deviceUploadGrant) deviceUploadGrantView {
	return deviceUploadGrantView{
		ID: g.id, LibraryID: string(g.libraryID), DeviceID: string(g.deviceID),
		ProfileID: string(g.profileID), CreatedAt: g.created, ExpiresAt: g.expires,
	}
}

// createDeviceUploadGrant mints a grant for the calling Admin Session's own
// enrolled Device and one Library. The token appears only in this response.
func (s *Server) createDeviceUploadGrant(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	scope, uploads, ok := s.mediaUploadScope(w, r)
	if !ok {
		return
	}
	if !deviceUploadGrantHolder(scope) {
		writeError(w, r, http.StatusForbidden, "an upload grant needs an enrolled device session")
		return
	}
	var req struct {
		LibraryID string `json:"libraryID"`
	}
	if !decodeMediaUploadJSON(w, r, &req) {
		return
	}
	libraryID := store.LibraryID(strings.TrimSpace(req.LibraryID))
	if libraryID == "" {
		writeError(w, r, http.StatusBadRequest, "libraryID is required")
		return
	}
	authority, err := s.auth.AdminAuthorityStamp(r.Context(), scope)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "upload grant failed", err)
		return
	}
	if authority == "" {
		writeError(w, r, http.StatusForbidden, "an upload grant needs the owner's Admin Session")
		return
	}
	grant, token, err := s.deviceGrants.issue(scope, libraryID, authority)
	if errors.Is(err, errDeviceUploadGrantsFull) {
		writeError(w, r, http.StatusServiceUnavailable, "too many live upload grants")
		return
	}
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "upload grant failed", err)
		return
	}
	s.appendMediaUploadActivity(r.Context(), uploads, scope, store.ActivityMediaUploadGrantCreate, "media_upload_grant", grant.id, libraryID)
	writeJSON(w, http.StatusCreated, struct {
		Grant deviceUploadGrantView `json:"grant"`
		Token string                `json:"token"`
	}{deviceUploadGrantViewOf(grant), token})
}

func (s *Server) listDeviceUploadGrants(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.mediaUploadScope(w, r); !ok {
		return
	}
	grants := s.deviceGrants.list()
	views := make([]deviceUploadGrantView, 0, len(grants))
	for _, g := range grants {
		views = append(views, deviceUploadGrantViewOf(g))
	}
	writeJSON(w, http.StatusOK, struct {
		Grants []deviceUploadGrantView `json:"grants"`
	}{views})
}

func (s *Server) revokeDeviceUploadGrant(w http.ResponseWriter, r *http.Request) {
	scope, uploads, ok := s.mediaUploadScope(w, r)
	if !ok {
		return
	}
	grant, found := s.deviceGrants.revoke(strings.TrimSpace(r.PathValue("id")))
	if !found {
		writeError(w, r, http.StatusNotFound, "upload grant not found")
		return
	}
	s.appendMediaUploadActivity(r.Context(), uploads, scope, store.ActivityMediaUploadGrantRevoke, "media_upload_grant", grant.id, grant.libraryID)
	writeJSON(w, http.StatusOK, struct {
		Grant deviceUploadGrantView `json:"grant"`
	}{deviceUploadGrantViewOf(grant)})
}
