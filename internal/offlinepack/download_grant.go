package offlinepack

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

const (
	DownloadGrantHeader         = "X-Beamfall-Pack-Download-Grant"
	downloadGrantLifetime       = 3 * time.Minute
	downloadGrantAuditOperation = "http:GET /api/pack/content/ download grant"
	downloadGrantIssueBurst     = 8
)

// The Session cap in the catalog bounds outstanding credentials across
// restarts. This short window limits work before any pack reads.
func (s *Service) allowDownloadGrantIssue(sessionID store.SessionID, now time.Time) bool {
	s.downloadGrantMu.Lock()
	defer s.downloadGrantMu.Unlock()
	if !now.Before(s.downloadGrantWindow) {
		s.downloadGrantWindow = now.Add(time.Second)
		s.downloadGrantAttempts = make(map[store.SessionID]int)
	}
	if s.downloadGrantAttempts[sessionID] >= downloadGrantIssueBurst {
		return false
	}
	s.downloadGrantAttempts[sessionID]++
	return true
}

func (s *Service) IssueDownloadGrant(ctx context.Context, scope auth.Scope, target store.OfflinePackDownloadTarget) (string, time.Time, error) {
	if !scope.IsEnrolledDeviceSession() {
		return "", time.Time{}, ErrPackNotServable
	}
	if !s.allowDownloadGrantIssue(scope.SessionID, s.now()) {
		return "", time.Time{}, store.ErrOfflinePackDownloadThrottled
	}
	pack, err := s.store.OfflinePackByID(ctx, target.PackID, scope.ProfileID)
	if err != nil {
		return "", time.Time{}, err
	}
	if !s.servable(pack) || !pack.DeviceAttested || pack.DeviceEnrollmentID != string(scope.DeviceID) {
		return "", time.Time{}, ErrPackNotServable
	}
	content, err := s.livePackItems(ctx, pack, scope)
	switch err {
	case nil:
	case errPackRequiresReveal, errPackSealed:
		return "", time.Time{}, ErrPackNotServable
	case errPackMediaUnavailable:
		return "", time.Time{}, store.ErrOfflinePackNotFound
	default:
		return "", time.Time{}, err
	}
	if packPart(content.items, target).MediaID == "" {
		return "", time.Time{}, store.ErrOfflinePackNotFound
	}
	now := s.now()
	expires := now.Add(downloadGrantLifetime)
	if !scope.ExpiresAt.IsZero() && scope.ExpiresAt.Before(expires) {
		expires = scope.ExpiresAt
	}
	if pack.ExpiresAt != nil && pack.ExpiresAt.Before(expires) {
		expires = *pack.ExpiresAt
	}
	expires = expires.UTC().Truncate(time.Millisecond)
	if !expires.After(now) {
		return "", time.Time{}, ErrPackNotServable
	}

	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", time.Time{}, err
	}
	binding := store.OfflinePackDownloadBinding{
		OfflinePackDownloadTarget: target, SessionID: scope.SessionID, ProfileID: scope.ProfileID,
		DeviceID: scope.DeviceID, ManifestRevision: pack.ManifestRevision, RequiresReveal: content.requiresReveal,
	}
	created, err := s.store.CreateOfflinePackDownloadGrant(ctx, sha256.Sum256(secret[:]), binding, content.libraries, now, expires)
	if err != nil {
		return "", time.Time{}, err
	}
	if !created {
		return "", time.Time{}, ErrPackNotServable
	}
	return base64.RawURLEncoding.EncodeToString(secret[:]), expires, nil
}

type downloadAuthorization struct {
	pack    store.OfflinePack
	items   []store.OfflinePackItem
	binding store.OfflinePackDownloadBinding
	hash    [sha256.Size]byte
}

func (h *HTTPHandlers) authorizeDownload(w http.ResponseWriter, r *http.Request, values []string, target store.OfflinePackDownloadTarget) (downloadAuthorization, bool) {
	deny := func(status int, message string) (downloadAuthorization, bool) {
		http.Error(w, message, status)
		return downloadAuthorization{}, false
	}
	if len(values) != 1 || len(values[0]) != base64.RawURLEncoding.EncodedLen(32) || h.auth == nil {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	secret, err := decodeCanonicalRawURL(values[0])
	if err != nil {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	ctx := r.Context()
	hash := sha256.Sum256(secret)
	binding, err := h.svc.store.OfflinePackDownloadGrantBinding(ctx, hash, target, h.svc.now())
	if err != nil {
		return deny(http.StatusInternalServerError, "offline pack unavailable")
	}
	if binding.SessionID == "" {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}

	scope, err := h.auth.Scope(ctx, binding.SessionID)
	if err != nil {
		bound := auth.SessionBinding{SessionID: binding.SessionID, ProfileID: binding.ProfileID, DeviceID: binding.DeviceID}
		if auth.AccessScheduleReasonVisible(err, &bound) {
			w.Header().Set(auth.DenialReasonHeader, auth.DenialReasonAccessScheduleEnded)
			return deny(http.StatusForbidden, "access schedule ended")
		}
		if auth.AccessScheduleEnded(err) || errors.Is(err, store.ErrSessionNotFound) ||
			errors.Is(err, store.ErrSessionExpired) || errors.Is(err, store.ErrSessionProfileMismatch) ||
			errors.Is(err, store.ErrDeviceRevoked) || errors.Is(err, store.ErrDeviceNotFound) ||
			errors.Is(err, store.ErrProfileDisabled) || errors.Is(err, store.ValidationError("profile not found")) {
			return deny(http.StatusUnauthorized, "invalid offline pack grant")
		}
		return deny(http.StatusInternalServerError, "offline pack unavailable")
	}
	if !scope.IsEnrolledDeviceSession() || scope.ProfileID != binding.ProfileID || scope.DeviceID != binding.DeviceID {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	pack, err := h.svc.store.OfflinePackByID(ctx, target.PackID, scope.ProfileID)
	if errors.Is(err, store.ErrOfflinePackNotFound) {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	if err != nil {
		return deny(http.StatusInternalServerError, "offline pack unavailable")
	}
	if !h.svc.servable(pack) || pack.ManifestRevision != binding.ManifestRevision {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	content, err := h.svc.livePackItems(ctx, pack, scope)
	if err != nil {
		return deny(packContentStatus(err))
	}
	binding.RequiresReveal = content.requiresReveal
	return downloadAuthorization{pack: pack, items: content.items, binding: binding, hash: hash}, true
}

func (h *HTTPHandlers) consumeDownload(w http.ResponseWriter, r *http.Request, download downloadAuthorization) bool {
	ctx := r.Context()
	binding := download.binding
	consumed, err := h.svc.store.ConsumeOfflinePackDownloadGrant(ctx, download.hash, binding, h.svc.now())
	if err != nil {
		http.Error(w, "offline pack unavailable", http.StatusInternalServerError)
		return false
	}
	if !consumed {
		http.Error(w, "invalid offline pack grant", http.StatusUnauthorized)
		return false
	}
	// The credential is spent even if audit or the transfer fails. Auditing
	// precedes the first byte and carries only stable actor and pack identifiers.
	if err := h.audit.RecordAudit(ctx, AuditRecord{
		Actor:     AuditActor{Authenticated: true, DeviceID: string(binding.DeviceID), ProfileID: string(binding.ProfileID)},
		Operation: downloadGrantAuditOperation,
		Outcome:   AuditSuccess,
		PackID:    string(binding.PackID),
	}); err != nil {
		http.Error(w, "offline pack unavailable", http.StatusServiceUnavailable)
		return false
	}
	return true
}
