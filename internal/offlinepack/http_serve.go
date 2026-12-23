package offlinepack

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

const (
	keyAuditOperation      = "http:GET /api/pack/key/"
	manifestAuditOperation = "http:GET /api/pack/manifest/"
	// transferContentPrefix is the only path a transfer mint request may name.
	transferContentPrefix = "/api/pack/content/"
	transferGrantPrefix   = "/api/pack/transfer/"
	transferMintMaxBody   = 4 << 10
	deviceKeyMaxBody      = 64 << 10
)

func (h *HTTPHandlers) now() time.Time {
	if h.svc != nil && h.svc.now != nil {
		return h.svc.now()
	}
	return time.Now()
}

// packItemETag computes the strong ETag validator for one frozen pack item
// bound to (manifest_sha256, item_index).
func packItemETag(pack store.OfflinePack, item store.OfflinePackItem) string {
	index := 0
	if item.SortOrder > 0 {
		index = item.SortOrder - 1
	}
	return `"` + pack.ManifestSHA256 + `-` + strconv.Itoa(index) + `"`
}

// splitPackMember reads the "<media_id>[/<part>]" tail of a content path. The
// part is a canonical non-negative decimal; no part means Part 0 (CORE-3016).
func splitPackMember(raw string) (string, int, bool) {
	mediaID, partRaw, hasPart := strings.Cut(strings.Trim(raw, "/"), "/")
	if mediaID == "" {
		return "", 0, false
	}
	if !hasPart {
		return mediaID, 0, true
	}
	part, err := strconv.Atoi(partRaw)
	if err != nil || part < 0 || strconv.Itoa(part) != partRaw {
		return "", 0, false
	}
	return mediaID, part, true
}

// Content serves one frozen Media Part's encrypted BFOP bytes at
// /api/pack/content/<token>/<media_id>[/<part>]. A download lease may instead
// carry its credential in the grant header, with the pack ID in the path
// (CORE-3016); see serveLeased. Without a part it serves Part 0.
func (h *HTTPHandlers) Content(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	header := r.Header.Values(DownloadGrantHeader)
	if len(header) > 0 && r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, transferContentPrefix)
	credentialOrID, mediaIDRaw, ok := strings.Cut(rest, "/")
	if !ok || credentialOrID == "" || mediaIDRaw == "" {
		http.Error(w, "missing stream token", http.StatusUnauthorized)
		return
	}
	mediaID, part, ok := splitPackMember(mediaIDRaw)
	if !ok {
		http.Error(w, "unknown offline pack item", http.StatusNotFound)
		return
	}
	target := store.OfflinePackDownloadTarget{
		PackID: store.OfflinePackID(credentialOrID), MediaID: store.MediaID(mediaID), PartOrdinal: part,
	}
	if len(header) > 0 {
		h.serveLeased(w, r, header, target)
		return
	}
	pack, items, _, _, status, message := h.authorizeToken(r, credentialOrID)
	if status != http.StatusOK {
		http.Error(w, message, status)
		return
	}
	found := packPart(items, target)
	if found.MediaID == "" {
		http.Error(w, "unknown offline pack item", http.StatusNotFound)
		return
	}
	f, info, err := h.openPackMember(pack.ID, found.CiphertextPath)
	if err != nil {
		writeMemberError(w, err)
		return
	}
	defer f.Close()
	w.Header().Set("ETag", packItemETag(pack, found))
	w.Header().Set("Content-Type", "application/vnd.beamfall.offline-pack")
	http.ServeContent(w, r, filepath.Base(found.CiphertextPath), info.ModTime(), f)
}

func writeMemberError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errPackMemberScope) {
		status = http.StatusNotFound
	}
	http.Error(w, "media file unavailable", status)
}

// TransferContent serves GET and HEAD /api/pack/transfer/<grant>: the
// credential-in-path form of a download lease, for a background URLSession
// task that cannot attach a session header (MobileURLSessionTransferDriver).
func (h *HTTPHandlers) TransferContent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	secret, target, ok := parseTransferGrant(strings.Trim(strings.TrimPrefix(r.URL.Path, transferGrantPrefix), "/"))
	if !ok {
		http.Error(w, "invalid offline pack grant", http.StatusUnauthorized)
		return
	}
	h.serveLeased(w, r, []string{secret}, target)
}

// serveLeased serves a Part under a download lease. The lease is short-lived
// (downloadGrantLifetime), bound to the issuing Session and to one
// (pack, media, part), and capped in bytes. It is re-authorized live on every
// request, so a revoked Session, Device, pack or Library stops the next
// request, and it survives the first response so a dropped transfer resumes
// with a Range request. It is spent only when the final byte is delivered.
func (h *HTTPHandlers) serveLeased(w http.ResponseWriter, r *http.Request, header []string, target store.OfflinePackDownloadTarget) {
	download, ok := h.authorizeDownload(w, r, header, target)
	if !ok {
		return
	}
	found := packPart(download.items, target)
	if found.MediaID == "" {
		http.Error(w, "unknown offline pack item", http.StatusNotFound)
		return
	}
	f, info, err := h.openPackMember(download.pack.ID, found.CiphertextPath)
	if err != nil {
		writeMemberError(w, err)
		return
	}
	defer f.Close()
	// A strong validator over the manifest and the item index: the Part's
	// bytes are fixed by both, so If-Range resumes only against the same bytes.
	w.Header().Set("ETag", packItemETag(download.pack, found))
	w.Header().Set("Content-Type", "application/vnd.beamfall.offline-pack")
	name := filepath.Base(found.CiphertextPath)
	if r.Method == http.MethodHead {
		http.ServeContent(w, r, name, info.ModTime(), f)
		return
	}
	size := info.Size()
	limit := size * downloadLeaseByteCapFactor
	lease := h.leases.lease(download.hash, h.now())
	lease.mu.Lock()
	spent := size > 0 && lease.served >= limit
	lease.mu.Unlock()
	if spent {
		http.Error(w, errLeaseByteCap.Error(), http.StatusForbidden)
		return
	}
	// Audit precedes the first byte and carries only stable identifiers; the
	// lease stays unstarted on failure so the next request audits again.
	if err := h.beginLease(r.Context(), lease, download.binding); err != nil {
		http.Error(w, "offline pack unavailable", http.StatusServiceUnavailable)
		return
	}
	metered := &leaseWriter{ResponseWriter: w, lease: lease, limit: limit}
	http.ServeContent(metered, r, name, info.ModTime(), f)
	if metered.deliveredFinalByte(size) {
		h.completeLease(r.Context(), download)
	}
}

type transferMintRequest struct {
	ContentPath string `json:"contentPath"`
	PackID      string `json:"packId,omitempty"`
	MediaID     string `json:"mediaId,omitempty"`
	PartOrdinal int    `json:"partOrdinal,omitempty"`
}

// TransferMint serves POST /api/pack/transfer. An enrolled device session names
// the content path (or explicit packId/mediaId/partOrdinal) it wants, and
// receives a lease grant for that one Part to present at
// GET /api/pack/transfer/<grant> (or X-Beamfall-Pack-Download-Grant on
// /api/pack/content/<packId>/<mediaId>[/<part>]):
//
//	request:  {"contentPath": "/api/pack/content/<pack-id-or-grant>/<media_id>[/<part>]"}
//	          or {"packId": "<pack-id>", "mediaId": "<media-id>", "partOrdinal": 0}
//	response: {"grant": "<opaque>", "expiresAt": "<RFC 3339>"}
func (h *HTTPHandlers) TransferMint(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	fail := func(status int, message string) { writeAuthorityError(w, status, message) }
	if h.auth == nil {
		fail(http.StatusUnauthorized, "invalid session")
		return
	}
	scope, err := h.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		fail(http.StatusUnauthorized, "invalid session")
		return
	}
	if !scope.IsEnrolledDeviceSession() {
		fail(http.StatusForbidden, "offline pack transfer requires an enrolled device session")
		return
	}
	var body transferMintRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, transferMintMaxBody))
	if err := decoder.Decode(&body); err != nil || decoder.More() {
		fail(http.StatusBadRequest, "invalid transfer request")
		return
	}
	var target store.OfflinePackDownloadTarget
	if body.ContentPath != "" {
		if !strings.HasPrefix(body.ContentPath, transferContentPrefix) || strings.ContainsAny(body.ContentPath, "?#") {
			fail(http.StatusBadRequest, "contentPath must be an offline pack content path")
			return
		}
		first, memberRaw, ok := strings.Cut(strings.TrimPrefix(body.ContentPath, transferContentPrefix), "/")
		mediaID, part, parsed := splitPackMember(memberRaw)
		if !ok || first == "" || !parsed {
			fail(http.StatusBadRequest, "contentPath must be an offline pack content path")
			return
		}
		packID := store.OfflinePackID(first)
		if strings.Contains(first, ".") {
			// A signed grant in the path names its pack; verify it live as the
			// token route does, so a grant that no longer serves cannot mint.
			pack, _, _, _, status, message := h.authorizeToken(r, first)
			if status != http.StatusOK {
				fail(status, message)
				return
			}
			packID = pack.ID
		}
		target = store.OfflinePackDownloadTarget{PackID: packID, MediaID: store.MediaID(mediaID), PartOrdinal: part}
	} else if body.PackID != "" && body.MediaID != "" && body.PartOrdinal >= 0 {
		target = store.OfflinePackDownloadTarget{
			PackID:      store.OfflinePackID(body.PackID),
			MediaID:     store.MediaID(body.MediaID),
			PartOrdinal: body.PartOrdinal,
		}
	} else {
		fail(http.StatusBadRequest, "contentPath must be an offline pack content path")
		return
	}
	grant, expires, err := h.svc.IssueTransferGrant(r.Context(), scope, target)
	switch {
	case err == nil:
	case errors.Is(err, store.ErrOfflinePackNotFound):
		fail(http.StatusNotFound, "unknown offline pack item")
		return
	case errors.Is(err, ErrPackNotServable):
		fail(http.StatusForbidden, "offline pack not servable")
		return
	case errors.Is(err, store.ErrOfflinePackDownloadThrottled):
		w.Header().Set("Retry-After", "1")
		fail(http.StatusTooManyRequests, "offline pack transfers throttled")
		return
	default:
		fail(http.StatusInternalServerError, "offline pack unavailable")
		return
	}
	binding := store.OfflinePackDownloadBinding{
		OfflinePackDownloadTarget: target, SessionID: scope.SessionID, ProfileID: scope.ProfileID, DeviceID: scope.DeviceID,
	}
	if err := h.recordLeaseAudit(r.Context(), binding, downloadLeaseIssueOperation, AuditSuccess); err != nil {
		// The grant row is unreachable without its secret and expires on its own.
		fail(http.StatusServiceUnavailable, "offline pack unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"grant": grant, "expiresAt": expires.UTC().Format("2006-01-02T15:04:05.000Z07:00"),
	})
}

// AttestationChallenge serves POST /api/pack/attestation-challenge: a short-lived
// single-use nonce, bound to the caller's enrollment and Session, for the
// device to use as the attestation challenge of its next device key.
func (h *HTTPHandlers) AttestationChallenge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.auth == nil {
		writeAuthorityError(w, http.StatusUnauthorized, "invalid session")
		return
	}
	scope, err := h.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeAuthorityError(w, http.StatusUnauthorized, "invalid session")
		return
	}
	if !scope.IsEnrolledDeviceSession() {
		writeAuthorityError(w, http.StatusForbidden, "attestation challenge requires an enrolled device session")
		return
	}
	if h.challenges == nil {
		writeAuthorityError(w, http.StatusServiceUnavailable, "attestation challenges unavailable")
		return
	}
	challenge, expires, err := h.challenges.Issue(string(scope.DeviceID), string(scope.SessionID))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errAttestationChallengeThrottled) {
			status = http.StatusTooManyRequests
		}
		writeAuthorityError(w, status, "attestation challenge unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"challenge": challenge, "expiresAt": expires.UTC().Format("2006-01-02T15:04:05.000Z07:00"),
	})
}

// SetAttestationChallenges wires the issuer behind AttestationChallenge. Share
// it with the attestation verifier's Challenges option.
func (h *HTTPHandlers) SetAttestationChallenges(challenges *AttestationChallenges) {
	h.challenges = challenges
}

// SetVerifiedDeviceKeyRegistry wires the persisted verified device key store
// updated by RegisterDeviceKey.
func (h *HTTPHandlers) SetVerifiedDeviceKeyRegistry(registry *VerifiedDeviceKeyRegistry) {
	h.verifiedKeys = registry
}

type registerDeviceKeyRequest struct {
	PublicKey   string `json:"publicKey"`
	Attestation string `json:"attestation"`
}

// RegisterDeviceKey serves POST /api/pack/device-key: verifies a device's
// hardware attestation (bound to the caller's session-scoped ephemeral
// challenge) and persists the verified device key for subsequent pack builds.
func (h *HTTPHandlers) RegisterDeviceKey(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.auth == nil {
		writeAuthorityError(w, http.StatusUnauthorized, "invalid session")
		return
	}
	scope, err := h.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeAuthorityError(w, http.StatusUnauthorized, "invalid session")
		return
	}
	if !scope.IsEnrolledDeviceSession() {
		writeAuthorityError(w, http.StatusForbidden, "device key registration requires an enrolled device session")
		return
	}
	if h.svc == nil || h.svc.attester == nil || h.verifiedKeys == nil || h.challenges == nil {
		writeAuthorityError(w, http.StatusServiceUnavailable, "attestation verifier unavailable")
		return
	}
	var body registerDeviceKeyRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, deviceKeyMaxBody))
	if err := decoder.Decode(&body); err != nil || decoder.More() || body.PublicKey == "" || body.Attestation == "" {
		writeAuthorityError(w, http.StatusBadRequest, "invalid device key registration request")
		return
	}
	pubKey, err := decodeBase64Flexible(body.PublicKey)
	if err != nil {
		writeAuthorityError(w, http.StatusBadRequest, "invalid device public key encoding")
		return
	}
	attestation, err := decodeBase64Flexible(body.Attestation)
	if err != nil || len(attestation) == 0 {
		writeAuthorityError(w, http.StatusBadRequest, "invalid attestation encoding")
		return
	}
	kid, err := DeviceKID(pubKey)
	if err != nil {
		writeAuthorityError(w, http.StatusBadRequest, "invalid device public key")
		return
	}
	// A registration reference authorizes builds, never a fresh registration.
	if bytes.Equal(attestation, RegisteredDeviceKeyAttestation) {
		writeAuthorityError(w, http.StatusForbidden, "fresh device attestation required")
		return
	}
	verifyCtx := WithAttestationSession(r.Context(), string(scope.SessionID))
	if err := h.svc.attester.VerifyDeviceKey(verifyCtx, string(scope.DeviceID), pubKey, attestation); err != nil {
		writeAuthorityError(w, http.StatusForbidden, "device attestation rejected")
		return
	}
	verifiedAt := h.now().UTC()
	platform := "unknown"
	if attestation[0] == 0x30 {
		platform = "android"
	} else if (attestation[0] & 0xe0) == 0xa0 {
		platform = "apple"
	}
	if err := h.verifiedKeys.Register(VerifiedDeviceKey{
		EnrollmentID:        string(scope.DeviceID),
		PublicKey:           pubKey,
		DeviceKeyThumbprint: kid,
		Platform:            platform,
		VerifiedAt:          verifiedAt,
	}); err != nil {
		writeAuthorityError(w, http.StatusInternalServerError, "device key persistence unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"deviceId":            string(scope.DeviceID),
		"deviceKeyThumbprint": kid,
		"verifiedAt":          verifiedAt.Format("2006-01-02T15:04:05.000Z07:00"),
	})
}

func decodeBase64Flexible(s string) ([]byte, error) {
	if out, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return out, nil
	}
	return base64.StdEncoding.DecodeString(s)
}

// Key serves the fixed 153-byte BFKW envelope only after the pack checks (the
// owning device's Session, as for the manifest) and a mandatory audit record.
// Audit failure is a fail-closed serving failure: key material is never
// written first.
func (h *HTTPHandlers) Key(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	pack, scope, _, status, msg := h.authorize(r, "/api/pack/key/")
	if status != http.StatusOK {
		h.writeKeyError(w, r, scope, pack.ID, status, msg, AuditRefused)
		return
	}
	if err := validateStoredWrappedEnvelope(pack.WrappedCEK); err != nil {
		h.writeKeyError(w, r, scope, pack.ID, http.StatusNotFound, "no key material", AuditError)
		return
	}
	if err := h.recordKeyAudit(r.Context(), scope, pack.ID, keyAuditOperation, AuditSuccess); err != nil {
		http.Error(w, "offline pack key audit unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.beamfall.offline-pack-key")
	_, _ = w.Write(pack.WrappedCEK)
}

func scopeAuthenticated(scope auth.Scope) bool {
	return scope.SessionID != "" || scope.APITokenID != "" || scope.APIKeyID != ""
}

// writeKeyError answers a refused or failed key request. A refusal with no
// authenticated actor is internet noise: it is answered without an audit
// record, so it can neither fill the audit log nor, through a failing audit
// sink, turn a plain 401 into a 503. An authenticated actor's refusal is
// audited, fail-closed.
func (h *HTTPHandlers) writeKeyError(
	w http.ResponseWriter,
	r *http.Request,
	scope auth.Scope,
	packID store.OfflinePackID,
	status int,
	message string,
	outcome AuditOutcome,
) {
	if scopeAuthenticated(scope) {
		if err := h.recordKeyAudit(r.Context(), scope, packID, keyAuditOperation, outcome); err != nil {
			http.Error(w, "offline pack key audit unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	http.Error(w, message, status)
}

func (h *HTTPHandlers) recordKeyAudit(
	ctx context.Context,
	scope auth.Scope,
	packID store.OfflinePackID,
	operation string,
	outcome AuditOutcome,
) error {
	recorder := h.audit
	if recorder == nil {
		recorder = newSlogAuditRecorder(nil)
	}
	return recorder.RecordAudit(ctx, AuditRecord{
		Actor: AuditActor{
			Authenticated: scopeAuthenticated(scope),
			SessionID:     string(scope.SessionID),
			DeviceID:      string(scope.DeviceID),
			ProfileID:     string(scope.ProfileID),
			APITokenID:    scope.APITokenID,
			APIKeyID:      scope.APIKeyID,
		},
		Operation: operation,
		Outcome:   outcome,
		PackID:    string(packID),
		At:        h.now(),
	})
}

func (h *HTTPHandlers) Status(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/pack/status/"), "/")
	scope, err := h.auth.ScopeFromRequest(r.Context(), r)
	if err != nil || token == "" || h.svc.authority == nil {
		http.Error(w, "invalid offline pack status request", http.StatusUnauthorized)
		return
	}
	var grant GrantClaims
	if _, err := verifyCompact(token, GrantType, h.svc.authority.PublicKeys(), &grant, grantClaimKeys); err != nil {
		http.Error(w, "invalid offline pack grant", http.StatusUnauthorized)
		return
	}
	if err := validateGrantShape(grant); err != nil || grant.Iss != h.svc.authority.Issuer() ||
		grant.ProfileID != string(scope.ProfileID) || grant.DeviceEnrollmentID != string(scope.DeviceID) {
		http.Error(w, "invalid offline pack grant", http.StatusUnauthorized)
		return
	}
	pack, err := h.svc.store.OfflinePackByID(r.Context(), store.OfflinePackID(grant.PackID), scope.ProfileID)
	if err != nil {
		http.Error(w, "unknown offline pack", http.StatusNotFound)
		return
	}
	if pack.DeviceEnrollmentID != string(scope.DeviceID) {
		http.Error(w, "invalid offline pack grant", http.StatusForbidden)
		return
	}
	envelope, err := h.svc.IssueStatus(r.Context(), scope, pack.ID)
	if err != nil {
		http.Error(w, "offline pack status unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/jose")
	_, _ = w.Write([]byte(envelope)) //nolint:gosec // G705: compact-JWS envelope served as application/jose, never rendered as HTML
}
