// Package auth resolves Beamfall sessions into server-side authorization scopes.
package auth

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/beamfall/core/internal/store"
)

// Browser credential cookie names and the CSRF header: the web
// app's device credential lives in HttpOnly cookies and never enters
// JS-readable space. Cookie-authenticated mutating requests must also carry
// the custom header — a cross-site page cannot set it, and SameSite=Strict
// keeps the cookies off cross-site requests in the first place.
const (
	SessionCookie      = "beamfall_session"
	DeviceCookie       = "beamfall_device"
	DeviceSecretCookie = "beamfall_device_secret"
	CSRFHeader         = "X-Beamfall-Csrf"

	// The header form of the device Session credential, for clients that
	// cannot hold cookies.
	SessionHeader      = "X-Beamfall-Session"
	DeviceHeader       = "X-Beamfall-Device"
	DeviceSecretHeader = "X-Beamfall-Device-Secret" // #nosec G101 -- a header name, not a credential.

	// ProfileHeader names the Profile a request was made for (CORE-2923). A
	// browser tab keeps its own idea of the signed-in Profile while every tab
	// shares one session cookie, so after another tab switches Profile the
	// header lets the server refuse a request the tab made for the old one.
	ProfileHeader = "X-Beamfall-Profile"
)

// ErrProfileMismatch is ScopeFromRequest's refusal of a request whose
// ProfileHeader names a Profile other than the one its session is bound to.
var ErrProfileMismatch = errors.New("the session is bound to another profile")

// ProfileMismatch reports whether r names, in ProfileHeader, a Profile other
// than the one scope is bound to. An absent or blank header names none.
func ProfileMismatch(r *http.Request, scope Scope) bool {
	expected := strings.TrimSpace(r.Header.Get(ProfileHeader))
	return expected != "" && store.ProfileID(expected) != scope.ProfileID
}

// Admin Session policy (ADR-0007 §4 — "short-lived re-auth"; ADR-0012 §3 —
// brute-force economics). The ADR pins neither the lifetime nor the lockout
// curve numerically; both are chosen here and flagged as open questions for
// confirmation. The lockout mirrors the
// pairing lane's exponential-backoff curve so admin re-auth is not a separate,
// weaker brute-force surface.
const (
	// adminAttemptAction names the admin re-auth throttle lane.
	adminAttemptAction = "admin.login"
	// adminAttemptWindow forgets failures older than this.
	adminAttemptWindow              = 10 * time.Minute
	integrationSessionTTL           = 24 * time.Hour
	integrationSetupTTL             = store.IntegrationSetupTTL
	integrationFailureFloor         = 75 * time.Millisecond
	integrationAttemptAction        = store.IntegrationAttemptAction
	integrationAttemptPseudonymInfo = "beamfall/integration-attempt-pseudonym/v1"
	integrationIPThrottleInfo       = "beamfall/integration-ip-throttle/v1"
	playerDisplayHandleInfo         = "beamfall/player-display-handle/v1"
)

// adminBackoff is the admin re-auth lane's exponential-backoff curve (ADR-0012
// §3): the lockout grows with consecutive failed re-auths and resets on
// success. Mirrors the pairing lane's curve.
var adminBackoff = store.AuthBackoff{
	Window:       adminAttemptWindow,
	FreeAttempts: 5,
	BaseDelay:    2 * time.Second,
	MaxDelay:     adminAttemptWindow,
}

// AdminBackoff returns the admin re-auth backoff curve, for other lanes that
// check the admin password (admin-password sign-in, CORE-1106).
func AdminBackoff() store.AuthBackoff { return adminBackoff }

// ErrAdminLocked means admin re-auth attempts for this Profile exceeded the
// short-window limit; the caller must back off.
var ErrAdminLocked = errors.New("admin re-auth attempts throttled")

// ErrAdminPassword means the supplied admin password did not verify (or none
// is set). The two cases are deliberately indistinguishable to the network
// caller — no oracle for whether a password exists.
var ErrAdminPassword = errors.New("admin password rejected")

// ErrAccessOutsideSchedule means a managed Profile's session was resolved
// outside its allowed access-schedule time windows.
// Every credential path that builds a Scope refuses here, so enforcement is at
// the single scope-resolution choke point rather than per-surface.
var ErrAccessOutsideSchedule = errors.New("profile access not allowed at this time")

// ErrIntegrationAuthentication is the single network-facing failure class for
// every integration sign-in refusal, including lockout.
var ErrIntegrationAuthentication = errors.New("integration authentication rejected")

// IntegrationSetupName is the sign-in name of the bounded admin setup
// session, which checks the admin password instead of a Profile PIN.
const IntegrationSetupName = "admin"

// ErrIntegrationSetupScopeRequested reports a caller that asked for the
// server-assigned setup scope.
var ErrIntegrationSetupScopeRequested = errors.New("integration setup scope is server-assigned")

var integrationBackoff = store.AuthBackoff{
	Window: 10 * time.Minute, FreeAttempts: 5, BaseDelay: 2 * time.Second, MaxDelay: 10 * time.Minute,
}

// Scope is the authorization context used by read paths.
type Scope struct {
	// APITokenID is set when the request authenticated with an admin API
	// token instead of a session; every session field below
	// is then empty. Token scopes are ops-class: manager role,
	// hidden-world visibility, no Profile.
	APITokenID string
	// APITokenName is the admin API token's operator-given name, carried for
	// audit attribution (CORE-4044); empty unless APITokenID is set.
	APITokenName string
	// APITokenAccess is the admin API token's tier (CORE-2095); empty unless
	// APITokenID is set. The GraphQL dispatcher bounds admin fields by it.
	APITokenAccess store.APITokenAccess
	// APIKeyID is set when the request authenticated with a scoped developer
	// API key (ADR-0040 §2.2, Bearer bfk_…) instead of a session or admin
	// token. APIScopes then carries the key's closed-vocabulary scope set;
	// per-route enforcement checks it via HasAPIScope. A scoped key may be
	// Profile-bound (ProfileID set, LibraryIDs/Certification resolved from
	// that Profile so the Reveal contract filters reads exactly as for a
	// session) or admin-scoped (no Profile, manager-class). Like the admin
	// token, a scoped key is never a standing Reveal — Revealed stays false,
	// so restricted content never reaches a key that cannot Reveal it.
	APIKeyID  string
	APIScopes []store.APIScope
	// IntegrationKeyID is set when a compatibility request authenticated with
	// a durable integration key (ADR-0171 §2.4) instead of an integration
	// Session; SessionID is then empty and SessionKind is still integration,
	// so every native surface that refuses integration bearers refuses it too.
	IntegrationKeyID string
	// GuestLinkID is set only for a guest playing through a guest link
	// (CORE-5112); no Device, Profile or auth session stands behind the scope.
	GuestLinkID       string
	SessionID         store.SessionID
	SessionKind       store.SessionKind
	IntegrationScopes []store.IntegrationScope
	DeviceID          store.DeviceID
	DeviceRole        store.DeviceRole
	// EnrolledDeviceRole is the role the Device was enrolled with. It differs
	// from DeviceRole only for a player-bound Device (ADR-0240), whose effective
	// role is viewer; build provenance still checks the enrolled role.
	EnrolledDeviceRole store.DeviceRole
	DistributionClass  store.DeviceDistributionClass
	ProfileID          store.ProfileID
	// OwnerID is the resolved Profile's immutable owner ID (CORE-3618, C1):
	// unlike a Profile ID it names one Profile for all time, so work admitted
	// for this scope can be tied to that Profile across a deletion.
	OwnerID store.ProfileOwnerID
	// SessionFixed marks a session issued by the device session route whose
	// Profile never changes (CORE-3618, C3); switchProfile refuses it.
	SessionFixed bool
	// AmbientPosture marks a request-local read for the Ambient posture
	// (CORE-2988): it reads as a shared screen, so a private Collection
	// shows only when shared to Ambient. Never persisted.
	AmbientPosture bool
	Profile        store.ProfileKind
	Revealed       bool
	// Admin is true when the session currently holds an Admin Session:
	// an adult Profile whose session was re-authenticated with
	// the server admin password within the short-lived window. It gates the
	// Console operation class, orthogonal to DeviceRole. A managed Profile, a
	// session whose admin window lapsed, and an API token are never admin.
	Admin bool
	// AdminUntil is the server-side expiry for the current Admin Session. It is
	// populated only for an active Admin Session so the Console can render and
	// client-expire the same short window the server enforces.
	AdminUntil time.Time
	ExpiresAt  time.Time
	LibraryIDs []store.LibraryID
	// AllLibraries marks this scope as the deliberate "all Libraries" grant —
	// the ops-class admin token and admin-scoped (non-Profile) key, whose empty
	// LibraryIDs legitimately means every Library. It flows into the
	// LibraryFilter sentinel so the store can tell this case apart from a
	// zero-grant Profile session (whose empty LibraryIDs must fail CLOSED).
	// Profile-bound scopes never set it; their visibility is exactly their
	// LibraryIDs grant.
	AllLibraries bool
	// Certification carries the Profile's resolved certification ceilings
	// into every read path's LibraryFilter.
	Certification []store.CertificationConstraint
	// GrantedMediaIDs lists the media items this managed Profile has active
	// AccessGrants for. Populated at scope resolution
	// time for managed Profiles; nil for adults and non-Profile scopes.
	GrantedMediaIDs []store.MediaID
	// DeviceSurface is the persisted client surface of the enrolled Device.
	DeviceSurface store.DeviceSurface
	// These fields carry the Device's durable player binding. The generation
	// stays with the Device after unbinding (ADR-0240 D2).
	PlayerProfileID         store.ProfileID
	PlayerDisplayName       string
	PlayerBindingGeneration int
	// WalkUpEnabled mirrors the Player Profile's walk-up browsing policy (ADR-0240 D7).
	WalkUpEnabled bool
	// ClientCapabilities holds the client capabilities declared for the current
	// connection (from its compatibility contract).
	ClientCapabilities []string
}

type clientCapabilitiesContextKey struct{}

// WithClientCapabilities attaches the connection's declared client capabilities
// to ctx for per-request Scope resolution.
func WithClientCapabilities(ctx context.Context, capabilities []string) context.Context {
	return context.WithValue(ctx, clientCapabilitiesContextKey{}, slices.Clone(capabilities))
}

// ClientCapabilitiesFromContext returns the declared client capabilities
// attached to ctx, if any.
func ClientCapabilitiesFromContext(ctx context.Context) ([]string, bool) {
	caps, ok := ctx.Value(clientCapabilitiesContextKey{}).([]string)
	if !ok {
		return nil, false
	}
	return slices.Clone(caps), true
}

// IsPlayerBound reports whether the Scope belongs to a player-bound Device or
// a Player Profile Session.
func (s Scope) IsPlayerBound() bool {
	return s.PlayerProfileID != "" || s.Profile == store.ProfilePlayer
}

// HasClientCapability reports whether the connection declared capability.
func (s Scope) HasClientCapability(capability string) bool {
	return slices.Contains(s.ClientCapabilities, capability)
}

// Service resolves sessions.
type Service struct {
	store                    *store.Store
	now                      func() time.Time
	integrationAttemptSecret []byte
	integrationIPSecret      []byte
	playerDisplaySecret      []byte
	// agentAccess is the ceiling on admin API token tiers (CORE-4044). The
	// zero value refuses diagnostics and agent tokens, like AgentAccessOff.
	agentAccess AgentAccess
	// beforeAdminGrant, when non-nil, runs in BeginAdminSession after the
	// owner and password checks and before the window is written. Test seam
	// for the ownership-transfer race; nil in production.
	beforeAdminGrant func()
	// beforeModeWrite, when non-nil, runs in ChangeSignInSecurityMode after
	// the owner and password checks and before the mode is written. Test
	// seam for the ownership-transfer race; nil in production.
	beforeModeWrite func()
}

// NewService creates an auth service.
func NewService(st *store.Store) *Service {
	return NewServiceWithClock(st, time.Now)
}

// NewServiceWithClock creates an auth service with an injectable clock for tests.
func NewServiceWithClock(st *store.Store, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	return &Service{
		store: st, now: now, integrationAttemptSecret: secret,
		integrationIPSecret: deriveIntegrationAttemptSecret(secret, integrationIPThrottleInfo),
		playerDisplaySecret: deriveIntegrationAttemptSecret(secret, playerDisplayHandleInfo),
	}
}

// SetAgentAccess sets the ceiling on admin API token tiers (CORE-4044).
// Called once at wiring time from configuration; never from the API.
func (s *Service) SetAgentAccess(access AgentAccess) {
	s.agentAccess = access
}

// AgentAccess returns the configured ceiling on admin API token tiers.
func (s *Service) AgentAccess() AgentAccess {
	if s.agentAccess == "" {
		return AgentAccessOff
	}
	return s.agentAccess
}

// SetIntegrationAttemptSecret binds unknown-name security-event targets and IP
// throttle keys to distinct HKDF keys derived from a durable server root.
// Called at wiring time. An empty root leaves both keys intact.
func (s *Service) SetIntegrationAttemptSecret(secret []byte) {
	if len(secret) == 0 {
		return
	}
	s.integrationAttemptSecret = deriveIntegrationAttemptSecret(secret, integrationAttemptPseudonymInfo)
	s.integrationIPSecret = deriveIntegrationAttemptSecret(secret, integrationIPThrottleInfo)
	s.playerDisplaySecret = deriveIntegrationAttemptSecret(secret, playerDisplayHandleInfo)
}

// PlayerDisplayHandle derives an opaque, stable handle for a player-bound
// Device ID using the server's HMAC key (ADR-0240 D9).
func (s *Service) PlayerDisplayHandle(deviceID store.DeviceID) string {
	if deviceID == "" {
		return ""
	}
	mac := hmac.New(sha256.New, s.playerDisplaySecret)
	mac.Write([]byte("player-display:"))
	mac.Write([]byte(deviceID))
	return hex.EncodeToString(mac.Sum(nil))
}

// PlayerProfilePlaybackFilter builds the PlaybackFilter for a Player Profile
// from its stored Library access list and certification ceilings, with Revealed
// always false (ADR-0240 D1, D4).
func (s *Service) PlayerProfilePlaybackFilter(ctx context.Context, profileID store.ProfileID) (store.LibraryFilter, error) {
	if s == nil || s.store == nil {
		return store.LibraryFilter{}, errors.New("auth store unavailable")
	}
	profile, err := s.store.Profile(ctx, profileID)
	if err != nil {
		return store.LibraryFilter{}, err
	}
	if profile.Disabled {
		return store.LibraryFilter{}, store.ErrProfileDisabled
	}
	if profile.Kind != store.ProfilePlayer {
		return store.LibraryFilter{}, store.ValidationError("target profile must be kind player")
	}
	playerScope := Scope{
		ProfileID:     profile.ID,
		Profile:       profile.Kind,
		Revealed:      false,
		LibraryIDs:    profile.Library,
		Certification: s.CertificationConstraints(profile.CertificationCeilings),
	}
	return playerScope.PlaybackFilter(), nil
}

func deriveIntegrationAttemptSecret(secret []byte, info string) []byte {
	derived, err := hkdf.Key(sha256.New, secret, nil, info, 32)
	if err != nil {
		panic(err)
	}
	return derived
}

// SetCertificationScales wires the activated plugins' ordered certification
// scales (plugin ID → values, low→high). Called once at wiring time.
func (s *Service) SetCertificationScales(scales map[string][]string) {
	s.store.SetCertificationScales(scales)
}

// CertificationConstraints resolves a Profile's ceilings against the active plugin scales.
func (s *Service) CertificationConstraints(ceilings []store.ProfileCertificationCeiling) []store.CertificationConstraint {
	return s.store.CertificationConstraints(ceilings)
}

// AddToQueue checks the authenticated scope again in the queue write transaction.
func (s *Service) AddToQueue(ctx context.Context, scope Scope, expectedProfileID store.ProfileID, mediaID store.MediaID, position *int, filter store.LibraryFilter) (store.QueueAddResult, error) {
	return s.store.QueueAddForProfile(ctx, scope.ProfileID, scope.SessionID, expectedProfileID, mediaID, position, filter, s.now, s.CertificationConstraints)
}

// QueueWriteAuthorization supplies policy for writes that target queue Media.
func (s *Service) QueueWriteAuthorization(scope Scope, expected store.ProfileID, filter store.LibraryFilter) store.QueueWriteAuthorization {
	return store.QueueWriteAuthorization{
		ProfileID: scope.ProfileID, SessionID: scope.SessionID, ExpectedProfileID: expected,
		Filter: filter, Now: s.now, ResolveCertification: s.CertificationConstraints,
	}
}

// errPartyGuestCredential refuses a party guest token (bfg_) presented as any
// other credential: it authenticates only the guest party routes, which read it
// from their own header.
var errPartyGuestCredential = errors.New("party guest token is not an API credential")

// ScopeFromRequest resolves HTTP credentials into a Scope. A Bearer credential
// wins when present — a scoped developer key (ADR-0040, bfk_ prefix) routes to
// the scoped-key path, anything else to the admin API token; then
// the X-Beamfall-* headers; then the browser cookie credential.
//
// Every resolution checks ProfileHeader, so a handler that resolves the scope
// again after a wrapper checked it still never acts for a Profile the request
// was not made for (CORE-2923): a mismatch is ErrProfileMismatch.
func (s *Service) ScopeFromRequest(ctx context.Context, r *http.Request) (Scope, error) {
	scope, err := s.scopeFromCredential(ctx, r)
	if err == nil && ProfileMismatch(r, scope) {
		return Scope{}, ErrProfileMismatch
	}
	if err == nil {
		noteResolvedScope(ctx, scope)
	}
	return scope, err
}

func (s *Service) scopeFromCredential(ctx context.Context, r *http.Request) (Scope, error) {
	if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		token := strings.TrimSpace(bearer)
		if isGuestCredential(token) {
			noteCredentialRefusal(ctx, RefusalAPITokenInvalid)
			return Scope{}, errGuestCredential
		}
		if strings.HasPrefix(token, store.PartyGuestTokenPrefix) {
			noteCredentialRefusal(ctx, RefusalAPITokenInvalid)
			return Scope{}, errPartyGuestCredential
		}
		if strings.HasPrefix(token, store.ScopedKeyPrefix) {
			return s.ScopeFromScopedKey(ctx, token)
		}
		return s.ScopeFromAPIToken(ctx, token)
	}
	sessionID := store.SessionID(r.Header.Get(SessionHeader))
	if sessionID == "" {
		return s.scopeFromCookies(ctx, r)
	}
	if strings.HasPrefix(string(sessionID), store.PartyGuestTokenPrefix) {
		return Scope{}, errPartyGuestCredential
	}
	deviceID := store.DeviceID(r.Header.Get(DeviceHeader))
	deviceSecret := r.Header.Get(DeviceSecretHeader)
	return s.ScopeWithDeviceCredential(ctx, sessionID, deviceID, deviceSecret)
}

// scopeFromCookies resolves the browser cookie credential. Mutating requests
// must carry the CSRF header: cookies travel automatically, so SameSite=Strict
// plus a custom header (which forces a same-origin script) is the CSRF
// defense per ADR-0012 §5.
func (s *Service) scopeFromCookies(ctx context.Context, r *http.Request) (Scope, error) {
	session, err := r.Cookie(SessionCookie)
	if err != nil {
		return Scope{}, errors.New("session credential is required")
	}
	device, err := r.Cookie(DeviceCookie)
	if err != nil {
		noteCredentialRefusal(ctx, RefusalCredentialIncomplete)
		return Scope{}, errors.New("device credential is required")
	}
	secret, err := r.Cookie(DeviceSecretCookie)
	if err != nil {
		noteCredentialRefusal(ctx, RefusalCredentialIncomplete)
		return Scope{}, errors.New("device credential is required")
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
	default:
		if r.Header.Get(CSRFHeader) == "" {
			noteCredentialRefusal(ctx, RefusalCSRFMissing)
			return Scope{}, errors.New("missing CSRF header on cookie-authenticated request")
		}
	}
	return s.ScopeWithDeviceCredential(ctx, store.SessionID(session.Value), store.DeviceID(device.Value), secret.Value)
}

// ScopeFromAPIToken resolves an admin API token into its ops-class Scope:
// manager role for the ops surface, Revealed always false (the Reveal
// contract is per-session and PIN-gated — a standing credential is never a
// standing reveal), no Profile, no Library grants beyond the hidden world.
func (s *Service) ScopeFromAPIToken(ctx context.Context, token string) (Scope, error) {
	if isGuestCredential(token) {
		noteCredentialRefusal(ctx, RefusalAPITokenInvalid)
		return Scope{}, errGuestCredential
	}
	if strings.HasPrefix(token, store.PartyGuestTokenPrefix) {
		noteCredentialRefusal(ctx, RefusalAPITokenInvalid)
		return Scope{}, errPartyGuestCredential
	}
	verified, err := s.store.VerifyAPIToken(ctx, token, s.now())
	if err != nil {
		noteCredentialRefusal(ctx, RefusalAPITokenInvalid)
		return Scope{}, err
	}
	// The token verified; its tier must also be admitted by the server's
	// agent access ceiling (CORE-4044). This is the single resolution point
	// for admin API tokens, so the ceiling holds on every route.
	if !s.AgentAccess().Permits(verified.Access) {
		noteCredentialRefusal(ctx, RefusalAPITokenInvalid)
		return Scope{}, &AgentAccessRefusedError{Tier: verified.Access, Required: RequiredAgentAccess(verified.Access), TokenID: verified.ID, TokenName: verified.Name}
	}
	return Scope{
		APITokenID:     verified.ID,
		APITokenName:   verified.Name,
		APITokenAccess: verified.Access,
		DeviceRole:     store.DeviceRoleManager,
		AllLibraries:   true, // ops-class token: hidden-world, every Library
	}, nil
}

// ScopeFromScopedKey resolves a scoped developer API key (ADR-0040 §2.2,
// Bearer bfk_…) into a Scope carrying the key's closed-vocabulary scope set.
// Per-route enforcement reads APIScopes via HasAPIScope; this method only
// authenticates the credential and resolves visibility, it does not itself
// reject on scope (a route declares the scope it needs).
//
// A Profile-bound key resolves that Profile and inherits its Library grants and
// certification ceilings, so the Reveal contract filters reads for
// the key exactly as it does for a session of that Profile — a Profile-bound
// key sees only its own Profile's content. Like the admin token
// (ScopeFromAPIToken), a scoped key is never a standing Reveal: Revealed stays
// false, so restricted content never reaches a caller who cannot Reveal it. An
// admin-scoped key (no Profile binding) is manager-class with no Library
// restriction, mirroring the admin token's ops-class visibility.
func (s *Service) ScopeFromScopedKey(ctx context.Context, key string) (Scope, error) {
	verified, err := s.store.VerifyScopedAPIKey(ctx, key, s.now())
	if err != nil {
		noteCredentialRefusal(ctx, RefusalScopedKeyInvalid)
		return Scope{}, err
	}
	return s.scopeFromVerifiedKey(ctx, verified)
}

// ScopeFromScopedKeyID re-resolves the Scope of the scoped key with this id,
// for a short-lived credential minted from that key (a backup upload grant,
// CORE-4186). A key revoked since, or a Profile disabled or outside its access
// schedule, is refused exactly as a presented key would be.
func (s *Service) ScopeFromScopedKeyID(ctx context.Context, id string) (Scope, error) {
	verified, err := s.store.ActiveScopedAPIKey(ctx, id)
	if err != nil {
		noteCredentialRefusal(ctx, RefusalScopedKeyInvalid)
		return Scope{}, err
	}
	scope, err := s.scopeFromVerifiedKey(ctx, verified)
	if err == nil {
		noteResolvedScope(ctx, scope)
	}
	return scope, err
}

func (s *Service) scopeFromVerifiedKey(ctx context.Context, verified store.ScopedAPIKey) (Scope, error) {
	scope := Scope{
		APIKeyID:   verified.ID,
		APIScopes:  verified.Scopes,
		DeviceRole: store.DeviceRoleManager,
	}
	if verified.ProfileID == "" {
		// Admin-scoped key (no Profile binding): manager-class, every Library —
		// mirrors the ops-class admin token's hidden-world visibility.
		scope.AllLibraries = true
		return scope, nil
	}
	profile, err := s.store.Profile(ctx, verified.ProfileID)
	if err != nil {
		noteLookupRefusal(ctx, RefusalProfileUnavailable, err)
		return Scope{}, err
	}
	if profile.Disabled {
		noteCredentialRefusal(ctx, RefusalProfileUnavailable)
		return Scope{}, store.ErrProfileDisabled
	}
	if err := s.enforceProfileAccessSchedule(ctx, profile, ""); err != nil {
		noteCredentialRefusal(ctx, RefusalOutsideSchedule)
		return Scope{}, err
	}
	scope.DeviceRole = ""
	scope.ProfileID = profile.ID
	scope.OwnerID = profile.OwnerID
	scope.Profile = profile.Kind
	scope.LibraryIDs = profile.Library
	scope.Certification = s.CertificationConstraints(profile.CertificationCeilings)
	if profile.Kind == store.ProfileManaged {
		scope.GrantedMediaIDs, _ = s.store.GrantedMediaIDsForProfile(ctx, profile.ID)
	}
	return scope, nil
}

var errDevicePlayerBinding = errors.New("session profile does not match device player binding")

// ReauthorizeProfileScope rebuilds a Profile-bound scope's authorization from
// profile, that Profile's current record, so a policy change after the scope
// was resolved applies to what a long-running holder (an Offline Pack build)
// still reads. A disabled Profile, or a managed one outside its access
// schedule, is refused; the Library grants, certification ceilings and access
// grants are re-derived as a session of the Profile would resolve them, and
// Reveal and admin authority can only narrow. The Device must remain enrolled.
// A captured Reveal requires a live, revealed session still bound to the
// same Profile and Device.
func (s *Service) ReauthorizeProfileScope(ctx context.Context, scope Scope, profile store.Profile) (Scope, error) {
	if scope.ProfileID == "" || profile.ID != scope.ProfileID {
		return Scope{}, errors.New("profile does not match the scope")
	}
	if profile.Disabled {
		return Scope{}, store.ErrProfileDisabled
	}
	device, err := s.store.Device(ctx, scope.DeviceID)
	if err != nil {
		return Scope{}, err
	}
	if device.Revoked {
		return Scope{}, store.ErrDeviceRevoked
	}
	// ADR-0240 ends the Device's sessions when its binding changes. A
	// long-running scope can outlive those sessions, including on unbind.
	if device.PlayerBindingGeneration != scope.PlayerBindingGeneration ||
		(device.PlayerProfileID != "" && profile.ID != device.PlayerProfileID) {
		return Scope{}, errDevicePlayerBinding
	}
	if err := s.enforceProfileAccessSchedule(ctx, profile, scope.SessionID); err != nil {
		return Scope{}, err
	}
	scope.Profile = profile.Kind
	if profile.Kind == store.ProfilePlayer {
		scope.WalkUpEnabled = profile.WalkUpEnabled
	}
	if profile.Kind != store.ProfileAdult {
		scope.Revealed = false
		scope.Admin = false
		scope.AdminUntil = time.Time{}
	} else if scope.Revealed {
		live, err := s.Scope(ctx, scope.SessionID)
		scope.Revealed = err == nil && live.ProfileID == profile.ID && live.DeviceID == scope.DeviceID && live.Revealed
		if scope.Revealed {
			scope.ExpiresAt = live.ExpiresAt
		}
	}
	if !scope.AllLibraries {
		scope.LibraryIDs = append([]store.LibraryID(nil), profile.Library...)
	}
	scope.Certification = s.CertificationConstraints(profile.CertificationCeilings)
	scope.GrantedMediaIDs = nil
	if profile.Kind == store.ProfileManaged {
		scope.GrantedMediaIDs, _ = s.store.GrantedMediaIDsForProfile(ctx, profile.ID)
	}
	return scope, nil
}

// HasAPIScope reports whether a scoped-key Scope carries the given API scope.
// It is false for any non-scoped-key Scope (a session or admin token carries no
// APIScopes), so a route that gates on an API scope rejects credentials that are
// not scoped keys at all — the scope vocabulary is the developer-key surface.
func (s Scope) HasAPIScope(scope store.APIScope) bool {
	for _, have := range s.APIScopes {
		if have == scope {
			return true
		}
	}
	return false
}

// IsScopedKey reports whether the Scope was authenticated by a scoped developer
// API key. Per-route enforcement applies the API-scope check only to scoped-key
// callers; a session- or admin-token-authenticated request keeps its existing
// authorization path untouched.
func (s Scope) IsScopedKey() bool {
	return s.APIKeyID != ""
}

// IsEnrolledDeviceSession reports whether the Scope was authenticated by an
// enrolled device Session: the credential a client app holds after pairing.
// Scoped developer keys, admin API tokens and integration Sessions are not
// enrolled device Sessions.
func (s Scope) IsEnrolledDeviceSession() bool {
	return s.SessionID != "" && s.SessionKind == store.SessionKindEnrolled &&
		s.APIKeyID == "" && s.APITokenID == ""
}

// Scope resolves a session identifier into a Scope.
func (s *Service) Scope(ctx context.Context, sessionID store.SessionID) (Scope, error) {
	return s.scope(ctx, sessionID, "", "")
}

// ScopeWithDeviceCredential resolves a session and verifies the device credential.
func (s *Service) ScopeWithDeviceCredential(ctx context.Context, sessionID store.SessionID, deviceID store.DeviceID, deviceSecret string) (Scope, error) {
	if deviceID == "" || deviceSecret == "" {
		noteCredentialRefusal(ctx, RefusalCredentialIncomplete)
		return Scope{}, errors.New("device credential is required")
	}
	return s.scope(ctx, sessionID, deviceID, deviceSecret)
}

func (s *Service) scope(ctx context.Context, sessionID store.SessionID, credentialDeviceID store.DeviceID, deviceSecret string) (Scope, error) {
	if isGuestCredential(string(sessionID)) {
		noteCredentialRefusal(ctx, RefusalSessionInvalid)
		return Scope{}, errGuestCredential
	}
	now := s.now()
	authCtx, err := s.store.SessionAuthContext(ctx, sessionID)
	if err != nil {
		noteLookupRefusal(ctx, RefusalSessionInvalid, err)
		return Scope{}, err
	}
	session := authCtx.Session
	// A zero ExpiresAt (NULL expires_at_ms) is expired, never "no expiry": every
	// real enrolment records one, so only a malformed or legacy row lacks it.
	if session.ExpiresAt.IsZero() || !now.Before(session.ExpiresAt) {
		noteCredentialRefusal(ctx, RefusalSessionExpired)
		return Scope{}, store.ErrSessionExpired
	}
	if session.Kind != store.SessionKindEnrolled {
		noteCredentialRefusal(ctx, RefusalIntegrationRestricted)
		return Scope{}, errors.New("integration session is restricted to compat routes")
	}
	if !authCtx.HasDevice {
		noteLookupRefusal(ctx, RefusalDeviceRevoked, store.ErrDeviceNotFound)
		return Scope{}, store.ErrDeviceNotFound
	}
	device := authCtx.Device
	if credentialDeviceID != "" {
		if credentialDeviceID != session.DeviceID {
			noteCredentialRefusal(ctx, RefusalDeviceMismatch)
			return Scope{}, errors.New("device credential mismatch")
		}
		if device.SecretHash == "" || deviceSecret == "" ||
			subtle.ConstantTimeCompare([]byte(device.SecretHash), []byte(store.HashDeviceSecret(deviceSecret))) != 1 {
			noteCredentialRefusal(ctx, RefusalDeviceSecretInvalid)
			return Scope{}, errors.New("invalid device credential")
		}
	}
	if device.Revoked {
		noteCredentialRefusal(ctx, RefusalDeviceRevoked)
		return Scope{}, store.ErrDeviceRevoked
	}
	if device.PlayerProfileID != "" && session.ProfileID != device.PlayerProfileID {
		noteCredentialRefusal(ctx, RefusalSessionInvalid)
		return Scope{}, store.ErrSessionProfileMismatch
	}
	if !authCtx.HasProfile {
		err := store.ValidationError("profile not found")
		noteLookupRefusal(ctx, RefusalProfileUnavailable, err)
		return Scope{}, err
	}
	profile := authCtx.Profile
	if profile.Disabled {
		noteCredentialRefusal(ctx, RefusalProfileUnavailable)
		return Scope{}, store.ErrProfileDisabled
	}
	// Access-schedule enforcement: a managed Profile
	// is denied a resolved Scope outside its allowed server-local time windows.
	// Additive and fail-open by absence — a Profile with no windows has no
	// schedule and resolves normally; only a managed Profile with windows that
	// exclude the current instant is refused. Evaluated in server-local time to
	// match the Scheduler's server-timezone-at-rest posture.
	// An operation that only raises or reads the session's own extension
	// request skips the gate, so an ended window can still ask for more time.
	if profile.Kind == store.ProfileManaged && !extensionRequestOnly(ctx) {
		if err := s.enforceProfileAccessSchedule(ctx, profile, session.ID); err != nil {
			noteCredentialRefusal(ctx, RefusalOutsideSchedule)
			if errors.Is(err, ErrAccessOutsideSchedule) {
				err = &sessionScheduleRefusal{snapshot: SessionBinding{SessionID: session.ID, ProfileID: profile.ID, DeviceID: session.DeviceID}}
			}
			return Scope{}, err
		}
	}
	revealed := session.Revealed && profile.Kind == store.ProfileAdult
	// Admin authorization: an adult Profile whose admin window
	// is still in the future. PINs never grant admin and managed Profiles have
	// no admin path, so the adult-kind requirement is enforced here exactly as
	// for Reveal — the stored window alone is not sufficient.
	adminUntil := time.Time{}
	if profile.Kind == store.ProfileAdult &&
		!session.AdminUntil.IsZero() && now.Before(session.AdminUntil) {
		adminUntil = session.AdminUntil
	}
	// ACCESS-3: for managed Profiles, resolve the active access
	// grants so cert enforcement can bypass them. Best-effort: an error here
	// does not block login — the scope resolves without grants (fail-safe: the
	// locked ceiling still applies, which is the conservative failure mode).
	var grantedIDs []store.MediaID
	if profile.Kind == store.ProfileManaged {
		grantedIDs, _ = s.store.GrantedMediaIDsForProfile(ctx, profile.ID)
	}
	var clientCaps []string
	if caps, ok := ClientCapabilitiesFromContext(ctx); ok {
		clientCaps = caps
	}
	// ADR-0240: a player-bound Device or Player Profile Session acts as a viewer
	// whatever role the Device stored; the stored role is kept for unbinding.
	role := device.Role
	if device.PlayerProfileID != "" || profile.Kind == store.ProfilePlayer {
		role = store.DeviceRoleViewer
		adminUntil = time.Time{}
	}
	if credentialDeviceID != "" {
		err = s.store.DeviceConnection(ctx, device.ID, now)
	} else {
		err = s.store.CheckDeviceExpiry(ctx, device.ID, now)
	}
	if err != nil {
		if errors.Is(err, store.ErrDeviceRevoked) {
			noteCredentialRefusal(ctx, RefusalDeviceRevoked)
		}
		return Scope{}, err
	}
	return Scope{
		SessionID:               session.ID,
		SessionKind:             session.Kind,
		DeviceID:                session.DeviceID,
		DeviceRole:              role,
		EnrolledDeviceRole:      device.Role,
		DistributionClass:       device.DistributionClass,
		DeviceSurface:           device.Surface,
		PlayerProfileID:         device.PlayerProfileID,
		PlayerDisplayName:       device.PlayerDisplayName,
		PlayerBindingGeneration: device.PlayerBindingGeneration,
		WalkUpEnabled:           profile.WalkUpEnabled,
		ClientCapabilities:      clientCaps,
		ProfileID:               profile.ID,
		OwnerID:                 profile.OwnerID,
		SessionFixed:            session.ProfileFixed,
		Profile:                 profile.Kind,
		Revealed:                revealed,
		Admin:                   !adminUntil.IsZero(),
		AdminUntil:              adminUntil,
		ExpiresAt:               session.ExpiresAt,
		LibraryIDs:              profile.Library,
		Certification:           s.CertificationConstraints(profile.CertificationCeilings),
		GrantedMediaIDs:         grantedIDs,
	}, nil
}

func (s *Service) enforceProfileAccessSchedule(ctx context.Context, profile store.Profile, sessionID store.SessionID) error {
	if profile.Kind != store.ProfileManaged {
		return nil
	}
	at := s.now()
	windows, err := s.store.ProfileAccessWindows(ctx, profile.ID)
	if err != nil {
		return err
	}
	if store.AllowedAt(windows, at.Local()) {
		return nil
	}
	if sessionID == "" {
		return ErrAccessOutsideSchedule
	}
	// Extension hook: an approved, unexpired grant is
	// scoped to one session. Scoped keys have no session ID, so they fail closed
	// outside schedule and never inherit an extension grant.
	granted, err := s.store.ActiveExtensionGrant(ctx, profile.ID, sessionID, at)
	if err != nil {
		return err
	}
	if !granted {
		return ErrAccessOutsideSchedule
	}
	return nil
}

// IntegrationSession is the bearer returned only by the compat
// AuthenticateByName surface.
type IntegrationSession struct {
	Token     string
	ProfileID store.ProfileID
	// ProfileName is the signed-in Profile's display name.
	ProfileName string
	ExpiresAt   time.Time
	// Setup marks the bounded admin setup session, which also carries the
	// server-assigned store.IntegrationScopeSetup.
	Setup bool
}

// AuthenticateIntegrationByName authenticates a Profile entry credential, or
// the bounded "admin" setup credential, and mints a non-renewable integration
// Session. clientIP is the canonical address resolved by the integration's
// trust policy. Every refusal uses one error and a common minimum timing class.
func (s *Service) AuthenticateIntegrationByName(ctx context.Context, name, credential, clientIP string, scopes []store.IntegrationScope) (IntegrationSession, error) {
	started := time.Now()
	if slices.Contains(scopes, store.IntegrationScopeSetup) {
		// The setup scope is server-assigned to the admin sign-in only.
		return IntegrationSession{}, ErrIntegrationSetupScopeRequested
	}
	name = strings.TrimSpace(name)
	profile, profileErr := s.store.ProfileByName(ctx, name)
	setup := strings.EqualFold(name, IntegrationSetupName)
	if setup {
		profile, profileErr = s.store.OwnerProfile(ctx)
	}
	attemptKey := s.integrationAttemptKey(name, profile, profileErr, setup)
	keys := []string{attemptKey, s.integrationIPAttemptKey(clientIP)}
	var reservation store.AuthAttemptReservation
	var lockedUntil time.Time
	credentialErr := ErrIntegrationAuthentication
	err := withAdminKDFSlot(ctx, func() error {
		var reserveErr error
		reservation, lockedUntil, reserveErr = s.store.ReserveAuthAttempt(ctx, integrationAttemptAction, keys, s.now().UTC(), integrationBackoff)
		// Refusals without a usable verifier spend the same Argon2id cost as a
		// real check, within the same KDF slot.
		if reserveErr != nil || !lockedUntil.IsZero() || profileErr != nil {
			store.CheckCredentialDecoy(ctx, credential)
		} else {
			credentialErr = s.verifyIntegrationCredential(ctx, profile.ID, credential, setup)
		}
		return reserveErr
	})
	if err != nil {
		if errors.Is(err, ErrAdminBusy) {
			s.auditIntegrationAttempt(ctx, profile, profileErr, attemptKey, false)
			NoteRefusal(ctx, refusalOperationIntegrationSignIn, RefusalIntegrationRejected, true)
		}
		return IntegrationSession{}, s.integrationFailure(started)
	}
	if !lockedUntil.IsZero() {
		s.auditIntegrationAttempt(ctx, profile, profileErr, attemptKey, false)
		NoteRefusal(ctx, refusalOperationIntegrationSignIn, RefusalIntegrationLocked, true)
		return IntegrationSession{}, s.integrationFailure(started)
	}

	if profileErr != nil || credentialErr != nil ||
		(!setup && (!profile.IntegrationSignIn || profile.Disabled || profile.Kind != store.ProfileAdult)) {
		s.auditIntegrationAttempt(ctx, profile, profileErr, attemptKey, false)
		NoteRefusal(ctx, refusalOperationIntegrationSignIn, RefusalIntegrationRejected, true)
		return IntegrationSession{}, s.integrationFailure(started)
	}

	token, err := randomIntegrationToken()
	if err != nil {
		return IntegrationSession{}, s.integrationFailure(started)
	}
	expires := s.now().Add(integrationSessionTTL).UTC()
	if setup {
		// The store caps setup Sessions at the TTL from the reservation.
		expires = reservation.At().Add(integrationSetupTTL).UTC()
		scopes = append(slices.Clone(scopes), store.IntegrationScopeSetup)
	}
	err = s.store.CreateIntegrationSession(ctx, store.Session{
		ID: store.SessionID(token), ProfileID: profile.ID, Kind: store.SessionKindIntegration,
		IntegrationScopes: scopes, ExpiresAt: expires,
	}, !setup, reservation, s.now)
	if err != nil {
		return IntegrationSession{}, s.integrationFailure(started)
	}
	s.auditIntegrationAttempt(ctx, profile, nil, attemptKey, true)
	return IntegrationSession{Token: token, ProfileID: profile.ID, ProfileName: profile.Name, ExpiresAt: expires, Setup: setup}, nil
}

func (s *Service) verifyIntegrationCredential(ctx context.Context, profileID store.ProfileID, credential string, setup bool) error {
	if setup {
		err := verifyAdminPasswordKDF(ctx, s.store, credential)
		if err != nil && !errors.Is(err, store.ErrAdminPasswordMismatch) && !errors.Is(err, store.ErrNoAdminPassword) && !errors.Is(err, store.ErrCredentialKDFBusy) {
			store.CheckCredentialDecoy(ctx, credential)
		}
		return err
	}
	err := s.store.VerifyProfileEntryPIN(ctx, profileID, credential)
	if err != nil && !errors.Is(err, store.ErrCredentialKDFBusy) && (errors.Is(err, store.ErrMalformedProfileEntryPIN) || !errors.Is(err, store.ErrProfileEntryPINMismatch)) {
		store.CheckCredentialDecoy(ctx, credential)
	}
	return err
}

func randomIntegrationToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func (s *Service) integrationAttemptKey(name string, profile store.Profile, profileErr error, setup bool) string {
	if profileErr == nil {
		if setup {
			return store.IntegrationSetupAttemptKey(profile.ID)
		}
		return "profile:" + string(profile.ID)
	}
	return "unknown:" + integrationAttemptPseudonym(s.integrationAttemptSecret, strings.ToLower(name))
}

func (s *Service) integrationIPAttemptKey(ip string) string {
	return "ip:" + integrationAttemptPseudonym(s.integrationIPSecret, "ip:"+ip)
}

func integrationAttemptPseudonym(key []byte, value string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) integrationFailure(started time.Time) error {
	if remaining := integrationFailureFloor - time.Since(started); remaining > 0 {
		time.Sleep(remaining)
	}
	return ErrIntegrationAuthentication
}

func (s *Service) auditIntegrationAttempt(ctx context.Context, profile store.Profile, profileErr error, attemptKey string, success bool) {
	action := "integration.login.denied"
	if success {
		action = "integration.login"
	}
	entry := store.ActivityEntry{OccurredAt: s.now().UTC(), Action: action}
	if profileErr == nil {
		entry.ProfileID = profile.ID
	} else {
		entry.TargetType = "security-target"
		entry.TargetID = strings.TrimPrefix(attemptKey, "unknown:")
	}
	// The audit outlives the request: a refusal caused by the request deadline
	// must still be recorded, within a bound of its own.
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), integrationAuditTimeout)
	defer cancel()
	_ = s.store.AppendActivity(auditCtx, entry)
}

// integrationAuditTimeout bounds the detached sign-in audit write.
const integrationAuditTimeout = 5 * time.Second

// IntegrationScope authenticates an integration bearer for one closed compat
// scope. The bearer is either an integration Session or a durable integration
// key (bfj_…, ADR-0171 §2.4); both pass the same scope, Profile and opt-in
// checks. Enrolled sessions and integrations lacking the bit fail closed.
func (s *Service) IntegrationScope(ctx context.Context, token string, required store.IntegrationScope) (Scope, error) {
	var bearer Scope
	if strings.HasPrefix(token, store.CompatKeyPrefix) {
		key, err := s.store.CompatIntegrationKeyByToken(ctx, token)
		if err != nil {
			return Scope{}, err
		}
		bearer = Scope{IntegrationKeyID: key.ID, ProfileID: key.ProfileID, IntegrationScopes: key.Scopes}
	} else {
		session, err := s.integrationSession(ctx, token)
		if err != nil {
			return Scope{}, err
		}
		bearer = Scope{
			SessionID: session.ID, ProfileID: session.ProfileID, IntegrationScopes: session.IntegrationScopes,
			Revealed: session.Revealed, ExpiresAt: session.ExpiresAt,
		}
	}
	if !slices.Contains(bearer.IntegrationScopes, required) {
		return Scope{}, errors.New("integration scope denied")
	}
	profile, err := s.store.Profile(ctx, bearer.ProfileID)
	if err != nil || profile.Disabled || profile.Kind != store.ProfileAdult {
		return Scope{}, errors.New("integration profile unavailable")
	}
	// Opt-out revokes integration sessions and keys, but the check is repeated
	// per request so a bearer that raced the revoke still fails closed
	// (CORE-2683). The bounded admin setup session is the one bearer issued
	// before opt-in; a key never holds the setup scope.
	if !profile.IntegrationSignIn && !slices.Contains(bearer.IntegrationScopes, store.IntegrationScopeSetup) {
		return Scope{}, errors.New("integration profile unavailable")
	}
	if bearer.IntegrationKeyID != "" {
		// Only a request that passed every check records the key's use.
		if err := s.store.TouchCompatIntegrationKey(ctx, bearer.IntegrationKeyID, s.now()); err != nil {
			return Scope{}, err
		}
	}
	bearer.SessionKind = store.SessionKindIntegration
	bearer.ProfileID, bearer.Profile, bearer.LibraryIDs = profile.ID, profile.Kind, profile.Library
	bearer.OwnerID = profile.OwnerID
	bearer.Certification = s.CertificationConstraints(profile.CertificationCeilings)
	return bearer, nil
}

func (s *Service) integrationSession(ctx context.Context, token string) (store.Session, error) {
	session, err := s.store.Session(ctx, store.SessionID(token))
	if err != nil {
		return store.Session{}, err
	}
	if session.Kind != store.SessionKindIntegration || !s.now().Before(session.ExpiresAt) {
		return store.Session{}, errors.New("invalid integration session")
	}
	return session, nil
}

// RevokeIntegrationSession revokes the caller's non-renewable bearer.
func (s *Service) RevokeIntegrationSession(ctx context.Context, token string) error {
	session, err := s.integrationSession(ctx, token)
	if err != nil {
		return err
	}
	if err := s.store.RevokeIntegrationSession(ctx, session.ID, session.ProfileID); err != nil {
		return err
	}
	_ = s.store.AppendActivity(ctx, store.ActivityEntry{
		OccurredAt: s.now().UTC(), Action: "integration.revoke", ProfileID: session.ProfileID,
		TargetType: "session", TargetID: string(session.ID),
	})
	return nil
}

// BeginAdminSession re-authenticates the caller's session with the server
// admin password and, on success, opens the short-lived Admin Session window.
// The session must already resolve to an adult Profile —
// PINs/managed Profiles never grant admin, and a non-adult caller cannot open
// the window even with the right password. Throttled per Profile
// and audited (success and failure) without ever recording the password.
//
// The returned time is the window's end; every Console-op read re-derives
// Scope.Admin from it via scope(), so expiry is immediate. A failed verify and
// a not-set password both return ErrAdminPassword — no presence oracle.
func (s *Service) BeginAdminSession(ctx context.Context, scope Scope, password string) (time.Time, error) {
	if scope.SessionID == "" {
		return time.Time{}, errors.New("session is required")
	}
	now := s.now()
	attemptKey := adminAttemptKey(scope)
	lockedUntil, err := s.store.AuthBackoffUntil(ctx, adminAttemptAction, attemptKey, now, adminBackoff)
	if err != nil {
		return time.Time{}, err
	}
	if now.Before(lockedUntil) {
		NoteRefusal(ctx, refusalOperationAdminSession, RefusalAdminLocked, true)
		return time.Time{}, ErrAdminLocked
	}
	if err := s.verifyAdminReauth(ctx, scope, password, attemptKey, now); err != nil {
		return time.Time{}, err
	}
	until, err := s.adminSessionExpiry(ctx, now)
	if err != nil {
		return time.Time{}, err
	}
	if s.beforeAdminGrant != nil {
		s.beforeAdminGrant()
	}
	// The owner check above may be stale by now (an ownership transfer can
	// commit during the KDF), so the store re-checks it atomically with the
	// write and a lost race is denied like a non-owner.
	granted, err := s.store.GrantAdminWindow(ctx, scope.SessionID, scope.ProfileID, until)
	if err != nil {
		return time.Time{}, err
	}
	if !granted {
		// The failure was counted when the attempt was reserved. The refusal
		// is noted with the same reason as a non-owner (CORE-1087), so the
		// `auth refused` record and counter see it without an ownership oracle.
		s.auditAdmin(ctx, scope, now, store.ActivityAdminLoginDenied)
		NoteRefusal(ctx, refusalOperationAdminSession, RefusalAdminPasswordRejected, true)
		return time.Time{}, ErrAdminPassword
	}
	s.recordAdminAttempt(ctx, attemptKey, now, true)
	s.auditAdmin(ctx, scope, now, store.ActivityAdminLogin)
	return until, nil
}

// OpenAdminSession opens the Admin Session window with the admin password. With
// createFirst set and no admin password on the server, the password is instead
// chosen as the first one (CORE-1132: an owner who finished setup without a
// password has nothing to unlock with); see createFirstAdminPassword. In every
// other case it is BeginAdminSession, so createFirst can never replace a
// password and a server that has one answers exactly as an ordinary unlock.
func (s *Service) OpenAdminSession(ctx context.Context, scope Scope, password string, createFirst bool) (time.Time, error) {
	if createFirst {
		set, err := s.store.AdminPasswordSet(ctx)
		if err != nil {
			return time.Time{}, err
		}
		if !set {
			until, handled, err := s.createFirstAdminPassword(ctx, scope, password)
			if handled || err != nil {
				return until, err
			}
		}
	}
	return s.BeginAdminSession(ctx, scope, password)
}

// createFirstAdminPassword stores the first admin password and opens the
// window for the caller. The caller must be an adult owner (or, with no owner
// designated, any adult) on a Manager Device; the store re-checks that, and
// that no password exists, in the write's transaction. The attempt counts on
// the same Profile lane as an unlock, so it is throttled with them, and every
// outcome is audited without the password. handled is false only when a
// password appeared first (a racing set), which the caller then treats as an
// ordinary unlock; every refusal is ErrAdminPassword or ErrAdminLocked.
func (s *Service) createFirstAdminPassword(ctx context.Context, scope Scope, password string) (until time.Time, handled bool, err error) {
	if scope.SessionID == "" {
		return time.Time{}, true, errors.New("session is required")
	}
	if strings.TrimSpace(password) == "" {
		return time.Time{}, true, store.ValidationError("admin password is required")
	}
	now := s.now()
	attemptKey := adminAttemptKey(scope)
	lockedUntil, err := s.store.AuthBackoffUntil(ctx, adminAttemptAction, attemptKey, now, adminBackoff)
	if err != nil {
		return time.Time{}, true, err
	}
	if now.Before(lockedUntil) {
		NoteRefusal(ctx, refusalOperationAdminSession, RefusalAdminLocked, true)
		return time.Time{}, true, ErrAdminLocked
	}
	refuse := func() (time.Time, bool, error) {
		s.auditAdmin(ctx, scope, now, store.ActivityAdminLoginDenied)
		NoteRefusal(ctx, refusalOperationAdminSession, RefusalAdminPasswordRejected, true)
		return time.Time{}, true, ErrAdminPassword
	}
	deny := func() (time.Time, bool, error) {
		s.recordAdminAttempt(ctx, attemptKey, now, false)
		return refuse()
	}
	// Refuse callers that can never qualify before spending the KDF, counting
	// the attempt, so a non-owner cannot make the server hash for free.
	if scope.Profile != store.ProfileAdult || scope.DeviceRole != store.DeviceRoleManager {
		return deny()
	}
	ownerDesignated, err := s.store.OwnerDesignated(ctx)
	if err != nil {
		return time.Time{}, true, err
	}
	if ownerDesignated {
		isOwner, oerr := s.store.ProfileIsOwner(ctx, scope.ProfileID)
		if oerr != nil {
			return time.Time{}, true, oerr
		}
		if !isOwner {
			return deny()
		}
	}
	if until, err = s.adminSessionExpiry(ctx, now); err != nil {
		return time.Time{}, true, err
	}
	// The hash runs inside the process-wide KDF bound and the attempt is
	// reserved before it, exactly as CheckAdminPassword does for an unlock, so
	// parallel requests cannot all pass the throttle before any is counted.
	var created bool
	err = withAdminKDFSlot(ctx, func() error {
		_, locked, rerr := s.store.ReserveAuthAttempt(ctx, adminAttemptAction, []string{attemptKey}, now.UTC(), adminBackoff)
		if rerr != nil {
			return rerr
		}
		if !locked.IsZero() {
			return ErrAdminLocked
		}
		var serr error
		created, serr = s.store.CreateFirstAdminPassword(ctx, scope.SessionID, scope.ProfileID, password, now, until)
		return serr
	})
	switch {
	case errors.Is(err, ErrAdminLocked):
		NoteRefusal(ctx, refusalOperationAdminSession, RefusalAdminLocked, true)
		return time.Time{}, true, ErrAdminLocked
	case errors.Is(err, ErrAdminBusy):
		// No slot: refused like a wrong password, not counted.
		return refuse()
	case err != nil:
		return time.Time{}, true, err
	}
	if !created {
		// Either the caller no longer qualifies or a password appeared first;
		// the attempt was counted when it was reserved. Only the second is an
		// ordinary unlock; tell them apart without leaking either.
		set, err := s.store.AdminPasswordSet(ctx)
		if err != nil {
			return time.Time{}, true, err
		}
		if set {
			return time.Time{}, false, nil
		}
		return refuse()
	}
	s.recordAdminAttempt(ctx, attemptKey, now, true)
	s.auditAdmin(ctx, scope, now, store.ActivityAdminPasswordSet)
	return until, true, nil
}

// adminSessionExpiry is the end of an Admin Session window opened at now. The
// lifetime is the owner's setting (CORE-2303): 15 minutes by default (the
// ADR-0007 §2 value), and store.SessionNeverExpires when expiry is off.
func (s *Service) adminSessionExpiry(ctx context.Context, now time.Time) (time.Time, error) {
	cfg, err := s.store.ConsoleConfig(ctx)
	if err != nil {
		return time.Time{}, err
	}
	return cfg.AdminSessionExpiry(now), nil
}

// EndAdminSession clears the caller's Admin Session window immediately
// (explicit lock, mirroring relock for Reveal). Always safe to call.
func (s *Service) EndAdminSession(ctx context.Context, scope Scope) error {
	if scope.SessionID == "" {
		return errors.New("session is required")
	}
	return s.store.SetSessionAdminUntil(ctx, scope.SessionID, time.Time{})
}

// AdminAuthorityStamp identifies the standing admin authority behind scope,
// apart from its Admin Session window: an adult Profile that is the designated
// owner (or any adult while none is designated), the Device's effective role
// and the stored admin credential. Each change the store treats as revoking
// open Admin Session windows (a password reset, ownership moving off the
// Profile, demoting or player-binding the Device) changes the stamp, so a
// capability minted under an Admin Session can outlive the window lapsing but
// not those revocations. It is empty when scope could not hold admin at all.
func (s *Service) AdminAuthorityStamp(ctx context.Context, scope Scope) (string, error) {
	if scope.Profile != store.ProfileAdult || scope.ProfileID == "" {
		return "", nil
	}
	designated, err := s.store.OwnerDesignated(ctx)
	if err != nil {
		return "", err
	}
	if designated {
		isOwner, err := s.store.ProfileIsOwner(ctx, scope.ProfileID)
		if err != nil || !isOwner {
			return "", err
		}
	}
	credential, err := s.store.AdminCredentialStamp(ctx)
	if err != nil || credential == "" {
		return "", err
	}
	sum := sha256.Sum256([]byte(string(scope.ProfileID) + "\x00" + string(scope.DeviceRole) + "\x00" + credential))
	return hex.EncodeToString(sum[:]), nil
}

// adminAttemptKey keys the admin re-auth lane by Profile, not session:
// renewal mints a new session ID on demand and a Manager can mint pairing
// codes for new Devices, so a session or device key would let a holder of a
// Manager browser's credentials reset the limit. Only the owner (or, with no
// owner, an adult) can pass, so the Profile is the account under attack.
func adminAttemptKey(scope Scope) string {
	return "profile:" + string(scope.ProfileID)
}

func (s *Service) recordAdminAttempt(ctx context.Context, key string, now time.Time, success bool) {
	_ = s.store.RecordAuthAttempt(ctx, store.AuthAttempt{
		OccurredAt: now.UTC(),
		Action:     adminAttemptAction,
		Key:        key,
		Success:    success,
	})
}

// verifyAdminReauth runs the admin re-auth checks shared by every path that
// takes the admin password from a signed-in session: an adult Profile, the
// designated owner, and the password itself. Each refusal is recorded on the
// caller's attempt lane, audited and returned as ErrAdminPassword; a lane
// locked by a parallel attempt returns ErrAdminLocked. A nil return has
// counted a failure that the caller clears by recording success.
func (s *Service) verifyAdminReauth(ctx context.Context, scope Scope, password, attemptKey string, now time.Time) error {
	// Admin is an adult-Profile tier: a managed Profile has no admin path, so
	// reject before spending the KDF or burning a verify attempt against it.
	if scope.Profile != store.ProfileAdult {
		s.recordAdminAttempt(ctx, attemptKey, now, false)
		s.auditAdmin(ctx, scope, now, store.ActivityAdminLoginDenied)
		NoteRefusal(ctx, refusalOperationAdminSession, RefusalAdminPasswordRejected, true)
		return ErrAdminPassword
	}
	// Admin is restricted to the designated owner Profile.
	// Lockout-safety fallback: a server with no owner designated — e.g. one
	// upgraded across migration 0069 — admits any adult Profile exactly as
	// before, so an upgrade can never brick Admin access. A non-owner adult is
	// rejected with ErrAdminPassword (the same error as a bad password), so the
	// owner identity is never an oracle.
	ownerDesignated, err := s.store.OwnerDesignated(ctx)
	if err != nil {
		return err
	}
	if ownerDesignated {
		isOwner, oerr := s.store.ProfileIsOwner(ctx, scope.ProfileID)
		if oerr != nil {
			return oerr
		}
		if !isOwner {
			s.recordAdminAttempt(ctx, attemptKey, now, false)
			s.auditAdmin(ctx, scope, now, store.ActivityAdminLoginDenied)
			NoteRefusal(ctx, refusalOperationAdminSession, RefusalAdminPasswordRejected, true)
			return ErrAdminPassword
		}
	}
	// The KDF runs inside the process-wide bound, and the attempt is counted
	// before it runs, so parallel guesses cannot outrun the lane.
	err = CheckAdminPassword(ctx, s.store, AdminPasswordAttempt{
		Action: adminAttemptAction,
		Keys:   []string{attemptKey},
		At:     now,
	}, password)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrAdminLocked):
		NoteRefusal(ctx, refusalOperationAdminSession, RefusalAdminLocked, true)
		return ErrAdminLocked
	case errors.Is(err, ErrAdminBusy):
		// No slot: refused like a wrong password, not counted.
		s.auditAdmin(ctx, scope, now, store.ActivityAdminLoginDenied)
		NoteRefusal(ctx, refusalOperationAdminSession, RefusalAdminLocked, true)
		return ErrAdminPassword
	case errors.Is(err, store.ErrAdminPasswordMismatch), errors.Is(err, store.ErrNoAdminPassword):
		// Already counted when the attempt was reserved.
		s.auditAdmin(ctx, scope, now, store.ActivityAdminLoginDenied)
		NoteRefusal(ctx, refusalOperationAdminSession, RefusalAdminPasswordRejected, true)
		return ErrAdminPassword
	}
	return err
}

// ErrNotManager means the caller's Device is not a Manager.
var ErrNotManager = errors.New("a manager device is required")

// ChangeSignInSecurityMode switches the server between Home and Strict sign-in
// security (ADR-0007, CORE-1110). It needs a Manager Device and the admin
// password in the same request. A wrong or missing password is refused,
// throttled and audited exactly like an admin re-auth on the same Profile
// lane. A change is audited with the old and new mode, never the password, and
// the replaced mode is returned.
func (s *Service) ChangeSignInSecurityMode(ctx context.Context, scope Scope, mode store.SignInSecurityMode, password string) (store.SignInSecurityMode, error) {
	if scope.SessionID == "" {
		return "", errors.New("session is required")
	}
	if mode == "" {
		return "", store.ValidationError("securityMode must be home or strict")
	}
	mode, err := store.ParseSignInSecurityMode(string(mode))
	if err != nil {
		return "", err
	}
	if scope.DeviceRole != store.DeviceRoleManager {
		return "", ErrNotManager
	}
	now := s.now()
	attemptKey := adminAttemptKey(scope)
	lockedUntil, err := s.store.AuthBackoffUntil(ctx, adminAttemptAction, attemptKey, now, adminBackoff)
	if err != nil {
		return "", err
	}
	if now.Before(lockedUntil) {
		NoteRefusal(ctx, refusalOperationAdminSession, RefusalAdminLocked, true)
		return "", ErrAdminLocked
	}
	if err := s.verifyAdminReauth(ctx, scope, password, attemptKey, now); err != nil {
		return "", err
	}
	if s.beforeModeWrite != nil {
		s.beforeModeWrite()
	}
	// As in BeginAdminSession, the owner and Manager checks may be stale
	// after the KDF, so the store re-checks them in the write's transaction
	// and a lost race is denied like a non-owner.
	old, changed, err := s.store.SetSignInSecurityModeAsOwner(ctx, scope.SessionID, scope.ProfileID, mode, now)
	if err != nil {
		return "", err
	}
	if !changed {
		// The failure was counted when the attempt was reserved.
		s.auditAdmin(ctx, scope, now, store.ActivityAdminLoginDenied)
		NoteRefusal(ctx, refusalOperationAdminSession, RefusalAdminPasswordRejected, true)
		return "", ErrAdminPassword
	}
	s.recordAdminAttempt(ctx, attemptKey, now, true)
	_ = s.store.AppendActivity(ctx, store.ActivityEntry{
		OccurredAt: now.UTC(),
		Action:     store.ActivitySignInSecurityMode,
		SessionID:  scope.SessionID,
		DeviceID:   scope.DeviceID,
		ProfileID:  scope.ProfileID,
		TargetType: "signin_security_mode",
		TargetID:   string(old) + "->" + string(mode),
	})
	return old, nil
}

func (s *Service) auditAdmin(ctx context.Context, scope Scope, now time.Time, action string) {
	_ = s.store.AppendActivity(ctx, store.ActivityEntry{
		OccurredAt: now.UTC(),
		Action:     action,
		SessionID:  scope.SessionID,
		DeviceID:   scope.DeviceID,
		ProfileID:  scope.ProfileID,
	})
}

// LibraryFilter converts a Scope into the store read policy.
func (s Scope) LibraryFilter() store.LibraryFilter {
	var inboxDevice store.DeviceID
	if s.IsEnrolledDeviceSession() && !s.IsPlayerBound() && !s.AmbientPosture {
		inboxDevice = s.DeviceID
	}
	return store.LibraryFilter{
		InboxDeviceID:   inboxDevice,
		AllowedIDs:      s.LibraryIDs,
		AllLibraries:    s.AllLibraries,
		Revealed:        s.Revealed,
		Certification:   s.Certification,
		GrantedMediaIDs: s.GrantedMediaIDs,
		ViewerProfileID: s.ProfileID,
		SharedScreen:    s.IsPlayerBound() || s.AmbientPosture,
		PersonalScreen:  s.AmbientPosture && !s.IsPlayerBound(),
	}
}

// LibraryWriteFilter binds the request policy and its resolver requirements for
// rechecking under the catalog writer.
func (s Scope) LibraryWriteFilter(requirements store.LibraryWriteRequirements) store.LibraryFilter {
	if s.APITokenID != "" {
		return s.LibraryFilter().WithAPITokenWriteScope(s.APITokenID)
	}
	return s.LibraryFilter().WithWriteScope(s.ProfileID, s.SessionID, requirements)
}

// PlaybackFilter returns a LibraryFilter with PlaybackGate set, which causes
// certificationFilterSQL to enforce ALL certification constraints as hard
// exclusions regardless of the Locked/visibility mode (ACCESS-1, ADR-0113
// §2.1). Use this for byte-serving paths where the server must deny locked Media.
func (s Scope) PlaybackFilter() store.LibraryFilter {
	f := s.LibraryFilter()
	f.PlaybackGate = true
	return f
}
