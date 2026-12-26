package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/oidc"
	"github.com/beamfall/core/internal/store"
)

const (
	oidcStateCookieName  = "beamfall_oidc_state"
	oidcMetadataCacheTTL = 1 * time.Hour
)

// OIDCStore persists external OIDC subject bindings and enrolls browser
// sessions upon verified ID-token sign-in.
type OIDCStore interface {
	LinkOIDCSubject(ctx context.Context, subjectKey string, profileID store.ProfileID) error
	UnlinkOIDCSubject(ctx context.Context, subjectKey string) (bool, error)
	UnlinkOIDCSubjectWithOptions(ctx context.Context, subjectKey string, revokeDevices bool) (bool, []store.DeviceID, error)
	EnrollOIDCSignInDevice(ctx context.Context, subjectKey string, device store.Device, sessionID store.SessionID, now time.Time) (store.Profile, store.Session, error)
	AppendActivity(ctx context.Context, entry store.ActivityEntry) error
}

// ReleaseRevokedDevice ends what a revoked Device still holds: its in-flight
// transcodes and its Offline Pack files.
type ReleaseRevokedDevice func(ctx context.Context, id store.DeviceID, sessionIDs ...store.SessionID) int

// OIDCController coordinates first-party OIDC discovery, PKCE login
// transactions, ID-token verification, and browser session enrollment.
type OIDCController struct {
	cfg          oidc.ProviderConfig
	providerName string
	store        OIDCStore
	release      ReleaseRevokedDevice
	httpClient   *http.Client
	clock        func() time.Time
	txs          *oidc.TransactionStore

	mu       sync.Mutex
	cachedAt time.Time
	meta     oidc.DiscoveryMetadata
	hasMeta  bool
	verifier *oidc.Verifier
}

// NewOIDCController constructs an OIDCController from validated provider settings.
func NewOIDCController(cfg oidc.ProviderConfig, providerName string, st OIDCStore, release ReleaseRevokedDevice, httpClient *http.Client, clock func() time.Time) (*OIDCController, error) {
	validated, err := oidc.ValidateProviderConfig(cfg)
	if err != nil {
		return nil, err
	}
	if _, err := oidc.ValidateEndpointURL(validated.RedirectURL, validated.AllowInsecureLoopback); err != nil {
		return nil, oidc.ErrInvalidConfig
	}
	if st == nil {
		return nil, errors.New("oidc store is required")
	}
	if release == nil {
		return nil, errors.New("oidc device release is required")
	}
	name := strings.TrimSpace(providerName)
	if name == "" {
		name = "SSO"
	}
	if clock == nil {
		clock = time.Now
	}
	if httpClient == nil {
		httpClient = oidc.NewHTTPClient(validated.AllowInsecureLoopback)
	}
	return &OIDCController{
		cfg:          validated,
		providerName: name,
		store:        st,
		release:      release,
		httpClient:   httpClient,
		clock:        clock,
		txs:          oidc.NewTransactionStore(oidc.DefaultTransactionTTL, clock),
	}, nil
}

func (c *OIDCController) discoveryAndVerifier(ctx context.Context) (oidc.DiscoveryMetadata, *oidc.Verifier, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.clock()
	if c.hasMeta && c.verifier != nil && !c.cachedAt.IsZero() && now.Sub(c.cachedAt) < oidcMetadataCacheTTL {
		return c.meta, c.verifier, nil
	}
	meta, err := oidc.Discover(ctx, c.httpClient, c.cfg.Issuer, oidc.WithInsecureLoopback(c.cfg.AllowInsecureLoopback))
	if err != nil {
		return oidc.DiscoveryMetadata{}, nil, err
	}
	verifier, err := oidc.NewVerifier(oidc.VerifierConfig{
		Issuer:                meta.Issuer,
		ClientID:              c.cfg.ClientID,
		JWKSURI:               meta.JWKSURI,
		AllowInsecureLoopback: c.cfg.AllowInsecureLoopback,
		Client:                c.httpClient,
		Clock:                 c.clock,
	})
	if err != nil {
		return oidc.DiscoveryMetadata{}, nil, err
	}
	c.meta = meta
	c.verifier = verifier
	c.cachedAt = now
	c.hasMeta = true
	return meta, verifier, nil
}

// SetOIDC wires or clears the optional OIDC SSO controller on Server.
func (s *Server) SetOIDC(ctrl *OIDCController) {
	s.oidc = ctrl
}

func (s *Server) oidcStatus(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":      true,
		"providerName": s.oidc.providerName,
		"issuer":       s.oidc.cfg.Issuer,
	})
}

var oidcShareRoute = regexp.MustCompile(`^/(watch|n)/([a-zA-Z0-9._:%-]{1,768})([?]t=[0-9]{1,10})?$`)
var oidcShareID = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,256}$`)

// Only resume a shared destination after a successful browser sign-in.
// Match shareDestination in the web client, including encoded identifiers.
func oidcReturnPath(next string) string {
	parts := oidcShareRoute.FindStringSubmatch(next)
	if parts == nil || (parts[1] == "n" && parts[3] != "") {
		return "/web/"
	}
	id, err := url.PathUnescape(parts[2])
	if err != nil || id == "." || id == ".." || !oidcShareID.MatchString(id) {
		return "/web/"
	}
	return "/web" + next
}

type oidcStartRequest struct {
	Next       string `json:"next"`
	DeviceName string `json:"deviceName"`
}

func (s *Server) oidcStart(w http.ResponseWriter, r *http.Request) {
	defer func() { _ = r.Body.Close() }()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	if r.Header.Get(auth.CSRFHeader) == "" {
		writeError(w, r, http.StatusForbidden, "missing CSRF header")
		return
	}
	if rejectPublicPlainHTTPWebCredentials(w, r) {
		return
	}
	if s.oidc == nil {
		writeError(w, r, http.StatusServiceUnavailable, "OIDC sign-in is not configured")
		return
	}
	if !s.allowOIDCStart(r) {
		writeError(w, r, http.StatusTooManyRequests, "too many OIDC start requests")
		return
	}
	var req oidcStartRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeDecodeError(w, r, err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	meta, _, err := s.oidc.discoveryAndVerifier(r.Context())
	if err != nil {
		writeErrorCause(w, r, http.StatusBadGateway, "OIDC discovery failed", err)
		return
	}
	tx, err := s.oidc.txs.StartWithReturnPath(s.oidc.cfg.RedirectURL, oidcReturnPath(req.Next))
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not initialize OIDC transaction", err)
		return
	}
	authURL, err := oidc.AuthorizeURL(s.oidc.cfg, meta, tx)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not build OIDC authorization URL", err)
		return
	}

	setOIDCStateCookie(w, r, tx)
	writeJSON(w, http.StatusOK, map[string]string{
		"authorizationURL": authURL,
		"state":            tx.State,
		"expiresAt":        tx.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func oidcStateCookiePath(r *http.Request) string {
	cookiePath := "/api/web/oidc"
	if base := baseURLFromRequest(r); base != nil && base.Path != "" {
		return base.Path + cookiePath
	}
	return cookiePath
}

func setOIDCStateCookie(w http.ResponseWriter, r *http.Request, tx oidc.AuthTransaction) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: Secure mirrors requestIsHTTPS for LAN HTTP compatibility; HttpOnly and SameSite=Lax are set.
		Name:     oidcStateCookieName,
		Value:    tx.State,
		Path:     oidcStateCookiePath(r),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(tx.RetryUntil().Sub(tx.CreatedAt) / time.Second),
		Expires:  tx.RetryUntil().UTC(),
		Secure:   requestIsHTTPS(r),
	})
}

func clearOIDCStateCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: Secure mirrors requestIsHTTPS for LAN HTTP compatibility; HttpOnly and SameSite=Lax are set.
		Name:     oidcStateCookieName,
		Value:    "",
		Path:     oidcStateCookiePath(r),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		Secure:   requestIsHTTPS(r),
	})
}

func oidcWantsHTMLRedirect(r *http.Request) bool {
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "text/html") && !strings.Contains(accept, "application/json")
}

func writeOIDCCallbackError(w http.ResponseWriter, r *http.Request, returnPath string, status int, msg, code string, cause error) {
	if oidcWantsHTMLRedirect(r) {
		location := "/web/enroll?oidc_error=" + code
		if returnPath != "" && returnPath != "/web/" {
			location += "&next=" + url.QueryEscape(strings.TrimPrefix(returnPath, "/web"))
		}
		http.Redirect(w, r, location, http.StatusSeeOther)
		return
	}
	if cause != nil {
		writeErrorCause(w, r, status, msg, cause)
		return
	}
	writeError(w, r, status, msg)
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	clearOIDCStateCookie(w, r)

	if rejectPublicPlainHTTPWebCredentials(w, r) {
		return
	}
	// Only a consumed transaction can supply a retry destination. Never use
	// a next parameter from the provider or an unverified callback.
	var returnPath string
	fail := func(status int, message, kind string, cause error) {
		writeOIDCCallbackError(w, r, returnPath, status, message, kind, cause)
	}
	if s.oidc == nil {
		fail(http.StatusServiceUnavailable, "OIDC sign-in is not configured", "unconfigured", nil)
		return
	}

	q := r.URL.Query()
	code := strings.TrimSpace(q.Get("code"))
	state := strings.TrimSpace(q.Get("state"))
	refused := strings.TrimSpace(q.Get("error")) != ""
	if refused && state == "" {
		fail(http.StatusUnauthorized, "OIDC provider refused sign-in", "refused", nil)
		return
	}
	if state == "" {
		fail(http.StatusBadRequest, "missing OIDC authorization code or state", "failed", nil)
		return
	}
	cookie, err := r.Cookie(oidcStateCookieName)
	if err != nil || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) != 1 {
		fail(http.StatusUnauthorized, "OIDC state mismatch", "failed", nil)
		return
	}
	tx, err := s.oidc.txs.Consume(state)
	if err != nil {
		if errors.Is(err, oidc.ErrExpiredTransaction) {
			returnPath = tx.ReturnPath
			fail(http.StatusUnauthorized, "OIDC login transaction expired", "expired", nil)
			return
		}
		fail(http.StatusUnauthorized, "invalid OIDC login transaction", "failed", nil)
		return
	}

	returnPath = tx.ReturnPath
	if refused {
		fail(http.StatusUnauthorized, "OIDC provider refused sign-in", "refused", nil)
		return
	}
	if code == "" {
		fail(http.StatusBadRequest, "missing OIDC authorization code", "failed", nil)
		return
	}
	meta, verifier, err := s.oidc.discoveryAndVerifier(r.Context())
	if err != nil {
		fail(http.StatusBadGateway, "OIDC discovery failed", "failed", err)
		return
	}
	tok, err := oidc.ExchangeCode(r.Context(), s.oidc.httpClient, s.oidc.cfg, meta, code, tx)
	if err != nil {
		fail(http.StatusUnauthorized, "OIDC authorization code exchange failed", "failed", err)
		return
	}
	claims, err := verifier.VerifyIDToken(r.Context(), tok.IDToken, tx.Nonce)
	if err != nil {
		fail(http.StatusUnauthorized, "OIDC ID token verification failed", "failed", err)
		return
	}
	subjectKey, err := oidc.SubjectKey(claims.Issuer, claims.Subject)
	if err != nil {
		fail(http.StatusUnauthorized, "invalid OIDC subject claims", "failed", err)
		return
	}

	deviceID, err := randomHexToken("dev-oidc", 16)
	if err != nil {
		fail(http.StatusInternalServerError, "could not generate OIDC device ID", "failed", err)
		return
	}
	sessionID, err := randomHexToken("sess-oidc", 24)
	if err != nil {
		fail(http.StatusInternalServerError, "could not generate OIDC session ID", "failed", err)
		return
	}
	deviceSecret, err := randomSecretToken(32)
	if err != nil {
		fail(http.StatusInternalServerError, "could not generate OIDC device secret", "failed", err)
		return
	}

	device := store.Device{
		ID:         store.DeviceID(deviceID),
		Name:       oidcDeviceName(claims, s.oidc.providerName),
		SecretHash: store.HashDeviceSecret(deviceSecret),
	}
	profile, sess, err := s.oidc.store.EnrollOIDCSignInDevice(r.Context(), subjectKey, device, store.SessionID(sessionID), s.oidc.clock().UTC())
	if err != nil {
		switch {
		case errors.Is(err, store.ErrOIDCSubjectNotFound):
			fail(http.StatusForbidden, "OIDC identity is not linked to any Beamfall profile", "not_linked", nil)
		case errors.Is(err, store.ErrProfileDisabled):
			fail(http.StatusForbidden, "linked profile is disabled", "disabled", nil)
		default:
			fail(http.StatusInternalServerError, "could not enroll OIDC web session", "failed", err)
		}
		return
	}

	deviceRole := store.DeviceRoleViewer
	if profile.IsOwner && profile.Kind == store.ProfileAdult {
		deviceRole = store.DeviceRoleManager
	}
	expiresAt := sess.ExpiresAt.UTC().Format(time.RFC3339)
	setWebSignInCookies(w, r, string(sess.ID), expiresAt, string(sess.DeviceID), deviceSecret)
	if oidcWantsHTMLRedirect(r) {
		http.Redirect(w, r, tx.ReturnPath, http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"deviceID":         string(sess.DeviceID),
		"profileID":        string(profile.ID),
		"deviceRole":       string(deviceRole),
		"sessionExpiresAt": expiresAt,
		"subjectKey":       subjectKey,
	})
}

type oidcLinkSubjectRequest struct {
	ProfileID string `json:"profileID"`
	Subject   string `json:"subject"`
	Issuer    string `json:"issuer"`
}

func (s *Server) requireAdminManagerOIDCScope(w http.ResponseWriter, r *http.Request) (auth.Scope, bool) {
	if r.Header.Get(auth.CSRFHeader) == "" {
		writeError(w, r, http.StatusForbidden, "missing CSRF header")
		return auth.Scope{}, false
	}
	if rejectPublicPlainHTTPWebCredentials(w, r) {
		return auth.Scope{}, false
	}
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return auth.Scope{}, false
	}
	if scope.SessionID == "" || scope.APITokenID != "" || scope.APIKeyID != "" || scope.DeviceRole != store.DeviceRoleManager || !scope.Admin {
		writeError(w, r, http.StatusForbidden, "admin manager session required")
		return auth.Scope{}, false
	}
	return scope, true
}

func (s *Server) oidcLinkSubject(w http.ResponseWriter, r *http.Request) {
	defer func() { _ = r.Body.Close() }()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	if _, ok := s.requireAdminManagerOIDCScope(w, r); !ok {
		return
	}
	if s.oidc == nil {
		writeError(w, r, http.StatusServiceUnavailable, "OIDC sign-in is not configured")
		return
	}

	var req oidcLinkSubjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	profileID := strings.TrimSpace(req.ProfileID)
	subject := strings.TrimSpace(req.Subject)
	issuer := strings.TrimSpace(req.Issuer)
	if issuer == "" {
		issuer = s.oidc.cfg.Issuer
	}
	if profileID == "" || subject == "" {
		writeError(w, r, http.StatusBadRequest, "profileID and subject are required")
		return
	}
	subjectKey, err := oidc.SubjectKey(issuer, subject)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "invalid OIDC issuer or subject")
		return
	}

	if err := s.oidc.store.LinkOIDCSubject(r.Context(), subjectKey, store.ProfileID(profileID)); err != nil {
		var invalid store.ValidationError
		switch {
		case errors.Is(err, store.ErrOIDCSubjectAlreadyLinked):
			writeError(w, r, http.StatusConflict, "OIDC subject is already linked to another profile")
		case errors.Is(err, store.ErrProfileDisabled):
			writeError(w, r, http.StatusConflict, "profile is disabled")
		case errors.As(err, &invalid):
			if strings.Contains(invalid.Error(), "not found") {
				writeError(w, r, http.StatusNotFound, invalid.Error())
				return
			}
			writeError(w, r, http.StatusBadRequest, invalid.Error())
		default:
			writeErrorCause(w, r, http.StatusInternalServerError, "could not link OIDC subject", err)
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{
		"profileID":  profileID,
		"subjectKey": subjectKey,
	})
}

func (s *Server) oidcUnlinkSubject(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.requireAdminManagerOIDCScope(w, r)
	if !ok {
		return
	}
	if s.oidc == nil {
		writeError(w, r, http.StatusServiceUnavailable, "OIDC sign-in is not configured")
		return
	}

	q := r.URL.Query()
	subjectKey := strings.TrimSpace(q.Get("subjectKey"))
	if subjectKey == "" {
		subject := strings.TrimSpace(q.Get("subject"))
		if subject == "" {
			writeError(w, r, http.StatusBadRequest, "subjectKey or subject query parameter is required")
			return
		}
		issuer := strings.TrimSpace(q.Get("issuer"))
		if issuer == "" {
			issuer = s.oidc.cfg.Issuer
		}
		var err error
		subjectKey, err = oidc.SubjectKey(issuer, subject)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, "invalid OIDC issuer or subject")
			return
		}
	}

	revokeDevices := true
	if rawRevoke := strings.TrimSpace(q.Get("revokeDevices")); rawRevoke != "" {
		parsed, err := strconv.ParseBool(rawRevoke)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, "invalid revokeDevices query parameter")
			return
		}
		revokeDevices = parsed
	}

	removed, revoked, err := s.oidc.store.UnlinkOIDCSubjectWithOptions(r.Context(), subjectKey, revokeDevices)
	if err != nil {
		var invalid store.ValidationError
		if errors.As(err, &invalid) {
			writeError(w, r, http.StatusBadRequest, invalid.Error())
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "could not unlink OIDC subject", err)
		return
	}
	// The revocations are committed, so a client that leaves stops neither the
	// records nor the releases.
	ctx := context.WithoutCancel(r.Context())
	for _, id := range revoked {
		if err := s.oidc.store.AppendActivity(ctx, store.ActivityEntry{
			OccurredAt: time.Now().UTC(),
			Action:     store.ActivityDeviceRevoke,
			SessionID:  scope.SessionID,
			DeviceID:   scope.DeviceID,
			ProfileID:  scope.ProfileID,
			TargetType: "device",
			TargetID:   string(id),
		}); err != nil {
			slog.Error("OIDC unlink device revocation audit failed", "device", id, "error", err)
		}
		s.oidc.release(ctx, id)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"subjectKey":     subjectKey,
		"removed":        removed,
		"revokedDevices": len(revoked),
	})
}

func oidcDeviceName(claims oidc.IDTokenClaims, providerName string) string {
	label := strings.TrimSpace(claims.PreferredUsername)
	if label == "" {
		label = strings.TrimSpace(claims.Email)
	}
	if label == "" {
		label = strings.TrimSpace(claims.Name)
	}
	if label == "" {
		return "Web (" + providerName + ")"
	}
	return "Web (" + providerName + ": " + label + ")"
}

func randomHexToken(prefix string, byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(buf), nil
}

func randomSecretToken(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
