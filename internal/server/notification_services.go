package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/reveal"
	"github.com/beamfall/core/internal/store"
)

type notificationServiceStore interface {
	RequestNotificationService(context.Context, [32]byte, store.NotificationService, time.Time) (string, error)
	NotificationServices(context.Context, time.Time) ([]store.NotificationService, error)
	DecideNotificationService(context.Context, store.ProfileID, store.SessionID, string, string) error
	ServiceNotificationSender(context.Context, [32]byte) (store.SendNotificationRequest, error)
	SendNotification(context.Context, store.SendNotificationRequest) (string, error)
}

type notificationServiceRequest struct {
	Name      string          `json:"name"`
	ProfileID store.ProfileID `json:"profileID"`
	DeviceID  store.DeviceID  `json:"deviceID,omitempty"`
	EventType string          `json:"eventType"`
}

type notificationServicePost struct {
	Title          string `json:"title"`
	Body           string `json:"body,omitempty"`
	EventType      string `json:"eventType"`
	IdempotencyKey string `json:"idempotencyKey"`
	TTLSeconds     int    `json:"ttlSeconds,omitempty"`
}

type notificationServiceResult struct {
	ID string `json:"id"`
}

const serviceAdminPath = "/api/console/notification-services"

func (s *Server) registerNotificationServiceRoutes() {
	s.serviceSignupLimit = newFixedWindowLimiter(5, time.Minute, serverRateLimitMaxKeys)
	s.serviceSignupTotal = newFixedWindowLimiter(64, time.Hour, 1)
	s.servicePublishLimit = newFixedWindowLimiter(240, time.Minute, serverRateLimitMaxKeys)
	s.handle(http.MethodGet, serviceAdminPath, reveal.ContentJSON, s.administerNotificationServices)
	s.handle(http.MethodPost, serviceAdminPath, reveal.ContentJSON, s.administerNotificationServices)
}

func serviceJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeDecodeError(w, r, err)
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		writeDecodeError(w, r, err)
		return false
	}
	return true
}

func serviceFailure(w http.ResponseWriter, r *http.Request, err error) {
	var validation store.ValidationError
	switch {
	case errors.Is(err, store.ErrNotificationGrant):
		writeError(w, r, http.StatusForbidden, "notification service not authorized")
	case errors.Is(err, store.ErrNotificationRateLimit), errors.Is(err, store.ErrNotificationCapacity):
		writeError(w, r, http.StatusTooManyRequests, "notification service limit reached")
	case errors.As(err, &validation):
		writeError(w, r, http.StatusBadRequest, "invalid notification service request")
	default:
		writeError(w, r, http.StatusServiceUnavailable, "notification service unavailable")
	}
}

// Only this pair of routes accepts service credentials. All existing
// credential kinds retain their usual authentication and refusal semantics.
var serviceBearer = regexp.MustCompile(`^Bearer bfn_[0-9a-f]{64}$`)

func (s *Server) notificationCredential(w http.ResponseWriter, r *http.Request) ([32]byte, bool) {
	var empty [32]byte
	header := r.Header.Get("Authorization")
	if !serviceBearer.MatchString(header) || len(r.Header.Values("Authorization")) != 1 {
		if _, err := s.auth.ScopeFromRequest(r.Context(), r); err != nil {
			writeScopeError(w, r, err, "invalid credential")
		} else {
			writeError(w, r, http.StatusForbidden, "notification service credential required")
		}
		return empty, false
	}
	if !requestIsHTTPS(r) {
		writeError(w, r, http.StatusForbidden, "notification services require HTTPS")
		return empty, false
	}
	if s.notificationServices == nil {
		serviceFailure(w, r, nil)
		return empty, false
	}
	return sha256.Sum256([]byte(strings.TrimPrefix(header, "Bearer "))), true
}

func (s *Server) v1RequestNotificationService(w http.ResponseWriter, r *http.Request) {
	digest, ok := s.notificationCredential(w, r)
	if !ok {
		return
	}
	var input notificationServiceRequest
	if !s.serviceSignupLimit.allow(requestRemoteIP(r)) {
		serviceFailure(w, r, store.ErrNotificationCapacity)
		return
	}
	if !serviceJSON(w, r, &input) {
		return
	}
	if !s.serviceSignupTotal.allow("signup") {
		serviceFailure(w, r, store.ErrNotificationCapacity)
		return
	}
	id, err := s.notificationServices.RequestNotificationService(r.Context(), digest, store.NotificationService{
		Name: input.Name, ProfileID: input.ProfileID, DeviceID: input.DeviceID, EventType: input.EventType,
	}, time.Now())
	if err != nil {
		serviceFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, notificationServiceResult{ID: id})
}

func (s *Server) v1PublishNotification(w http.ResponseWriter, r *http.Request) {
	digest, ok := s.notificationCredential(w, r)
	if !ok {
		return
	}
	if !s.servicePublishLimit.allow(requestRemoteIP(r)) {
		serviceFailure(w, r, store.ErrNotificationCapacity)
		return
	}
	req, err := s.notificationServices.ServiceNotificationSender(r.Context(), digest)
	if err != nil {
		serviceFailure(w, r, err)
		return
	}
	if actor, _ := r.Context().Value(serviceActorKey{}).(*string); actor != nil {
		*actor = req.Source
	}
	var input notificationServicePost
	if !serviceJSON(w, r, &input) {
		return
	}
	if input.EventType != req.EventType {
		serviceFailure(w, r, store.ErrNotificationGrant)
		return
	}
	req.Title, req.Body = input.Title, input.Body
	req.IdempotencyKey, req.TTLSeconds = input.IdempotencyKey, input.TTLSeconds
	id, err := s.notificationServices.SendNotification(r.Context(), req)
	if err != nil {
		serviceFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, notificationServiceResult{ID: id})
}

func (s *Server) administerNotificationServices(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.Header.Get(auth.CSRFHeader) == "" {
		writeError(w, r, http.StatusForbidden, "missing CSRF header")
		return
	}
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return
	}
	if scope.SessionID == "" || scope.APITokenID != "" || scope.APIKeyID != "" || scope.IntegrationKeyID != "" || scope.SessionKind == store.SessionKindIntegration || scope.DeviceRole != store.DeviceRoleManager || !scope.Admin {
		writeError(w, r, http.StatusForbidden, "admin manager session required")
		return
	}
	if rejectPublicPlainHTTPWebCredentials(w, r) {
		return
	}
	if s.notificationServices == nil {
		serviceFailure(w, r, nil)
		return
	}
	if r.Method == http.MethodGet {
		services, err := s.notificationServices.NotificationServices(r.Context(), time.Now())
		if err != nil {
			serviceFailure(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"services": services})
		return
	}
	var input struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if !serviceJSON(w, r, &input) {
		return
	}
	if err := s.notificationServices.DecideNotificationService(r.Context(), scope.ProfileID, scope.SessionID, input.ID, input.Action); err != nil {
		serviceFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, notificationServiceResult{ID: input.ID})
}
