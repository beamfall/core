package pairing

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// issueAttemptAction is the source-address lane for device secret guesses on
// the session issue route. It is separate from renewal so one route's
// failures do not lock the other.
const issueAttemptAction = "session.issue"

// IssueReason is the closed REST refusal vocabulary of the session issue
// route (CORE-3618, C10). Growing it is a client-core-wire change.
type IssueReason string

const (
	IssueReasonInvalidRequest      IssueReason = "INVALID_REQUEST"
	IssueReasonThrottled           IssueReason = "THROTTLED"
	IssueReasonDeviceSecretInvalid IssueReason = "DEVICE_SECRET_INVALID" //nolint:gosec // a reason label, not a credential
	IssueReasonDeviceRevoked       IssueReason = "DEVICE_REVOKED"
	IssueReasonNoDeviceSession     IssueReason = "NO_DEVICE_SESSION"
	IssueReasonSessionReplaced     IssueReason = "SESSION_REPLACED"
	IssueReasonDevicePlayerBound   IssueReason = "DEVICE_PLAYER_BOUND"
	IssueReasonProfileNotFound     IssueReason = "PROFILE_NOT_FOUND"
	IssueReasonProfileDisabled     IssueReason = "PROFILE_DISABLED"
	IssueReasonProfilePINRequired  IssueReason = "PROFILE_PIN_REQUIRED"
	IssueReasonProfilePINIncorrect IssueReason = "PROFILE_PIN_INCORRECT"
	IssueReasonProfilePINThrottled IssueReason = "PROFILE_PIN_THROTTLED"
)

// IssueReasons lists every IssueReason, in the order the wire contract
// publishes them.
func IssueReasons() []IssueReason {
	return []IssueReason{
		IssueReasonInvalidRequest,
		IssueReasonThrottled,
		IssueReasonDeviceSecretInvalid,
		IssueReasonDeviceRevoked,
		IssueReasonNoDeviceSession,
		IssueReasonSessionReplaced,
		IssueReasonDevicePlayerBound,
		IssueReasonProfileNotFound,
		IssueReasonProfileDisabled,
		IssueReasonProfilePINRequired,
		IssueReasonProfilePINIncorrect,
		IssueReasonProfilePINThrottled,
	}
}

// IssueRefusal is a refused session issue. Log is the credential-refusal
// label for the auth refusal metrics, empty when the refusal is not a
// credential failure.
type IssueRefusal struct {
	Reason IssueReason
	Log    auth.RefusalReason
}

func (r *IssueRefusal) Error() string { return "session issue refused: " + string(r.Reason) }

func refuseIssue(reason IssueReason, log auth.RefusalReason) error {
	return &IssueRefusal{Reason: reason, Log: log}
}

// IssueRequest is one call of POST /api/device/session.
type IssueRequest struct {
	DeviceID     string
	DeviceSecret string
	// Replaces is nil when the body had no replaces; a present one must name
	// a session.
	Replaces       *string
	EnterProfileID string
	EnterPIN       string
	// Enter is true when the body carried an enter part, even an empty one.
	Enter      bool
	RemoteAddr string
}

// IssueResponse is the issue route's answer (CORE-3618, C2). It carries the
// same fields at every protocol level.
type IssueResponse struct {
	SessionID        string `json:"sessionID"`
	SessionExpiresAt string `json:"sessionExpiresAt"`
	DeviceID         string `json:"deviceID"`
	DeviceRole       string `json:"deviceRole"`
	ProfileID        string `json:"profileID"`
	OwnerID          string `json:"ownerID"`
	Protocol         int    `json:"protocol"`
	// Replaced lists the sessions the issue deleted, so the caller can end
	// their transcodes. It is not sent.
	Replaced []store.SessionID `json:"-"`
}

// IssueSession issues a new fixed session for a Device that proves its
// secret (CORE-3618, C2). Secret guesses are throttled per source address.
// The store checks the secret, the replaces comparison and, with an enter
// part, the target Profile's entry PIN lane (shared with switchProfile) in
// one transaction, in that order, so a request refused before the PIN check
// (a stale replaces, say) counts no PIN attempt.
func (s *Service) IssueSession(ctx context.Context, req IssueRequest) (IssueResponse, error) {
	deviceID := store.DeviceID(strings.TrimSpace(req.DeviceID))
	if deviceID == "" || req.DeviceSecret == "" {
		return IssueResponse{}, refuseIssue(IssueReasonDeviceSecretInvalid, auth.RefusalCredentialIncomplete)
	}
	enterID := store.ProfileID(strings.TrimSpace(req.EnterProfileID))
	var replaces store.SessionID
	if req.Replaces != nil {
		replaces = store.SessionID(strings.TrimSpace(*req.Replaces))
		if replaces == "" {
			return IssueResponse{}, refuseIssue(IssueReasonInvalidRequest, "")
		}
	}
	if req.Enter && (enterID == "" || replaces == "") {
		return IssueResponse{}, refuseIssue(IssueReasonInvalidRequest, "")
	}
	now := s.now()
	key := setupAttemptKey(req.RemoteAddr)
	// Reserve a failed attempt on the source lane before the secret check, so
	// parallel guesses cannot all pass the throttle before a failure lands. A
	// later success row resets the lane.
	if _, locked, err := s.store.ReserveAuthAttempt(ctx, issueAttemptAction, []string{key}, now, enrollBackoff); err != nil {
		return IssueResponse{}, err
	} else if !locked.IsZero() {
		return IssueResponse{}, refuseIssue(IssueReasonThrottled, auth.RefusalPairingThrottled)
	}
	sessionID, err := s.generateID("session")
	if err != nil {
		return IssueResponse{}, err
	}
	expiresAt, err := s.sessionExpiry(ctx, now)
	if err != nil {
		return IssueResponse{}, err
	}
	issued, err := s.store.IssueDeviceSession(ctx, store.IssueDeviceSessionRequest{
		DeviceID:       deviceID,
		DeviceSecret:   req.DeviceSecret,
		NewID:          store.SessionID(sessionID),
		ExpiresAt:      expiresAt,
		AttemptAt:      now,
		Replaces:       replaces,
		EnterProfileID: enterID,
		EnterPIN:       strings.TrimSpace(req.EnterPIN),
	})
	if err == nil || (isIssueRefusal(err) && !errors.Is(err, store.ErrDeviceSecretInvalid) && !errors.Is(err, store.ErrDeviceRevoked)) {
		// The secret was proven, whatever the store refused after it. A
		// refused secret or a storage failure keeps the reserved failure.
		_ = s.recordAttemptFor(ctx, issueAttemptAction, key, "", now, true)
	}
	if err != nil {
		return IssueResponse{}, issueRefusalFor(err, req.EnterPIN)
	}
	if enterID != "" {
		_ = s.store.AppendActivity(ctx, store.ActivityEntry{
			OccurredAt: now.UTC(),
			Action:     store.ActivityProfileSwitch,
			SessionID:  issued.Session.ID,
			DeviceID:   deviceID,
			ProfileID:  issued.Session.ProfileID,
			TargetType: "profile",
			TargetID:   string(issued.Session.ProfileID),
		})
	}
	return IssueResponse{
		SessionID:        string(issued.Session.ID),
		SessionExpiresAt: issued.Session.ExpiresAt.UTC().Format(time.RFC3339),
		DeviceID:         string(deviceID),
		DeviceRole:       string(issued.DeviceRole),
		ProfileID:        string(issued.Session.ProfileID),
		OwnerID:          string(issued.OwnerID),
		Protocol:         store.DeviceSessionProtocol,
		Replaced:         issued.Replaced,
	}, nil
}

// isIssueRefusal reports whether err is a store refusal issueRefusalFor maps
// to a wire reason, rather than a server failure.
func isIssueRefusal(err error) bool {
	var refusal *IssueRefusal
	return errors.As(issueRefusalFor(err, ""), &refusal)
}

// issueRefusalFor maps a store refusal to its wire reason; any other error is
// a server failure and is returned as is.
func issueRefusalFor(err error, pin string) error {
	var validation store.ValidationError
	switch {
	case errors.Is(err, store.ErrDeviceSecretInvalid):
		return refuseIssue(IssueReasonDeviceSecretInvalid, auth.RefusalDeviceSecretInvalid)
	case errors.Is(err, store.ErrDeviceRevoked):
		return refuseIssue(IssueReasonDeviceRevoked, auth.RefusalDeviceRevoked)
	case errors.Is(err, store.ErrNoDeviceSession):
		return refuseIssue(IssueReasonNoDeviceSession, auth.RefusalSessionInvalid)
	case errors.Is(err, store.ErrSessionReplaced):
		return refuseIssue(IssueReasonSessionReplaced, "")
	case errors.Is(err, store.ErrDevicePlayerBound):
		return refuseIssue(IssueReasonDevicePlayerBound, "")
	case errors.Is(err, store.ErrProfileEntryThrottled), errors.Is(err, store.ErrCredentialKDFBusy):
		return refuseIssue(IssueReasonProfilePINThrottled, "")
	case errors.Is(err, store.ErrProfileDisabled):
		return refuseIssue(IssueReasonProfileDisabled, auth.RefusalProfileUnavailable)
	case errors.Is(err, store.ErrProfileEntryPINMismatch):
		if strings.TrimSpace(pin) == "" {
			return refuseIssue(IssueReasonProfilePINRequired, "")
		}
		return refuseIssue(IssueReasonProfilePINIncorrect, "")
	case errors.As(err, &validation) && string(validation) == "profile not found":
		return refuseIssue(IssueReasonProfileNotFound, "")
	case errors.As(err, &validation):
		return refuseIssue(IssueReasonInvalidRequest, "")
	}
	return err
}
