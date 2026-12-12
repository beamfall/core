package pairing

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// Sign-in recovery for an owner who has lost every working session
// (CORE-1106): a browser renews its session from its device credential, and
// the owner can enroll a new Manager Device with the admin password.

var (
	// ErrSessionRenewRefused means the device credential cannot renew a session.
	ErrSessionRenewRefused = errors.New("session renewal refused")
	// ErrSignInFailed is the single answer to every refused admin-password
	// sign-in, so a caller cannot tell a wrong password from no password or
	// no owner.
	ErrSignInFailed = errors.New("sign-in failed")
)

const (
	renewAttemptAction       = "session.renew"
	adminSignInAttemptAction = "admin.signin"
	// adminSignInGlobalKey is the server-wide admin sign-in lane. Unlike the
	// enroll and setup lanes, the admin password is human-chosen, so
	// distributed guessing across sources must be throttled too. The cost is
	// that a remote guesser can delay the owner's own sign-in; the pairing
	// code paths stay open.
	adminSignInGlobalKey = "global"
)

// Refusal wraps a recovery refusal with the closed-vocabulary reason the
// server notes in its audit record.
type Refusal struct {
	Err    error
	Reason auth.RefusalReason
}

func (r *Refusal) Error() string { return r.Err.Error() }

// Unwrap exposes the outcome error (ErrSessionRenewRefused, ErrSignInFailed
// or ErrThrottled) to errors.Is.
func (r *Refusal) Unwrap() error { return r.Err }

func refuse(err error, reason auth.RefusalReason) error {
	return &Refusal{Err: err, Reason: reason}
}

// RenewRequest carries a browser's device credential cookies. The session
// cookie is not needed: renewal replaces whatever session row the device
// holds.
type RenewRequest struct {
	DeviceID     string
	DeviceSecret string
	RemoteAddr   string
}

// RenewResponse describes the new session. The device secret is unchanged.
type RenewResponse struct {
	DeviceID         string `json:"deviceID"`
	SessionID        string `json:"-"`
	SessionExpiresAt string `json:"sessionExpiresAt"`
	ProfileID        string `json:"profileID"`
	DeviceRole       string `json:"deviceRole"`
}

// RenewSession replaces the session of a device that proves its device
// secret with a new 30-day session on the same Profile. The old session's
// expiry does not matter: the device secret is the long-lived credential. The
// device must still hold its session row, so a device keeps at most one
// session, and revoking the device or terminating its session ends access
// until the browser enrolls again.
func (s *Service) RenewSession(ctx context.Context, req RenewRequest) (RenewResponse, error) {
	deviceID := store.DeviceID(strings.TrimSpace(req.DeviceID))
	if deviceID == "" || req.DeviceSecret == "" {
		// Not a guess, so not counted: a signed-out browser asks on every load.
		return RenewResponse{}, refuse(ErrSessionRenewRefused, auth.RefusalCredentialIncomplete)
	}
	now := s.now()
	key := setupAttemptKey(req.RemoteAddr)
	if _, locked, err := s.store.ReserveAuthAttempt(ctx, renewAttemptAction, []string{key}, now, enrollBackoff); err != nil {
		return RenewResponse{}, err
	} else if !locked.IsZero() {
		return RenewResponse{}, refuse(ErrThrottled, auth.RefusalPairingThrottled)
	}
	fail := func(reason auth.RefusalReason) (RenewResponse, error) {
		return RenewResponse{}, refuse(ErrSessionRenewRefused, reason)
	}
	device, err := s.store.VerifyDeviceSecret(ctx, deviceID, req.DeviceSecret)
	if err != nil {
		return fail(auth.RefusalDeviceSecretInvalid)
	}
	if device.Revoked {
		return fail(auth.RefusalDeviceRevoked)
	}
	sessionID, err := s.generateID("session")
	if err != nil {
		return RenewResponse{}, err
	}
	expiresAt, err := s.sessionExpiry(ctx, now)
	if err != nil {
		return RenewResponse{}, err
	}
	session, err := s.store.RenewDeviceSession(ctx, device.ID, store.SessionID(sessionID), expiresAt)
	switch {
	case errors.Is(err, store.ErrNoDeviceSession):
		return fail(auth.RefusalSessionInvalid)
	case errors.Is(err, store.ErrDeviceRevoked):
		return fail(auth.RefusalDeviceRevoked)
	case errors.Is(err, store.ErrProfileDisabled):
		return fail(auth.RefusalProfileUnavailable)
	case err != nil:
		return RenewResponse{}, err
	}
	_ = s.recordAttemptFor(ctx, renewAttemptAction, key, "", now, true)
	return RenewResponse{
		DeviceID:         string(device.ID),
		SessionID:        string(session.ID),
		SessionExpiresAt: session.ExpiresAt.UTC().Format(time.RFC3339),
		ProfileID:        string(session.ProfileID),
		DeviceRole:       string(device.Role),
	}, nil
}

// AdminSignInRequest signs a browser or native device in with the server
// admin password.
type AdminSignInRequest struct {
	Password          string `json:"password"`
	DeviceName        string `json:"deviceName"`
	DistributionClass string `json:"distributionClass,omitempty"`
	RemoteAddr        string `json:"-"`
	// IsLAN reports a local-network sign-in, which alone captures the
	// server's SPKI pin, exactly as EnrollRequest.IsLAN. The web route leaves
	// it false: browsers do not pin.
	IsLAN bool `json:"-"`
}

// AdminSignIn enrolls a new Manager Device with a 30-day session on the owner
// Profile when the admin password verifies and the sign-in security mode is
// Home. Attempts are throttled on the admin re-auth curve per source and
// server-wide. Every refusal other than a throttle is ErrSignInFailed.
func (s *Service) AdminSignIn(ctx context.Context, req AdminSignInRequest) (EnrollResponse, error) {
	name := strings.TrimSpace(req.DeviceName)
	if name == "" || req.Password == "" {
		return EnrollResponse{}, ErrInvalidRequest
	}
	distributionClass, err := store.NormalizeDeviceDistributionClass(store.DeviceDistributionClass(req.DistributionClass))
	if err != nil {
		return EnrollResponse{}, ErrInvalidRequest
	}
	now := s.now()
	remoteKey := setupAttemptKey(req.RemoteAddr)
	if throttled, err := s.adminSignInThrottled(ctx, remoteKey, now); err != nil {
		return EnrollResponse{}, err
	} else if throttled {
		return EnrollResponse{}, refuse(ErrThrottled, auth.RefusalAdminLocked)
	}
	// deny refuses an attempt CheckAdminPassword has already counted.
	deny := func() (EnrollResponse, error) {
		s.logDenied(ctx, now, store.ActivityAdminLoginDenied)
		return EnrollResponse{}, refuse(ErrSignInFailed, auth.RefusalAdminPasswordRejected)
	}
	// Verify first: it spends the KDF whether or not a password is set, and in
	// Strict mode too, so neither timing nor the counters reveal the mode. The
	// KDF runs inside the process-wide bound, and the attempt is counted on
	// both lanes before it runs, so parallel guesses cannot outrun the lanes.
	stamp, err := s.store.AdminCredentialStamp(ctx)
	if err != nil {
		return EnrollResponse{}, err
	}
	err = auth.CheckAdminPassword(ctx, s.store, auth.AdminPasswordAttempt{
		Action: adminSignInAttemptAction,
		Keys:   []string{remoteKey, adminSignInGlobalKey},
		At:     now,
	}, req.Password)
	switch {
	case errors.Is(err, auth.ErrAdminLocked):
		return EnrollResponse{}, refuse(ErrThrottled, auth.RefusalAdminLocked)
	case errors.Is(err, auth.ErrAdminBusy):
		// No slot: the same answer as a wrong password, not counted.
		s.logDenied(ctx, now, store.ActivityAdminLoginDenied)
		return EnrollResponse{}, refuse(ErrSignInFailed, auth.RefusalAdminLocked)
	case errors.Is(err, store.ErrNoAdminPassword), errors.Is(err, store.ErrAdminPasswordMismatch):
		return deny()
	case err != nil:
		return EnrollResponse{}, err
	}
	deviceID, err := s.generateID("device")
	if err != nil {
		return EnrollResponse{}, err
	}
	sessionID, err := s.generateID("session")
	if err != nil {
		return EnrollResponse{}, err
	}
	deviceSecret, err := s.generateSecret()
	if err != nil {
		return EnrollResponse{}, err
	}
	device := store.Device{
		ID:                store.DeviceID(deviceID),
		Name:              name,
		Role:              store.DeviceRoleManager,
		DistributionClass: distributionClass,
		SecretHash:        store.HashDeviceSecret(deviceSecret),
	}
	// The store reads the mode, the owner and the session/admin timeouts in
	// the enrolling transaction, so a switch to Strict or a timeout change
	// during sign-in cannot be overtaken. Strict mode (CORE-1110), no owner
	// and a disabled owner are refused and counted exactly like a wrong
	// password. Because the admin password just verified, the new session
	// starts with an active Admin Session window (CORE-1157).
	if s.afterAdminPasswordCheck != nil {
		s.afterAdminPasswordCheck()
	}
	session, err := s.store.EnrollAdminSignInDevice(ctx, device, store.SessionID(sessionID), now, stamp)
	switch {
	case errors.Is(err, store.ErrAdminSignInOff), errors.Is(err, store.ErrAdminPasswordMismatch), errors.Is(err, store.ErrNoOwnerProfile), errors.Is(err, store.ErrProfileDisabled):
		return deny()
	case err != nil:
		return EnrollResponse{}, err
	}
	_ = s.recordAttemptFor(ctx, adminSignInAttemptAction, adminSignInGlobalKey, remoteKey, now, true)
	_ = s.store.AppendActivity(ctx, store.ActivityEntry{
		OccurredAt: now.UTC(),
		Action:     store.ActivityEnroll,
		SessionID:  session.ID,
		DeviceID:   device.ID,
		ProfileID:  session.ProfileID,
		TargetType: "device",
		TargetID:   string(device.ID),
	})
	_ = s.store.AppendActivity(ctx, store.ActivityEntry{
		OccurredAt: now.UTC(),
		Action:     store.ActivityAdminLogin,
		SessionID:  session.ID,
		DeviceID:   device.ID,
		ProfileID:  session.ProfileID,
	})
	return EnrollResponse{
		DeviceID:         string(device.ID),
		DeviceSecret:     deviceSecret,
		SessionID:        string(session.ID),
		SessionExpiresAt: session.ExpiresAt.Format(time.RFC3339),
		ProfileID:        string(session.ProfileID),
		DeviceRole:       string(device.Role),
		ServerKeyPin:     s.serverKeyPin(ctx, req.IsLAN),
	}, nil
}

// SignInSecurityMode reports the stored sign-in security mode, so the enroll
// page can hide the admin-password form in Strict mode.
func (s *Service) SignInSecurityMode(ctx context.Context) (store.SignInSecurityMode, error) {
	return s.store.SignInSecurityMode(ctx)
}

func (s *Service) adminSignInThrottled(ctx context.Context, remoteKey string, now time.Time) (bool, error) {
	curve := auth.AdminBackoff()
	for _, key := range []string{remoteKey, adminSignInGlobalKey} {
		until, err := s.store.AuthBackoffUntil(ctx, adminSignInAttemptAction, key, now, curve)
		if err != nil {
			return false, err
		}
		if now.Before(until) {
			return true, nil
		}
	}
	return false, nil
}

// sessionExpiry is the expiry of a sign-in session created or renewed at now,
// from the owner's session-lifetime setting (CORE-2303).
func (s *Service) sessionExpiry(ctx context.Context, now time.Time) (time.Time, error) {
	cfg, err := s.store.ConsoleConfig(ctx)
	if err != nil {
		return time.Time{}, err
	}
	return cfg.SessionExpiry(now), nil
}
