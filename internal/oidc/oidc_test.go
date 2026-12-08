package oidc

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidateEndpointURL(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		raw      string
		loopback bool
		wantErr  error
	}{
		{name: "https host", raw: "https://auth.example.com/application/o/beamfall/", loopback: false},
		{name: "https lan ip", raw: "https://192.168.1.50:8443/realms/main", loopback: false},
		{name: "http non-loopback rejected", raw: "http://auth.example.com", loopback: true, wantErr: ErrUnsafeEndpoint},
		{name: "http localhost rejected without opt-in", raw: "http://localhost:8080", loopback: false, wantErr: ErrUnsafeEndpoint},
		{name: "http localhost allowed with opt-in", raw: "http://localhost:8080", loopback: true},
		{name: "http 127.0.0.1 allowed with opt-in", raw: "http://127.0.0.1:9000/dex", loopback: true},
		{name: "http ipv6 loopback allowed with opt-in", raw: "http://[::1]:5556", loopback: true},
		{name: "userinfo rejected", raw: "https://user:pass@auth.example.com", loopback: false, wantErr: ErrUnsafeEndpoint}, // #nosec G101 -- test URL fixture verifying userinfo rejection.
		{name: "non-http scheme rejected", raw: "file:///etc/passwd", loopback: true, wantErr: ErrUnsafeEndpoint},
		{name: "empty rejected", raw: "", loopback: false, wantErr: ErrUnsafeEndpoint},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ValidateEndpointURL(tc.raw, tc.loopback)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ValidateEndpointURL(%q, %v) error = %v, want %v", tc.raw, tc.loopback, err, tc.wantErr)
			}
		})
	}
}

func TestValidateProviderConfig(t *testing.T) {
	t.Parallel()

	cfg, err := ValidateProviderConfig(ProviderConfig{
		Issuer:   " https://idp.example.com/dex ",
		ClientID: " beamfall-web ",
		Scopes:   []string{"email", "profile", "email", "groups"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Issuer != "https://idp.example.com/dex" || cfg.ClientID != "beamfall-web" {
		t.Fatalf("unexpected trimmed fields: %+v", cfg)
	}
	wantScopes := []string{"openid", "email", "profile", "groups"}
	if strings.Join(cfg.Scopes, " ") != strings.Join(wantScopes, " ") {
		t.Fatalf("scopes = %v, want %v", cfg.Scopes, wantScopes)
	}

	if _, err := ValidateProviderConfig(ProviderConfig{
		Issuer:   "https://idp.example.com?foo=bar",
		ClientID: "beamfall",
	}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for query on issuer, got %v", err)
	}
}

func TestDiscoverAndExchange(t *testing.T) {
	t.Parallel()

	var issuer string
	var gotForm url.Values
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(DiscoveryMetadata{
			Issuer:                        issuer,
			AuthorizationEndpoint:         issuer + "/authorize",
			TokenEndpoint:                 issuer + "/token",
			JWKSURI:                       issuer + "/jwks.json",
			CodeChallengeMethodsSupported: []string{"S256"},
			ResponseTypesSupported:        []string{"code"},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotForm = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(TokenResponse{ // #nosec G117 -- synthetic test token endpoint response.
			AccessToken: "at-1",
			TokenType:   "Bearer",
			IDToken:     "header.payload.sig",
			ExpiresIn:   300,
		})
	})

	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	issuer = srv.URL

	meta, err := Discover(context.Background(), srv.Client(), issuer)
	if err != nil {
		t.Fatalf("Discover failed: %v", err)
	}
	if meta.JWKSURI != issuer+"/jwks.json" {
		t.Fatalf("JWKSURI = %q, want %q", meta.JWKSURI, issuer+"/jwks.json")
	}

	cfg := ProviderConfig{
		Issuer:       issuer,
		ClientID:     "beamfall-client",
		ClientSecret: "fixture-client-credential", // #nosec G101 -- synthetic test client parameter, not a live credential.
		RedirectURL:  "https://app.example.com/oidc/callback",
	}
	store := NewTransactionStore(5*time.Minute, nil)
	tx, err := store.Start("")
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	authURL, err := AuthorizeURL(cfg, meta, tx)
	if err != nil {
		t.Fatalf("AuthorizeURL failed: %v", err)
	}
	parsedAuth, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("url.Parse(authURL): %v", err)
	}
	q := parsedAuth.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != tx.CodeChallenge {
		t.Fatalf("PKCE query mismatch: %v", q)
	}
	expectedChallenge, err := PKCEChallenge(tx.CodeVerifier)
	if err != nil || expectedChallenge != tx.CodeChallenge {
		t.Fatalf("PKCEChallenge mismatch: got %q/%v, want %q", expectedChallenge, err, tx.CodeChallenge)
	}

	tokResp, err := ExchangeCode(context.Background(), srv.Client(), cfg, meta, "auth-code-1", tx)
	if err != nil {
		t.Fatalf("ExchangeCode failed: %v", err)
	}
	if tokResp.IDToken != "header.payload.sig" {
		t.Fatalf("unexpected IDToken %q", tokResp.IDToken)
	}
	if gotForm.Get("code_verifier") != tx.CodeVerifier || gotForm.Get("grant_type") != "authorization_code" {
		t.Fatalf("unexpected token form values: %v", gotForm)
	}
}

func TestDiscoverRejections(t *testing.T) {
	t.Parallel()

	t.Run("issuer mismatch", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			const wrongIssuer = "https://wrong-issuer.example.com"
			_ = json.NewEncoder(w).Encode(DiscoveryMetadata{
				Issuer:                wrongIssuer,
				AuthorizationEndpoint: wrongIssuer + "/auth",
				TokenEndpoint:         wrongIssuer + "/token",
				JWKSURI:               wrongIssuer + "/jwks",
			})
		}))
		defer srv.Close()

		_, err := Discover(context.Background(), srv.Client(), srv.URL)
		if !errors.Is(err, ErrDiscoveryFailed) {
			t.Fatalf("expected ErrDiscoveryFailed, got %v", err)
		}
	})

	t.Run("missing S256 support", func(t *testing.T) {
		t.Parallel()
		var srv *httptest.Server
		srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(DiscoveryMetadata{
				Issuer:                        srv.URL,
				AuthorizationEndpoint:         srv.URL + "/auth",
				TokenEndpoint:                 srv.URL + "/token",
				JWKSURI:                       srv.URL + "/jwks",
				CodeChallengeMethodsSupported: []string{"plain"},
			})
		}))
		defer srv.Close()

		_, err := Discover(context.Background(), srv.Client(), srv.URL)
		if !errors.Is(err, ErrDiscoveryFailed) {
			t.Fatalf("expected ErrDiscoveryFailed, got %v", err)
		}
	})
}

func TestTransactionStoreSingleUseExpiryAndConcurrency(t *testing.T) {
	t.Parallel()

	var nowMu sync.Mutex
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	store := NewTransactionStore(2*time.Minute, clock)
	tx, err := store.Start("https://app.example.com/callback")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	const workers = 16
	var wg sync.WaitGroup
	var wins atomic.Int32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got, err := store.Consume(tx.State); err == nil && got.State == tx.State {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()

	if wins.Load() != 1 {
		t.Fatalf("expected exactly 1 Consume winner, got %d", wins.Load())
	}
	if _, err := store.Consume(tx.State); !errors.Is(err, ErrInvalidTransaction) {
		t.Fatalf("replay expected ErrInvalidTransaction, got %v", err)
	}

	txExp, err := store.Start("https://app.example.com/callback")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	nowMu.Lock()
	now = now.Add(3 * time.Minute)
	nowMu.Unlock()

	if _, err := store.Consume(txExp.State); !errors.Is(err, ErrExpiredTransaction) {
		t.Fatalf("expired expected ErrExpiredTransaction, got %v", err)
	}
}

func TestSubjectKey(t *testing.T) {
	t.Parallel()

	k1, err := SubjectKey("https://auth.example.com", "user-123")
	if err != nil {
		t.Fatalf("SubjectKey: %v", err)
	}
	k2, err := SubjectKey("https://auth.example.com", "user-123")
	if err != nil || k1 != k2 {
		t.Fatalf("expected deterministic SubjectKey: %q vs %q (%v)", k1, k2, err)
	}
	// Delimiter boundary must not collide across issuer/subject boundary.
	a, err := SubjectKey("https://a|b", "c")
	if err != nil {
		t.Fatalf("SubjectKey a: %v", err)
	}
	b, err := SubjectKey("https://a", "b|c")
	if err != nil {
		t.Fatalf("SubjectKey b: %v", err)
	}
	if a == b {
		t.Fatalf("expected distinct keys across issuer/subject boundary, both = %q", a)
	}
	if _, err := SubjectKey("", "sub"); !errors.Is(err, ErrInvalidClaims) {
		t.Fatalf("expected ErrInvalidClaims on empty issuer, got %v", err)
	}
}

func TestVerifierAlgorithmsAndSecurity(t *testing.T) {
	t.Parallel()

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	weakRSA, err := rsa.GenerateKey(rand.Reader, 1024) // #nosec G403 -- intentionally weak 1024-bit RSA key to verify rejection of keys < 2048 bits.
	if err != nil {
		t.Fatalf("rsa.GenerateKey 1024: %v", err)
	}
	ec256Key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa P256: %v", err)
	}
	ec384Key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa P384: %v", err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519: %v", err)
	}

	var nowMu sync.RWMutex
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	var jwksMu sync.RWMutex
	jwksEntries := []jwkEntry{
		rsaJWK("rsa-1", "RS256", &rsaKey.PublicKey),
		rsaJWK("pss-1", "PS256", &rsaKey.PublicKey),
		ecJWK(t, "ec-256", "ES256", &ec256Key.PublicKey, 32),
		ecJWK(t, "ec-384", "ES384", &ec384Key.PublicKey, 48),
		{Kty: "OKP", Use: "sig", Alg: "EdDSA", Kid: "ed-1", Crv: "Ed25519", X: base64.RawURLEncoding.EncodeToString(edPub)},
		rsaJWK("weak-rsa", "RS256", &weakRSA.PublicKey),
		// Off-curve EC key must be ignored by parseJWK.
		{
			Kty: "EC", Use: "sig", Alg: "ES256", Kid: "bad-ec", Crv: "P-256",
			X: base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
			Y: base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
		},
	}

	var jwksFetches atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jwksFetches.Add(1)
		jwksMu.RLock()
		doc := jwksDocument{Keys: append([]jwkEntry(nil), jwksEntries...)}
		jwksMu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	}))
	defer srv.Close()

	issuer := srv.URL
	clientID := "beamfall-client"
	verifier, err := NewVerifier(VerifierConfig{
		Issuer:             issuer,
		ClientID:           clientID,
		JWKSURI:            srv.URL + "/jwks.json",
		CacheTTL:           30 * time.Minute,
		MinRefreshInterval: 30 * time.Second,
		ClockSkew:          time.Minute,
		Client:             srv.Client(),
		Clock: func() time.Time {
			nowMu.RLock()
			defer nowMu.RUnlock()
			return now
		},
	})
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}

	baseClaims := map[string]any{
		"iss":   issuer,
		"sub":   "user-42",
		"aud":   clientID,
		"exp":   now.Add(5 * time.Minute).Unix(),
		"iat":   now.Unix(),
		"nonce": "nonce-abc",
		"email": "user@example.com",
	}

	// 1. All supported asymmetric families pass.
	signedTokens := []struct {
		name  string
		token string
	}{
		{"RS256", signTestJWT(t, "RS256", "rsa-1", nil, baseClaims, rsaKey)},
		{"PS256", signTestJWT(t, "PS256", "pss-1", nil, baseClaims, rsaKey)},
		{"ES256", signTestJWT(t, "ES256", "ec-256", nil, baseClaims, ec256Key)},
		{"ES384", signTestJWT(t, "ES384", "ec-384", nil, baseClaims, ec384Key)},
		{"EdDSA", signTestJWT(t, "EdDSA", "ed-1", nil, baseClaims, edPriv)},
	}
	for _, tc := range signedTokens {
		claims, err := verifier.VerifyIDToken(context.Background(), tc.token, "nonce-abc")
		if err != nil {
			t.Fatalf("%s verify failed: %v", tc.name, err)
		}
		if claims.Subject != "user-42" || claims.Email != "user@example.com" {
			t.Fatalf("%s unexpected claims: %+v", tc.name, claims)
		}
	}
	if fetches := jwksFetches.Load(); fetches != 1 {
		t.Fatalf("expected 1 cached JWKS fetch across 5 verifies, got %d", fetches)
	}

	// 2. Reject alg=none, alg=HS256, embedded jwk/jku/x5u/x5c/crit, weak keys, bad claims.
	rsaDER := base64.RawURLEncoding.EncodeToString(rsaKey.N.Bytes())
	hsTok := signTestHMAC(t, baseClaims, []byte(rsaDER))
	noneTok := signTestNone(t, baseClaims)
	jwkAttackTok := signTestJWT(t, "EdDSA", "ed-1", map[string]any{"jwk": map[string]string{"kty": "OKP"}}, baseClaims, edPriv)
	jkuAttackTok := signTestJWT(t, "EdDSA", "ed-1", map[string]any{"jku": "https://attacker.example/jwks"}, baseClaims, edPriv)
	x5uAttackTok := signTestJWT(t, "EdDSA", "ed-1", map[string]any{"x5u": "https://attacker.example/cert"}, baseClaims, edPriv)
	x5cAttackTok := signTestJWT(t, "EdDSA", "ed-1", map[string]any{"x5c": []string{"AAAA"}}, baseClaims, edPriv)
	critAttackTok := signTestJWT(t, "EdDSA", "ed-1", map[string]any{"crit": []string{"exp"}}, baseClaims, edPriv)
	weakRSATok := signTestJWT(t, "RS256", "weak-rsa", nil, baseClaims, weakRSA)
	badCurveTok := signTestJWT(t, "ES256", "bad-ec", nil, baseClaims, ec256Key)

	wrongIssClaims := cloneClaims(baseClaims, map[string]any{"iss": "https://evil.example"})
	expiredClaims := cloneClaims(baseClaims, map[string]any{"exp": now.Add(-5 * time.Minute).Unix()})
	multiAudNoAzp := cloneClaims(baseClaims, map[string]any{"aud": []string{clientID, "other-app"}})
	multiAudWithAzp := cloneClaims(baseClaims, map[string]any{"aud": []string{clientID, "other-app"}, "azp": clientID})

	rejects := []struct {
		name    string
		tok     string
		nonce   string
		wantErr error
	}{
		{"alg=none", noneTok, "nonce-abc", ErrUnsupportedAlg},
		{"alg=HS256", hsTok, "nonce-abc", ErrUnsupportedAlg},
		{"embedded jwk", jwkAttackTok, "nonce-abc", ErrUntrustedKeyHeader},
		{"remote jku", jkuAttackTok, "nonce-abc", ErrUntrustedKeyHeader},
		{"remote x5u", x5uAttackTok, "nonce-abc", ErrUntrustedKeyHeader},
		{"embedded x5c", x5cAttackTok, "nonce-abc", ErrUntrustedKeyHeader},
		{"crit header", critAttackTok, "nonce-abc", ErrUntrustedKeyHeader},
		{"weak rsa <2048", weakRSATok, "nonce-abc", ErrUnknownKeyID},
		{"off-curve ec rejected", badCurveTok, "nonce-abc", ErrUnknownKeyID},
		{"wrong nonce", signedTokens[0].token, "wrong-nonce", ErrInvalidClaims},
		{"wrong issuer", signTestJWT(t, "EdDSA", "ed-1", nil, wrongIssClaims, edPriv), "nonce-abc", ErrInvalidClaims},
		{"expired token", signTestJWT(t, "EdDSA", "ed-1", nil, expiredClaims, edPriv), "nonce-abc", ErrInvalidClaims},
		{"multi aud without azp", signTestJWT(t, "EdDSA", "ed-1", nil, multiAudNoAzp, edPriv), "nonce-abc", ErrInvalidClaims},
	}
	for _, tc := range rejects {
		if _, err := verifier.VerifyIDToken(context.Background(), tc.tok, tc.nonce); !errors.Is(err, tc.wantErr) {
			t.Fatalf("%s: got err=%v, want %v", tc.name, err, tc.wantErr)
		}
	}
	if fetches := jwksFetches.Load(); fetches != 2 {
		t.Fatalf("expected 2 JWKS fetches after unknown-kid rate limit, got %d", fetches)
	}

	// Valid multi-audience with matching azp succeeds.
	if _, err := verifier.VerifyIDToken(context.Background(), signTestJWT(t, "EdDSA", "ed-1", nil, multiAudWithAzp, edPriv), "nonce-abc"); err != nil {
		t.Fatalf("multi-aud with matching azp failed: %v", err)
	}

	// 3. Key rotation triggers a rate-limited JWKS refresh, then concurrent verification passes.
	edPub2, edPriv2, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519 #2: %v", err)
	}
	jwksMu.Lock()
	jwksEntries = append(jwksEntries, jwkEntry{
		Kty: "OKP", Use: "sig", Alg: "EdDSA", Kid: "ed-2", Crv: "Ed25519",
		X: base64.RawURLEncoding.EncodeToString(edPub2),
	})
	jwksMu.Unlock()

	nowMu.Lock()
	now = now.Add(time.Minute)
	nowMu.Unlock()

	rotatedTok := signTestJWT(t, "EdDSA", "ed-2", nil, baseClaims, edPriv2)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := verifier.VerifyIDToken(context.Background(), rotatedTok, "nonce-abc"); err != nil {
				t.Errorf("concurrent rotated verify failed: %v", err)
			}
		}()
	}
	wg.Wait()

	if fetches := jwksFetches.Load(); fetches != 3 {
		t.Fatalf("expected 3 JWKS fetches after rotation with rate limit, got %d", fetches)
	}

	// Subsequent unknown kid within cooldown does not trigger another fetch.
	unknownTok := signTestJWT(t, "EdDSA", "ed-missing", nil, baseClaims, edPriv2)
	if _, err := verifier.VerifyIDToken(context.Background(), unknownTok, "nonce-abc"); !errors.Is(err, ErrUnknownKeyID) {
		t.Fatalf("expected ErrUnknownKeyID, got %v", err)
	}
	if fetches := jwksFetches.Load(); fetches != 3 {
		t.Fatalf("rate-limit should keep JWKS fetches at 3, got %d", fetches)
	}
}

func cloneClaims(src, overrides map[string]any) map[string]any {
	out := make(map[string]any, len(src)+len(overrides))
	for k, v := range src {
		out[k] = v
	}
	for k, v := range overrides {
		out[k] = v
	}
	return out
}

func rsaJWK(kid, alg string, pub *rsa.PublicKey) jwkEntry {
	e := big.NewInt(int64(pub.E)).Bytes()
	return jwkEntry{
		Kty: "RSA",
		Use: "sig",
		Alg: alg,
		Kid: kid,
		N:   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(e),
	}
}

func ecJWK(t *testing.T, kid, alg string, pub *ecdsa.PublicKey, coordLen int) jwkEntry {
	t.Helper()
	raw, err := pub.Bytes()
	if err != nil {
		t.Fatalf("pub.Bytes: %v", err)
	}
	if len(raw) != 1+2*coordLen {
		t.Fatalf("unexpected EC key length %d, want %d", len(raw), 1+2*coordLen)
	}
	xb := raw[1 : 1+coordLen]
	yb := raw[1+coordLen:]
	crv := "P-256"
	switch coordLen {
	case 48:
		crv = "P-384"
	case 66:
		crv = "P-521"
	}
	return jwkEntry{
		Kty: "EC",
		Use: "sig",
		Alg: alg,
		Kid: kid,
		Crv: crv,
		X:   base64.RawURLEncoding.EncodeToString(xb),
		Y:   base64.RawURLEncoding.EncodeToString(yb),
	}
}

func signTestJWT(t *testing.T, alg, kid string, extra map[string]any, claims map[string]any, signer any) string {
	t.Helper()
	hdr := map[string]any{"alg": alg, "typ": "JWT", "kid": kid}
	for k, v := range extra {
		hdr[k] = v
	}
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)

	var sig []byte
	switch alg {
	case "RS256":
		sum := sha256.Sum256([]byte(signingInput))
		sig, err = rsa.SignPKCS1v15(rand.Reader, signer.(*rsa.PrivateKey), crypto.SHA256, sum[:])
	case "PS256":
		sum := sha256.Sum256([]byte(signingInput))
		sig, err = rsa.SignPSS(rand.Reader, signer.(*rsa.PrivateKey), crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	case "ES256":
		sum := sha256.Sum256([]byte(signingInput))
		r, s, signErr := ecdsa.Sign(rand.Reader, signer.(*ecdsa.PrivateKey), sum[:])
		if signErr != nil {
			t.Fatalf("ecdsa.Sign ES256: %v", signErr)
		}
		sig = make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
	case "ES384":
		sum := sha512.Sum384([]byte(signingInput))
		r, s, signErr := ecdsa.Sign(rand.Reader, signer.(*ecdsa.PrivateKey), sum[:])
		if signErr != nil {
			t.Fatalf("ecdsa.Sign ES384: %v", signErr)
		}
		sig = make([]byte, 96)
		r.FillBytes(sig[:48])
		s.FillBytes(sig[48:])
	case "EdDSA":
		sig = ed25519.Sign(signer.(ed25519.PrivateKey), []byte(signingInput))
	default:
		t.Fatalf("unsupported test alg %s", alg)
	}
	if err != nil {
		t.Fatalf("sign %s: %v", alg, err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func signTestHMAC(t *testing.T, claims map[string]any, key []byte) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "HS256", "typ": "JWT", "kid": "rsa-1"})
	claimsJSON, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(input))
	return input + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func signTestNone(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "none", "typ": "JWT"})
	claimsJSON, _ := json.Marshal(claims)
	return base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON) + ".fakesig"
}

type staticOIDCResolver map[string][]net.IPAddr

func (r staticOIDCResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	return r[host], nil
}

// TestOIDCHardenedHTTPClient sends a real request through the production
// OIDC client to a loopback provider and proves its SSRF and redirect policy.
//
// io:egress-oidc-provider
func TestOIDCHardenedHTTPClient(t *testing.T) {
	t.Parallel()

	strict := NewHTTPClient(false)
	tr, ok := strict.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Transport = %T, want *http.Transport", strict.Transport)
	}
	if tr.Proxy != nil {
		t.Fatal("expected Proxy to be nil")
	}
	req, err := http.NewRequest(http.MethodGet, "https://issuer.example.com/.well-known/openid-configuration", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := strict.CheckRedirect(req, []*http.Request{req}); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("CheckRedirect = %v, want http.ErrUseLastResponse", err)
	}

	resolver := staticOIDCResolver{
		"public.example.com": {{IP: net.ParseIP("93.184.216.34")}},
		"rebind.example.com": {{IP: net.ParseIP("169.254.169.254")}},
		"private.example":    {{IP: net.ParseIP("10.0.0.5")}},
		"localhost":          {{IP: net.ParseIP("127.0.0.1")}},
		"evil.nip.io":        {{IP: net.ParseIP("127.0.0.1")}},
	}
	dialStrict := safeOIDCDialContext(&net.Dialer{Timeout: 50 * time.Millisecond}, resolver, false)
	for _, blocked := range []string{
		"169.254.169.254:443",
		"10.0.0.1:443",
		"127.0.0.1:443",
		"[::1]:443",
		"[::ffff:127.0.0.1]:443",
		"localhost:443",
		"rebind.example.com:443",
		"private.example:443",
		"evil.nip.io:443",
	} {
		if conn, dialErr := dialStrict(context.Background(), "tcp", blocked); dialErr == nil {
			_ = conn.Close()
			t.Fatalf("expected strict OIDC dialer to reject %s", blocked)
		}
	}

	// With AllowInsecureLoopback=true, loopback hosts (localhost / 127.0.0.1) are reachable
	// while non-loopback private/metadata IPs and non-loopback hostnames resolving to 127.0.0.1 stay blocked.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://169.254.169.254/", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"issuer":"` + "http://" + r.Host + `"}`)) // #nosec G705 -- test httptest server JSON response
	}))
	defer srv.Close()

	loopbackClient := NewHTTPClient(true)
	resp, err := loopbackClient.Get(srv.URL + "/redirect")
	if err != nil {
		t.Fatalf("loopback Get /redirect failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("loopback Get /redirect status = %d, want 302 without following redirect", resp.StatusCode)
	}

	dialLoopback := safeOIDCDialContext(&net.Dialer{Timeout: 50 * time.Millisecond}, resolver, true)
	for _, stillBlocked := range []string{
		"169.254.169.254:443",
		"192.168.1.10:443",
		"rebind.example.com:443",
		"evil.nip.io:443",
	} {
		if conn, dialErr := dialLoopback(context.Background(), "tcp", stillBlocked); dialErr == nil {
			_ = conn.Close()
			t.Fatalf("expected loopback OIDC dialer to block %s", stillBlocked)
		}
	}
}
