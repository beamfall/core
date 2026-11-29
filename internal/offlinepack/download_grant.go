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
)

func downloadBinding(id store.OfflinePackID, scope auth.Scope) store.OfflinePackDownloadBinding {
	return store.OfflinePackDownloadBinding{
		PackID: id, SessionID: scope.SessionID, ProfileID: scope.ProfileID,
		DeviceID: scope.DeviceID, Revealed: scope.Revealed,
	}
}

func (s *Service) IssueDownloadGrant(ctx context.Context, scope auth.Scope, id store.OfflinePackID) (string, time.Time, error) {
	if !scope.IsEnrolledDeviceSession() {
		return "", time.Time{}, ErrPackNotServable
	}
	pack, err := s.store.OfflinePackByID(ctx, id, scope.ProfileID)
	if err != nil {
		return "", time.Time{}, err
	}
	if !s.servable(pack) || !pack.DeviceAttested || pack.DeviceEnrollmentID != string(scope.DeviceID) {
		return "", time.Time{}, ErrPackNotServable
	}
	if _, status, _ := s.livePackItems(ctx, pack, scope); status != http.StatusOK {
		return "", time.Time{}, ErrPackNotServable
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
	created, err := s.store.CreateOfflinePackDownloadGrant(ctx, sha256.Sum256(secret[:]), downloadBinding(id, scope), now, expires)
	if err != nil {
		return "", time.Time{}, err
	}
	if !created {
		return "", time.Time{}, ErrPackNotServable
	}
	return base64.RawURLEncoding.EncodeToString(secret[:]), expires, nil
}

func (h *HTTPHandlers) authorizeDownload(r *http.Request, values []string, id store.OfflinePackID) (store.OfflinePack, []store.OfflinePackItem, auth.Scope, [sha256.Size]byte, int, string) {
	deny := func(status int, message string) (store.OfflinePack, []store.OfflinePackItem, auth.Scope, [sha256.Size]byte, int, string) {
		return store.OfflinePack{}, nil, auth.Scope{}, [sha256.Size]byte{}, status, message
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
	sessionID, err := h.svc.store.OfflinePackDownloadGrantSession(ctx, hash, id, h.svc.now())
	if err != nil {
		return deny(http.StatusInternalServerError, "offline pack unavailable")
	}
	if sessionID == "" {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	scope, err := h.auth.Scope(ctx, sessionID)
	if err != nil {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	pack, err := h.svc.store.OfflinePackByID(ctx, id, scope.ProfileID)
	if errors.Is(err, store.ErrOfflinePackNotFound) {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	if err != nil {
		return deny(http.StatusInternalServerError, "offline pack unavailable")
	}
	if !h.svc.servable(pack) || !pack.DeviceAttested || pack.DeviceEnrollmentID != string(scope.DeviceID) {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	items, status, message := h.svc.livePackItems(ctx, pack, scope)
	return pack, items, scope, hash, status, message
}

func (h *HTTPHandlers) consumeDownload(w http.ResponseWriter, r *http.Request, hash [sha256.Size]byte, id store.OfflinePackID, scope auth.Scope) bool {
	ctx := r.Context()
	consumed, err := h.svc.store.ConsumeOfflinePackDownloadGrant(ctx, hash, downloadBinding(id, scope), h.svc.now())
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
		Actor:     AuditActor{Authenticated: true, DeviceID: string(scope.DeviceID), ProfileID: string(scope.ProfileID)},
		Operation: downloadGrantAuditOperation,
		Outcome:   AuditSuccess,
		PackID:    string(id),
	}); err != nil {
		http.Error(w, "offline pack unavailable", http.StatusServiceUnavailable)
		return false
	}
	return true
}
