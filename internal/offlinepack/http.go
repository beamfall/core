package offlinepack

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// ErrPackNotServable is returned when a pack's live state denies byte/material
// serving (revoked, expired, or not yet ready).
var ErrPackNotServable = errors.New("offline pack not servable")

// Scoper resolves a request session into an auth.Scope (satisfied by
// *auth.Service). The seam keeps the handler's auth coupling explicit.
type Scoper interface {
	ScopeFromRequest(ctx context.Context, request *http.Request) (auth.Scope, error)
	Scope(ctx context.Context, sessionID store.SessionID) (auth.Scope, error)
}

// HTTPHandlers wires an *auth.Service and the Service into http.HandlerFunc
// values mountable via the server's SetProxyTee-style seam, so server never
// imports offlinepack.
type HTTPHandlers struct {
	svc          *Service
	auth         Scoper
	audit        AuditRecorder
	leases       downloadLeases
	challenges   *AttestationChallenges
	verifiedKeys *VerifiedDeviceKeyRegistry
}

func NewHTTPHandlers(svc *Service, scoper Scoper) *HTTPHandlers {
	return &HTTPHandlers{
		svc:   svc,
		auth:  scoper,
		audit: newSlogAuditRecorder(nil),
	}
}

func (h *HTTPHandlers) SetAuditRecorder(recorder AuditRecorder) {
	if recorder == nil {
		recorder = newSlogAuditRecorder(nil)
	}
	h.audit = recorder
}

type AuthorityDocument struct {
	V          int               `json:"v"`
	Issuer     string            `json:"issuer"`
	ServerTime int64             `json:"server_time"`
	Keys       map[string]string `json:"keys"`
}

// Authority serves the authenticated trust bootstrap used to validate Offline
// Pack grant, manifest, and status JWS envelopes.
func (h *HTTPHandlers) Authority(w http.ResponseWriter, r *http.Request) {
	if _, err := h.auth.ScopeFromRequest(r.Context(), r); err != nil {
		writeAuthorityError(w, http.StatusUnauthorized, "invalid session")
		return
	}
	if h.svc == nil || h.svc.authority == nil {
		writeAuthorityError(w, http.StatusServiceUnavailable, "offline pack authority unavailable")
		return
	}
	document := AuthorityDocument{
		V:          1,
		Issuer:     h.svc.authority.Issuer(),
		ServerTime: h.svc.now().UTC().Unix(),
		Keys:       h.svc.authority.PublicKeyDocument(),
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(document); err != nil {
		http.Error(w, "offline pack authority unavailable", http.StatusInternalServerError)
	}
}

// writeAuthorityError answers the authority route's failures on the
// {"error": message} JSON envelope the rest of the JSON API uses.
func writeAuthorityError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// authorize runs the dual check shared by the byte routes: (1) the signed
// Offline Pack grant verifies against its exact stored bindings and (2) the
// pack is the caller's and currently servable (state + expiry), with
// the per-member Reveal/seal re-checked live. A token that still verifies
// cleanly is denied here once the pack is revoked, expired, relocked, hidden, or
// sealed — denial is enforced at the serving layer, not just at token verify.
func (h *HTTPHandlers) authorize(r *http.Request, prefix string) (store.OfflinePack, auth.Scope, GrantClaims, int, string) {
	token := strings.TrimPrefix(r.URL.Path, prefix)
	token = strings.Trim(token, "/")
	pack, _, scope, grant, status, msg := h.authorizeToken(r, token)
	return pack, scope, grant, status, msg
}

func (h *HTTPHandlers) authorizeToken(r *http.Request, token string) (store.OfflinePack, []store.OfflinePackItem, auth.Scope, GrantClaims, int, string) {
	var scope auth.Scope
	var scopeErr error
	if h.auth != nil {
		scope, scopeErr = h.auth.ScopeFromRequest(r.Context(), r)
		if scopeErr != nil {
			scope = auth.Scope{}
		}
	}
	if token == "" {
		return store.OfflinePack{}, nil, scope, GrantClaims{}, http.StatusUnauthorized, "missing offline pack grant"
	}
	if h.auth == nil || scopeErr != nil {
		return store.OfflinePack{}, nil, auth.Scope{}, GrantClaims{}, http.StatusUnauthorized, "invalid session"
	}
	if h.svc.authority == nil {
		return store.OfflinePack{}, nil, scope, GrantClaims{}, http.StatusServiceUnavailable, "offline pack authority unavailable"
	}
	authenticated, err := h.svc.authority.AuthenticateGrant(token)
	if err != nil {
		return store.OfflinePack{}, nil, scope, GrantClaims{}, http.StatusUnauthorized, "invalid offline pack grant"
	}
	unbound := authenticated.Grant()
	// (2) Live pack-state re-check. Pack must be the caller's.
	pack, err := h.svc.store.OfflinePackByID(r.Context(), store.OfflinePackID(unbound.PackID), scope.ProfileID)
	if err != nil {
		return store.OfflinePack{}, nil, scope, GrantClaims{}, http.StatusNotFound, "unknown offline pack"
	}
	libraryIDs := make([]string, len(pack.LibraryIDs))
	for i := range pack.LibraryIDs {
		libraryIDs[i] = string(pack.LibraryIDs[i])
	}
	if pack.State == store.OfflinePackRevoked || pack.State == store.OfflinePackExpired {
		// Terminal denial wins over the now-stale revocation generation in the
		// presented grant, while still disclosing nothing before ownership.
		return store.OfflinePack{}, nil, scope, GrantClaims{}, http.StatusGone, "offline pack revoked"
	}
	grant, _, _, err := h.svc.authority.VerifyAuthenticatedGrant(authenticated, GrantExpectations{
		Issuer: h.svc.authority.Issuer(), PackID: string(pack.ID), ProfileID: string(scope.ProfileID),
		LibraryIDs: libraryIDs, DeviceEnrollmentID: string(scope.DeviceID),
		DeviceKeyThumbprint: pack.DeviceKeyThumbprint, ManifestRevision: pack.ManifestRevision,
		ManifestSHA256: pack.ManifestSHA256, Rev: packRevocations(pack), TrustedNow: h.svc.now(),
	})
	if err != nil {
		return store.OfflinePack{}, nil, scope, GrantClaims{}, http.StatusUnauthorized, "invalid offline pack grant"
	}
	if !h.svc.servable(pack) {
		// Not-yet-ready or lazily-expired: deny without a terminal verdict.
		return store.OfflinePack{}, nil, scope, GrantClaims{}, http.StatusForbidden, "offline pack not servable"
	}
	content, err := h.svc.livePackItems(r.Context(), pack, scope)
	status, message := packContentStatus(err)
	return pack, content.items, scope, grant, status, message
}

var (
	errPackRequiresReveal   = errors.New("offline pack requires reveal")
	errPackSealed           = errors.New("offline pack sealed")
	errPackMediaUnavailable = errors.New("media unavailable")
)

type livePackContent struct {
	items          []store.OfflinePackItem
	libraries      []store.LibraryID
	requiresReveal bool
}

func packContentStatus(err error) (int, string) {
	switch err {
	case nil:
		return http.StatusOK, ""
	case errPackRequiresReveal, errPackSealed:
		return http.StatusForbidden, err.Error()
	case errPackMediaUnavailable:
		return http.StatusNotFound, err.Error()
	default:
		return http.StatusInternalServerError, "offline pack unavailable"
	}
}

func (s *Service) livePackItems(ctx context.Context, pack store.OfflinePack, scope auth.Scope) (livePackContent, error) {
	// Live Reveal re-check: a restricted pack requires the session to currently
	// hold reveal. Re-derive from live membership so a member hidden after issue
	// also denies.
	restricted, err := s.packRestricted(ctx, pack, scope.LibraryFilter())
	if err != nil {
		return livePackContent{}, err
	}
	if restricted && !scope.Revealed {
		return livePackContent{}, errPackRequiresReveal
	}
	// Live Sealed re-check (ADR-0098 area 2): a Sealed Library serves NOTHING.
	// Re-derive Sealed state from the encryption seam so a member sealed AFTER
	// the grant was minted is denied, fail-closed and unconditionally (Reveal
	// does NOT lift Sealed, unlike restricted).
	sealed, err := s.PackHasSealedMember(ctx, pack)
	if err != nil {
		return livePackContent{}, err
	}
	if sealed {
		return livePackContent{}, errPackSealed
	}
	// Live membership visibility re-check (CORE-3116): every frozen Media
	// member must remain visible under the caller's live playback filter,
	// matching Content and Manifest when the caller loses Library access, a
	// certification ceiling tightens, or a member is trashed.
	items, libraries, err := s.packMembersVisible(ctx, pack, scope.PlaybackFilter())
	if err != nil {
		return livePackContent{}, err
	}
	if len(items) == 0 {
		return livePackContent{}, errPackMediaUnavailable
	}
	return livePackContent{items: items, libraries: libraries, requiresReveal: restricted}, nil
}

// Manifest serves the encrypted-at-rest-eligible manifest blob for a pack after
// the dual check. Mount at /api/pack/manifest/.
func (h *HTTPHandlers) Manifest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	pack, scope, _, status, msg := h.authorize(r, "/api/pack/manifest/")
	// The signed manifest also carries the wrapped key. Audit before writing it.
	if status == http.StatusOK || scopeAuthenticated(scope) {
		outcome := AuditSuccess
		if status != http.StatusOK {
			outcome = AuditRefused
		}
		if err := h.recordKeyAudit(r.Context(), scope, pack.ID, manifestAuditOperation, outcome); err != nil {
			http.Error(w, "offline pack manifest audit unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	if status != http.StatusOK {
		http.Error(w, msg, status)
		return
	}
	w.Header().Set("Content-Type", "application/jose")
	_, _ = w.Write([]byte(pack.Manifest))
}

func packPart(items []store.OfflinePackItem, target store.OfflinePackDownloadTarget) store.OfflinePackItem {
	for _, item := range items {
		if item.MediaID == target.MediaID && item.PartOrdinal == target.PartOrdinal {
			return item
		}
	}
	return store.OfflinePackItem{}
}

// errPackMemberScope is the single refusal for a pack member whose stored path
// or on-disk entry fails the pack-root binding.
var errPackMemberScope = errors.New("offline pack member failed pack-root validation")

// openPackMember opens a pack member's ciphertext the way the other byte routes
// open media: beneath the server-owned pack root (os.Root keeps every component
// from resolving outside it), only when the stored path names a file directly
// inside this pack's directory, with a regular-file final component (a symlink
// is refused, never followed), and with the opened descriptor bound by
// os.SameFile to the entry that was checked. The returned file is the only
// handle callers may read; the caller closes it.
func (h *HTTPHandlers) openPackMember(packID store.OfflinePackID, ciphertextPath string) (*os.File, os.FileInfo, error) {
	if h.svc.packRoot == "" {
		return nil, nil, errPackMemberScope
	}
	dir, err := h.svc.packDir(packID)
	if err != nil {
		return nil, nil, errPackMemberScope
	}
	name := filepath.Base(ciphertextPath)
	if name == "." || name == string(filepath.Separator) || filepath.Clean(ciphertextPath) != filepath.Join(dir, name) {
		return nil, nil, errPackMemberScope
	}
	root, err := os.OpenRoot(h.svc.packRoot)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	// A pack directory swapped for a symlink is refused here as a scope failure;
	// a swap racing this check still cannot escape the root (os.Root).
	packEntry, err := root.Lstat(string(packID))
	if err != nil {
		return nil, nil, err
	}
	if !packEntry.IsDir() {
		return nil, nil, errPackMemberScope
	}
	rel := filepath.Join(string(packID), name)
	entry, err := root.Lstat(rel)
	if err != nil {
		return nil, nil, err
	}
	if !entry.Mode().IsRegular() {
		return nil, nil, errPackMemberScope
	}
	file, err := root.OpenFile(rel, os.O_RDONLY, 0)
	if err != nil {
		return nil, nil, err
	}
	opened, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(entry, opened) {
		_ = file.Close()
		return nil, nil, errPackMemberScope
	}
	return file, opened, nil
}

// ParseMediaRefs splits a comma/space-separated list of Media ids into a
// deduplicated, order-preserving slice. Used by the generic explicit-media
// resolver.
func ParseMediaRefs(ref string) []store.MediaID {
	fields := strings.FieldsFunc(ref, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' })
	out := make([]store.MediaID, 0, len(fields))
	seen := map[store.MediaID]bool{}
	for _, f := range fields {
		id := store.MediaID(strings.TrimSpace(f))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}
