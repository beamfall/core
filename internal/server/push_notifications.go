package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/store"
)

type PushNotificationStore interface {
	NotificationTargets(context.Context, store.ProfileID) ([]store.NotificationTarget, error)
	SendNotification(context.Context, store.SendNotificationRequest) (string, error)
	NotificationByID(context.Context, string, store.ProfileID, store.LibraryFilter) (store.Notification, bool, error)
}

func (s *Server) SetPushNotifications(store PushNotificationStore) {
	s.pushNotifications = store
}

type pushNotificationResponse struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Ref       string `json:"ref"`
	CreatedAt string `json:"createdAt"`
	Read      bool   `json:"read"`
}

func (s *Server) pushNotification(w http.ResponseWriter, r *http.Request) {
	if s.pushNotifications == nil {
		writeError(w, r, http.StatusServiceUnavailable, "push notifications unavailable")
		return
	}
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil || scope.SessionID == "" || scope.ProfileID == "" || scope.APITokenID != "" || scope.APIKeyID != "" {
		writeScopeError(w, r, err, "invalid session")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, r, http.StatusNotFound, "notification not found")
		return
	}
	n, ok, err := s.pushNotifications.NotificationByID(r.Context(), id, scope.ProfileID, scope.LibraryFilter())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "notification unavailable", err)
		return
	}
	if !ok {
		writeError(w, r, http.StatusNotFound, "notification not found")
		return
	}
	writeJSON(w, http.StatusOK, pushNotificationResponse{
		ID:        n.ID,
		Kind:      string(n.Kind),
		Title:     l10n.NotificationSenderTitle(r.Context(), n.SenderKind, n.Title),
		Body:      n.Body,
		Ref:       n.Ref,
		CreatedAt: n.CreatedAt.Format(time.RFC3339),
		Read:      !n.ReadAt.IsZero(),
	})
}

func (s *Server) messagingScope(w http.ResponseWriter, r *http.Request) (auth.Scope, bool) {
	if s.pushNotifications == nil {
		writeError(w, r, http.StatusServiceUnavailable, "messaging unavailable")
		return auth.Scope{}, false
	}
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil || !scope.IsEnrolledDeviceSession() || scope.ProfileID == "" || scope.LibraryFilter().InboxDeviceID == "" {
		writeScopeError(w, r, err, "enrolled device required")
		return auth.Scope{}, false
	}
	return scope, true
}

func (s *Server) notificationTargets(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.messagingScope(w, r)
	if !ok {
		return
	}
	targets, err := s.pushNotifications.NotificationTargets(r.Context(), scope.ProfileID)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "destinations unavailable", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"devices": targets})
}

func (s *Server) sendNotification(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.messagingScope(w, r)
	if !ok {
		return
	}
	defer r.Body.Close()
	var req struct {
		DeviceID       store.DeviceID `json:"deviceId"`
		Title          string         `json:"title"`
		Body           string         `json:"body"`
		EventType      string         `json:"eventType"`
		IdempotencyKey string         `json:"idempotencyKey"`
		TTLSeconds     int            `json:"ttlSeconds"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if decoder.Decode(new(any)) != io.EOF {
		writeError(w, r, http.StatusBadRequest, "expected one notification")
		return
	}
	id, err := s.pushNotifications.SendNotification(r.Context(), store.SendNotificationRequest{
		Source: "device:" + string(scope.DeviceID), SessionID: scope.SessionID, ProfileID: scope.ProfileID,
		DeviceID: req.DeviceID, Title: req.Title, Body: req.Body, EventType: req.EventType, IdempotencyKey: req.IdempotencyKey, TTLSeconds: req.TTLSeconds,
	})
	var invalid store.ValidationError
	switch {
	case errors.Is(err, store.ErrNotificationRateLimit):
		w.Header().Set("Retry-After", "60")
		writeError(w, r, http.StatusTooManyRequests, "notification rate exceeded")
	case errors.As(err, &invalid):
		writeError(w, r, http.StatusBadRequest, string(invalid))
	case err != nil:
		writeErrorCause(w, r, http.StatusInternalServerError, "notification unavailable", err)
	default:
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
	}
}
