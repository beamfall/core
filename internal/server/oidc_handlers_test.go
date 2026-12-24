package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/oidc"
	"github.com/beamfall/core/internal/store"
)

func signTestEdDSAJWT(t *testing.T, priv ed25519.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	headerBytes, err := json.Marshal(map[string]any{
		"alg": "EdDSA",
		"typ": "JWT",
		"kid": kid,
	})
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	claimsBytes, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(claimsBytes)
	sig := ed25519.Sign(priv, []byte(signingInput))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestOIDCStatusDisabledAndEnabled(t *testing.T) {
	srv := newTestServer(t)

	// Unconfigured OIDC reports enabled=false.
	req := httptest.NewRequest(http.MethodGet, "/api/web/oidc/status", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("disabled status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var disabledBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &disabledBody); err != nil {
		t.Fatalf("decode disabled status: %v", err)
	}
	if enabled, ok := disabledBody["enabled"].(bool); !ok || enabled {
		t.Fatalf("disabled enabled = %#v, want false", disabledBody["enabled"])
	}

	// Start returns 503 when OIDC is not configured.
	startReq := newJSONRequest(http.MethodPost, "/api/web/oidc/start", bytes.NewReader([]byte(`{}`)))
	startReq.RemoteAddr = "127.0.0.1:12345"
	startReq.Header.Set(auth.CSRFHeader, "1")
	startRec := httptest.NewRecorder()
	srv.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled start = %d, want 503: %s", startRec.Code, startRec.Body.String())
	}

	// Configured OIDC reports providerName and issuer.
	srv, st := newTestServerWithStore(t)
	ctrl, err := NewOIDCController(oidc.ProviderConfig{
		Issuer:                "https://sso.example.test",
		ClientID:              "beamfall-web",
		RedirectURL:           "https://beamfall.example.test/api/web/oidc/callback",
		Scopes:                []string{"openid", "profile", "email"},
		AllowInsecureLoopback: false,
	}, "Authelia", st, keepRevokedDevice, nil, nil)
	if err != nil {
		t.Fatalf("NewOIDCController: %v", err)
	}
	srv.SetOIDC(ctrl)

	req = httptest.NewRequest(http.MethodGet, "/api/web/oidc/status", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("enabled status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var enabledBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &enabledBody); err != nil {
		t.Fatalf("decode enabled status: %v", err)
	}
	if enabledBody["enabled"] != true || enabledBody["providerName"] != "Authelia" || enabledBody["issuer"] != "https://sso.example.test" {
		t.Fatalf("unexpected enabled status payload: %#v", enabledBody)
	}
}

func TestOIDCAdminLinkUnlinkAndSignInFlow(t *testing.T) {
	srv, st := newTestServerWithStore(t)
	now := time.Unix(0, 0).UTC()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	var issuerURL string
	var lastNonce string
	idpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                                issuerURL,
				"authorization_endpoint":                issuerURL + "/authorize",
				"token_endpoint":                        issuerURL + "/token",
				"jwks_uri":                              issuerURL + "/jwks",
				"code_challenge_methods_supported":      []string{"S256"},
				"response_types_supported":              []string{"code"},
				"id_token_signing_alg_values_supported": []string{"EdDSA"},
			})
		case "/jwks":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]string{{
					"kty": "OKP",
					"use": "sig",
					"alg": "EdDSA",
					"kid": "idp-ed-1",
					"crv": "Ed25519",
					"x":   base64.RawURLEncoding.EncodeToString(pub),
				}},
			})
		case "/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			sub := r.FormValue("code")
			tok := signTestEdDSAJWT(t, priv, "idp-ed-1", map[string]any{
				"iss":                issuerURL,
				"sub":                sub,
				"aud":                "beamfall-web",
				"exp":                now.Add(10 * time.Minute).Unix(),
				"iat":                now.Unix(),
				"nonce":              lastNonce,
				"preferred_username": "alice",
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "idp-tok",
				"token_type":   "Bearer",
				"id_token":     tok,
				"expires_in":   600,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer idpSrv.Close()
	issuerURL = idpSrv.URL

	ctrl, err := NewOIDCController(oidc.ProviderConfig{
		Issuer:                issuerURL,
		ClientID:              "beamfall-web",
		RedirectURL:           "http://127.0.0.1/api/web/oidc/callback",
		Scopes:                []string{"openid", "profile", "email"},
		AllowInsecureLoopback: true,
	}, "Pocket ID", st, keepRevokedDevice, idpSrv.Client(), func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewOIDCController: %v", err)
	}
	srv.SetOIDC(ctrl)

	// Non-manager viewer cannot link an OIDC subject.
	nonAdminLink := newJSONRequest(http.MethodPost, "/api/web/oidc/links", bytes.NewReader([]byte(`{"profileID":"profile-default","subject":"user-alice"}`)))
	nonAdminLink.RemoteAddr = "127.0.0.1:12345"
	nonAdminLink.Header.Set(auth.CSRFHeader, "1")
	authorizeViewer(nonAdminLink)
	nonAdminRec := httptest.NewRecorder()
	srv.ServeHTTP(nonAdminRec, nonAdminLink)
	if nonAdminRec.Code != http.StatusForbidden {
		t.Fatalf("non-admin link status = %d, want 403: %s", nonAdminRec.Code, nonAdminRec.Body.String())
	}

	// Admin links user-alice to profile-default.
	linkReq := newJSONRequest(http.MethodPost, "/api/web/oidc/links", bytes.NewReader([]byte(`{"profileID":"profile-default","subject":"user-alice"}`)))
	linkReq.RemoteAddr = "127.0.0.1:12345"
	linkReq.Header.Set(auth.CSRFHeader, "1")
	authorizeManager(linkReq)
	linkRec := httptest.NewRecorder()
	srv.ServeHTTP(linkRec, linkReq)
	if linkRec.Code != http.StatusCreated {
		t.Fatalf("admin link status = %d, want 201: %s", linkRec.Code, linkRec.Body.String())
	}

	// Start OIDC login flow.
	startReq := newJSONRequest(http.MethodPost, "/api/web/oidc/start", bytes.NewReader([]byte(`{}`)))
	startReq.RemoteAddr = "127.0.0.1:12345"
	startReq.Header.Set(auth.CSRFHeader, "1")
	startRec := httptest.NewRecorder()
	srv.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("start status = %d, want 200: %s", startRec.Code, startRec.Body.String())
	}
	var startBody struct {
		AuthorizationURL string `json:"authorizationURL"`
		State            string `json:"state"`
	}
	if err := json.Unmarshal(startRec.Body.Bytes(), &startBody); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	parsedAuthURL, err := url.Parse(startBody.AuthorizationURL)
	if err != nil {
		t.Fatalf("parse authorizationURL: %v", err)
	}
	lastNonce = parsedAuthURL.Query().Get("nonce")
	if lastNonce == "" || parsedAuthURL.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("unexpected authorizationURL params: %s", startBody.AuthorizationURL)
	}
	var stateCookie *http.Cookie
	for _, c := range startRec.Result().Cookies() {
		if c.Name == oidcStateCookieName {
			stateCookie = c
		}
	}
	if stateCookie == nil || stateCookie.Value != startBody.State {
		t.Fatalf("missing or mismatched state cookie: %#v", stateCookie)
	}

	// Callback with mismatched state cookie is refused.
	badCbReq := httptest.NewRequest(http.MethodGet, "/api/web/oidc/callback?code=user-alice&state="+url.QueryEscape(startBody.State), nil)
	badCbReq.RemoteAddr = "127.0.0.1:12345"
	badCbReq.AddCookie(&http.Cookie{Name: oidcStateCookieName, Value: "wrong-state"}) //nolint:gosec // test request cookie
	badCbRec := httptest.NewRecorder()
	srv.ServeHTTP(badCbRec, badCbReq)
	if badCbRec.Code != http.StatusUnauthorized {
		t.Fatalf("state mismatch callback status = %d, want 401", badCbRec.Code)
	}

	// Valid callback enrolls a session, sets web sign-in cookies, and accepts authenticated follow-up calls.
	cbReq := httptest.NewRequest(http.MethodGet, "/api/web/oidc/callback?code=user-alice&state="+url.QueryEscape(startBody.State), nil)
	cbReq.RemoteAddr = "127.0.0.1:12345"
	cbReq.AddCookie(stateCookie)
	cbRec := httptest.NewRecorder()
	srv.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusOK {
		t.Fatalf("callback status = %d, want 200: %s", cbRec.Code, cbRec.Body.String())
	}
	var cbBody map[string]string
	if err := json.Unmarshal(cbRec.Body.Bytes(), &cbBody); err != nil {
		t.Fatalf("decode callback: %v", err)
	}
	if cbBody["profileID"] != "profile-default" || cbBody["deviceID"] == "" || cbBody["subjectKey"] == "" {
		t.Fatalf("unexpected callback payload: %#v", cbBody)
	}

	// Verify session cookies issued by OIDC callback authenticate /api/manifest.
	manifestReq := httptest.NewRequest(http.MethodGet, "/api/manifest", nil)
	manifestReq.RemoteAddr = "127.0.0.1:12345"
	for _, c := range cbRec.Result().Cookies() {
		if c.Value != "" {
			manifestReq.AddCookie(c)
		}
	}
	manifestRec := httptest.NewRecorder()
	srv.ServeHTTP(manifestRec, manifestReq)
	if manifestRec.Code != http.StatusOK {
		t.Fatalf("authenticated follow-up /api/manifest status = %d, want 200: %s", manifestRec.Code, manifestRec.Body.String())
	}

	// Replaying consumed state is rejected.
	replayReq := httptest.NewRequest(http.MethodGet, "/api/web/oidc/callback?code=user-alice&state="+url.QueryEscape(startBody.State), nil)
	replayReq.RemoteAddr = "127.0.0.1:12345"
	replayReq.AddCookie(stateCookie)
	replayRec := httptest.NewRecorder()
	srv.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("replay callback status = %d, want 401", replayRec.Code)
	}

	// Admin can unlink by subject query param.
	unlinkReq := httptest.NewRequest(http.MethodDelete, "/api/web/oidc/links?subject=user-alice", nil)
	unlinkReq.RemoteAddr = "127.0.0.1:12345"
	unlinkReq.Header.Set(auth.CSRFHeader, "1")
	authorizeManager(unlinkReq)
	unlinkRec := httptest.NewRecorder()
	srv.ServeHTTP(unlinkRec, unlinkReq)
	if unlinkRec.Code != http.StatusOK {
		t.Fatalf("unlink status = %d, want 200: %s", unlinkRec.Code, unlinkRec.Body.String())
	}
	var unlinkBody map[string]any
	if err := json.Unmarshal(unlinkRec.Body.Bytes(), &unlinkBody); err != nil {
		t.Fatalf("decode unlink: %v", err)
	}
	if unlinkBody["removed"] != true {
		t.Fatalf("unlink removed = %#v, want true", unlinkBody["removed"])
	}

	// After unlinking, callback for user-alice is refused with 403.
	startReq2 := newJSONRequest(http.MethodPost, "/api/web/oidc/start", bytes.NewReader([]byte(`{}`)))
	startReq2.RemoteAddr = "127.0.0.1:12345"
	startReq2.Header.Set(auth.CSRFHeader, "1")
	startRec2 := httptest.NewRecorder()
	srv.ServeHTTP(startRec2, startReq2)
	if startRec2.Code != http.StatusOK {
		t.Fatalf("start2 status = %d, want 200", startRec2.Code)
	}
	var startBody2 struct {
		AuthorizationURL string `json:"authorizationURL"`
		State            string `json:"state"`
	}
	if err := json.Unmarshal(startRec2.Body.Bytes(), &startBody2); err != nil {
		t.Fatalf("decode start2: %v", err)
	}
	parsedAuthURL2, _ := url.Parse(startBody2.AuthorizationURL)
	lastNonce = parsedAuthURL2.Query().Get("nonce")
	var stateCookie2 *http.Cookie
	for _, c := range startRec2.Result().Cookies() {
		if c.Name == oidcStateCookieName {
			stateCookie2 = c
		}
	}
	unlinkedCb := httptest.NewRequest(http.MethodGet, "/api/web/oidc/callback?code=user-alice&state="+url.QueryEscape(startBody2.State), nil)
	unlinkedCb.RemoteAddr = "127.0.0.1:12345"
	unlinkedCb.AddCookie(stateCookie2)
	unlinkedCbRec := httptest.NewRecorder()
	srv.ServeHTTP(unlinkedCbRec, unlinkedCb)
	if unlinkedCbRec.Code != http.StatusForbidden {
		t.Fatalf("unlinked subject callback status = %d, want 403: %s", unlinkedCbRec.Code, unlinkedCbRec.Body.String())
	}

	// Browser navigations (Accept: text/html) redirect to /web/enroll?oidc_error=not_linked on unlinked subject.
	startReq3 := newJSONRequest(http.MethodPost, "/api/web/oidc/start", bytes.NewReader([]byte(`{"next":"/watch/a%3Ab?t=42"}`)))
	startReq3.RemoteAddr = "127.0.0.1:12345"
	startReq3.Header.Set(auth.CSRFHeader, "1")
	startRec3 := httptest.NewRecorder()
	srv.ServeHTTP(startRec3, startReq3)
	if startRec3.Code != http.StatusOK {
		t.Fatalf("start3 status = %d, want 200", startRec3.Code)
	}
	var startBody3 struct {
		AuthorizationURL string `json:"authorizationURL"`
		State            string `json:"state"`
	}
	if err := json.Unmarshal(startRec3.Body.Bytes(), &startBody3); err != nil {
		t.Fatalf("decode start3: %v", err)
	}
	parsedAuthURL3, _ := url.Parse(startBody3.AuthorizationURL)
	lastNonce = parsedAuthURL3.Query().Get("nonce")
	var stateCookie3 *http.Cookie
	for _, c := range startRec3.Result().Cookies() {
		if c.Name == oidcStateCookieName {
			stateCookie3 = c
		}
	}
	htmlUnlinked := httptest.NewRequest(http.MethodGet, "/api/web/oidc/callback?code=user-alice&state="+url.QueryEscape(startBody3.State), nil)
	htmlUnlinked.RemoteAddr = "127.0.0.1:12345"
	htmlUnlinked.Header.Set("Accept", "text/html,application/xhtml+xml")
	htmlUnlinked.AddCookie(stateCookie3)
	htmlUnlinkedRec := httptest.NewRecorder()
	srv.ServeHTTP(htmlUnlinkedRec, htmlUnlinked)
	retry, err := htmlUnlinkedRec.Result().Location()
	if err != nil || htmlUnlinkedRec.Code != http.StatusSeeOther || retry.Path != "/web/enroll" || retry.Query().Get("oidc_error") != "not_linked" || retry.Query().Get("next") != "/watch/a%3Ab?t=42" {
		t.Fatalf("browser unlinked callback = %d location=%q, want 303 /web/enroll?oidc_error=not_linked", htmlUnlinkedRec.Code, htmlUnlinkedRec.Header().Get("Location"))
	}

	// Browser refusal redirects with oidc_error=refused.
	htmlRefused := httptest.NewRequest(http.MethodGet, "/api/web/oidc/callback?error=access_denied&next=/watch/untrusted", nil)
	htmlRefused.RemoteAddr = "127.0.0.1:12345"
	htmlRefused.Header.Set("Accept", "text/html")
	htmlRefusedRec := httptest.NewRecorder()
	srv.ServeHTTP(htmlRefusedRec, htmlRefused)
	if htmlRefusedRec.Code != http.StatusSeeOther || htmlRefusedRec.Header().Get("Location") != "/web/enroll?oidc_error=refused" {
		t.Fatalf("browser refused callback = %d location=%q, want 303 /web/enroll?oidc_error=refused", htmlRefusedRec.Code, htmlRefusedRec.Header().Get("Location"))
	}

	// Browser success resumes the shared destination and sets session cookies.
	relinkReq := newJSONRequest(http.MethodPost, "/api/web/oidc/links", bytes.NewReader([]byte(`{"profileID":"profile-default","subject":"user-alice"}`)))
	relinkReq.RemoteAddr = "127.0.0.1:12345"
	relinkReq.Header.Set(auth.CSRFHeader, "1")
	authorizeManager(relinkReq)
	relinkRec := httptest.NewRecorder()
	srv.ServeHTTP(relinkRec, relinkReq)
	if relinkRec.Code != http.StatusCreated {
		t.Fatalf("relink status = %d, want 201", relinkRec.Code)
	}
	startReq4 := newJSONRequest(http.MethodPost, "/api/web/oidc/start", bytes.NewReader([]byte(`{"next":"/watch/a%3Ab?t=42"}`)))
	startReq4.RemoteAddr = "127.0.0.1:12345"
	startReq4.Header.Set(auth.CSRFHeader, "1")
	startRec4 := httptest.NewRecorder()
	srv.ServeHTTP(startRec4, startReq4)
	if startRec4.Code != http.StatusOK {
		t.Fatalf("start4 status = %d, want 200", startRec4.Code)
	}
	var startBody4 struct {
		AuthorizationURL string `json:"authorizationURL"`
		State            string `json:"state"`
	}
	if err := json.Unmarshal(startRec4.Body.Bytes(), &startBody4); err != nil {
		t.Fatalf("decode start4: %v", err)
	}
	parsedAuthURL4, _ := url.Parse(startBody4.AuthorizationURL)
	lastNonce = parsedAuthURL4.Query().Get("nonce")
	var stateCookie4 *http.Cookie
	for _, c := range startRec4.Result().Cookies() {
		if c.Name == oidcStateCookieName {
			stateCookie4 = c
		}
	}
	htmlSuccess := httptest.NewRequest(http.MethodGet, "/api/web/oidc/callback?code=user-alice&state="+url.QueryEscape(startBody4.State), nil)
	htmlSuccess.RemoteAddr = "127.0.0.1:12345"
	htmlSuccess.Header.Set("Accept", "text/html,application/xhtml+xml")
	htmlSuccess.AddCookie(stateCookie4)
	htmlSuccessRec := httptest.NewRecorder()
	srv.ServeHTTP(htmlSuccessRec, htmlSuccess)
	if htmlSuccessRec.Code != http.StatusSeeOther || htmlSuccessRec.Header().Get("Location") != "/web/watch/a%3Ab?t=42" {
		t.Fatalf("browser success callback = %d location=%q, want 303 /web/watch/a%%3Ab?t=42", htmlSuccessRec.Code, htmlSuccessRec.Header().Get("Location"))
	}
	var hasSessionCookie bool
	for _, c := range htmlSuccessRec.Result().Cookies() {
		if c.Name == auth.SessionCookie && c.Value != "" {
			hasSessionCookie = true
		}
	}
	if !hasSessionCookie {
		t.Fatalf("browser success callback missing session cookie")
	}
	// A late callback may retain only the validated path, once, for a fresh login.
	lateStart := newJSONRequest(http.MethodPost, "/api/web/oidc/start", bytes.NewReader([]byte(`{"next":"/watch/a?t=42"}`)))
	lateStart.RemoteAddr = "127.0.0.1:12345"
	lateStart.Header.Set(auth.CSRFHeader, "1")
	lateRec := httptest.NewRecorder()
	srv.ServeHTTP(lateRec, lateStart)
	var expired struct {
		State     string
		ExpiresAt time.Time
	}
	if err := json.Unmarshal(lateRec.Body.Bytes(), &expired); err != nil || expired.State == "" || !expired.ExpiresAt.Equal(now.Add(10*time.Minute)) {
		t.Fatal("unexpected login response or extended sign-in lifetime")
	}
	var stateCookieLate *http.Cookie
	for _, c := range lateRec.Result().Cookies() {
		if c.Name == oidcStateCookieName {
			stateCookieLate = c
		}
	}
	if stateCookieLate == nil || stateCookieLate.MaxAge != 900 || !stateCookieLate.Expires.Equal(now.Add(15*time.Minute)) {
		t.Fatal("expected a bounded five-minute retry window after login expiry")
	}
	now = expired.ExpiresAt.Add(time.Minute)
	// Another browser starting a login prunes the store before this callback.
	if _, err := ctrl.txs.Start(ctrl.cfg.RedirectURL); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct{ kind, next string }{{"expired", "/watch/a?t=42"}, {"failed", ""}} {
		req := httptest.NewRequest(http.MethodGet, "/api/web/oidc/callback?code=user-alice&next=/watch/untrusted&state="+url.QueryEscape(expired.State), nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Accept", "text/html")
		req.AddCookie(stateCookieLate)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		location, err := rec.Result().Location()
		if err != nil || rec.Code != http.StatusSeeOther || location.Path != "/web/enroll" || location.Query().Get("oidc_error") != want.kind || location.Query().Get("next") != want.next {
			t.Fatalf("late callback = %d %q, want %v", rec.Code, rec.Header().Get("Location"), want)
		}
		for _, c := range rec.Result().Cookies() {
			if c.Name == auth.SessionCookie && c.Value != "" {
				t.Fatal("late callback issued a session")
			}
		}
	}
}

func TestOIDCStateCookiePathHonorsBaseURL(t *testing.T) {
	rootReq := httptest.NewRequest(http.MethodPost, "/api/web/oidc/start", nil)
	if got := oidcStateCookiePath(rootReq); got != "/api/web/oidc" {
		t.Fatalf("oidcStateCookiePath(no baseURL) = %q, want /api/web/oidc", got)
	}

	base, err := parseBaseURL("https://media.example/beamfall")
	if err != nil {
		t.Fatal(err)
	}
	prefixedReq := rootReq.WithContext(contextWithBaseURL(rootReq, base))
	if got := oidcStateCookiePath(prefixedReq); got != "/beamfall/api/web/oidc" {
		t.Fatalf("oidcStateCookiePath(with baseURL) = %q, want /beamfall/api/web/oidc", got)
	}

	rec := httptest.NewRecorder()
	clearOIDCStateCookie(rec, prefixedReq)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Path != "/beamfall/api/web/oidc" {
		t.Fatalf("clearOIDCStateCookie cookies = %#v, want Path=/beamfall/api/web/oidc", cookies)
	}
}

func TestOIDCReturnPath(t *testing.T) {
	for _, next := range []string{"", "//evil.test", "/watch/..", "/n/%2E", "/watch/a%2fb", "/watch/a%252fb", "/watch/a?token=x", "/n/id?t=2", "/watch/id#secret", "/watch/a%0D%0A"} {
		if got := oidcReturnPath(next); got != "/web/" {
			t.Errorf("unsafe return %q produced %q", next, got)
		}
	}
	if got := oidcReturnPath("/n/library-1"); got != "/web/n/library-1" {
		t.Errorf("library return = %q", got)
	}
}

func keepRevokedDevice(context.Context, store.DeviceID, ...store.SessionID) int { return 0 }

func TestOIDCUnlinkRevokesDevicesByDefault(t *testing.T) {
	for _, tc := range []struct {
		name, query, count string
		released           []store.DeviceID
	}{
		{"by default", "", `"revokedDevices":1`, []store.DeviceID{"dev-oidc-http"}},
		{"unless declined", "&revokeDevices=false", `"revokedDevices":0`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testOIDCUnlink(t, tc.query, tc.count, tc.released)
		})
	}
}

func testOIDCUnlink(t *testing.T, query, count string, wantReleased []store.DeviceID) {
	t.Helper()
	srv, st := newTestServerWithStore(t)
	ctx := t.Context()
	reqCtx, cancelReq := context.WithCancel(ctx)
	defer cancelReq()
	var released []store.DeviceID
	release := func(ctx context.Context, id store.DeviceID, _ ...store.SessionID) int {
		cancelReq() // a client that leaves must not stop the release
		if err := ctx.Err(); err != nil {
			t.Errorf("release context: %v", err)
		}
		device, err := st.Device(ctx, id)
		if err != nil || !device.Revoked {
			t.Errorf("released Device %q before its revocation committed: %+v, %v", id, device, err)
		}
		released = append(released, id)
		return 0
	}
	ctrl, err := NewOIDCController(oidc.ProviderConfig{
		Issuer:       "https://idp.example",
		ClientID:     "beamfall",
		ClientSecret: "secret",
		RedirectURL:  "https://beamfall.example/api/web/oidc/callback",
	}, "IdP", st, release, http.DefaultClient, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetOIDC(ctrl)

	subject := "oidc_http_unlink_0123456789"
	if err := st.LinkOIDCSubject(ctx, subject, "profile-default"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnrollOIDCSignInDevice(ctx, subject, store.Device{
		ID:         "dev-oidc-http",
		Name:       "Browser",
		SecretHash: store.HashDeviceSecret("oidc-http-secret"),
	}, "sess-oidc-http", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	if err := st.SetSessionAdminUntil(ctx, "session-manager", time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodDelete, "/api/web/oidc/links?subjectKey="+subject+query, nil).WithContext(reqCtx)
	req.RemoteAddr = "127.0.0.1:12345"
	authorizeManager(req)
	req.Header.Set("X-Beamfall-CSRF", "1")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/web/oidc/links status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), count) {
		t.Fatalf("response body = %s, want %s", rec.Body.String(), count)
	}
	if !slices.Equal(released, wantReleased) {
		t.Fatalf("released Devices = %v, want %v", released, wantReleased)
	}
	entries, err := st.ActivityEntries(ctx, store.ActivityQuery{Filter: store.LibraryFilter{AllLibraries: true}, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	var recorded []store.DeviceID
	for _, entry := range entries {
		if entry.Action != store.ActivityDeviceRevoke {
			continue
		}
		if entry.TargetType != "device" || entry.SessionID != "session-manager" || entry.ProfileID != "profile-default" {
			t.Errorf("revocation entry = %+v, want the Device as target and the admin as actor", entry)
		}
		recorded = append(recorded, store.DeviceID(entry.TargetID))
	}
	if !slices.Equal(recorded, wantReleased) {
		t.Fatalf("recorded revocations = %v, want %v", recorded, wantReleased)
	}
}
