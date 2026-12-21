// Package oidc implements first-party OpenID Connect Single Sign-On
// primitives using only the Go standard library: strict discovery document
// validation, single-use PKCE S256 authorization transactions, bounded JWKS
// caching with rate-limited key rotation refresh, strict asymmetric ID-token
// verification, authorization-code exchange, and collision-free external subject
// identity keys.
package oidc

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// MaxDiscoveryBytes bounds an OIDC discovery document response body.
	MaxDiscoveryBytes = 256 << 10
	// MaxJWKSBytes bounds a remote JWKS response body.
	MaxJWKSBytes = 1 << 20
	// MaxTokenResponseBytes bounds an OAuth token endpoint response body.
	MaxTokenResponseBytes = 512 << 10

	// DefaultTransactionTTL is the default validity window for a pending login transaction.
	DefaultTransactionTTL = 10 * time.Minute
	// MaxTransactionTTL caps the configured transaction lifetime.
	MaxTransactionTTL = 30 * time.Minute
	// MaxPendingTransactions bounds in-memory pending PKCE states against abuse.
	MaxPendingTransactions = 4096

	// DefaultJWKSCacheTTL is how long fetched signing keys remain fresh before normal refresh.
	DefaultJWKSCacheTTL = 1 * time.Hour
	// MinJWKSRefreshInterval rate-limits forced JWKS refreshes triggered by an unfamiliar key ID.
	MinJWKSRefreshInterval = 30 * time.Second

	// DefaultClockSkew allows minor wall-clock drift when verifying exp, nbf, and iat claims.
	DefaultClockSkew = 2 * time.Minute
	// MaxClockSkew caps configurable clock skew tolerance.
	MaxClockSkew = 5 * time.Minute

	// MinPKCEVerifierLen and MaxPKCEVerifierLen follow RFC 7636 section 4.1.
	MinPKCEVerifierLen = 43
	MaxPKCEVerifierLen = 128

	// MinRSABits rejects weak RSA keys below 2048 bits.
	MinRSABits = 2048

	defaultHTTPTimeout = 10 * time.Second
)

var (
	ErrInvalidConfig      = errors.New("oidc: invalid configuration")
	ErrUnsafeEndpoint     = errors.New("oidc: unsafe endpoint URL")
	ErrDiscoveryFailed    = errors.New("oidc: discovery validation failed")
	ErrInvalidTransaction = errors.New("oidc: invalid or consumed login transaction")
	ErrExpiredTransaction = errors.New("oidc: expired login transaction")
	ErrTokenExchange      = errors.New("oidc: authorization code exchange failed")
	ErrInvalidToken       = errors.New("oidc: invalid ID token")
	ErrUnsupportedAlg     = errors.New("oidc: unsupported signing algorithm")
	ErrUntrustedKeyHeader = errors.New("oidc: untrusted key or extension header in token")
	ErrUnknownKeyID       = errors.New("oidc: signing key ID not found in JWKS")
	ErrInvalidClaims      = errors.New("oidc: invalid ID token claims")
)

// ProviderConfig describes a configured OIDC identity provider.
type ProviderConfig struct {
	Issuer                string
	ClientID              string
	ClientSecret          string `json:"-"`
	RedirectURL           string
	Scopes                []string
	AllowInsecureLoopback bool
}

// DiscoveryMetadata captures the subset of OIDC Provider Metadata required for
// Authorization Code + PKCE S256 login and ID token verification.
type DiscoveryMetadata struct {
	Issuer                        string   `json:"issuer"`
	AuthorizationEndpoint         string   `json:"authorization_endpoint"`
	TokenEndpoint                 string   `json:"token_endpoint"`
	JWKSURI                       string   `json:"jwks_uri"`
	UserinfoEndpoint              string   `json:"userinfo_endpoint,omitempty"`
	CodeChallengeMethodsSupported []string `json:"code_challenge_methods_supported,omitempty"`
	ResponseTypesSupported        []string `json:"response_types_supported,omitempty"`
}

// ValidateProviderConfig validates and normalizes a ProviderConfig.
func ValidateProviderConfig(cfg ProviderConfig) (ProviderConfig, error) {
	cfg.Issuer = strings.TrimSpace(cfg.Issuer)
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.RedirectURL = strings.TrimSpace(cfg.RedirectURL)

	if cfg.Issuer == "" || cfg.ClientID == "" || hasControlChars(cfg.ClientID) {
		return ProviderConfig{}, ErrInvalidConfig
	}
	u, err := ValidateEndpointURL(cfg.Issuer, cfg.AllowInsecureLoopback)
	if err != nil {
		return ProviderConfig{}, err
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return ProviderConfig{}, ErrInvalidConfig
	}
	if cfg.RedirectURL != "" {
		if _, err := ValidateEndpointURL(cfg.RedirectURL, cfg.AllowInsecureLoopback); err != nil {
			return ProviderConfig{}, err
		}
	}

	scopes := make([]string, 0, len(cfg.Scopes)+3)
	seen := make(map[string]struct{}, len(cfg.Scopes)+3)
	addScope := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || hasControlChars(s) {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		scopes = append(scopes, s)
	}
	addScope("openid")
	if len(cfg.Scopes) == 0 {
		addScope("profile")
		addScope("email")
	} else {
		for _, s := range cfg.Scopes {
			addScope(s)
		}
	}
	cfg.Scopes = scopes
	return cfg, nil
}

// ValidateEndpointURL ensures an OIDC endpoint URL uses https (or http only on
// loopback hosts when allowInsecureLoopback is true) and contains no userinfo.
func ValidateEndpointURL(rawURL string, allowInsecureLoopback bool) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || hasControlChars(rawURL) {
		return nil, ErrUnsafeEndpoint
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, ErrUnsafeEndpoint
	}
	host := u.Hostname()
	if host == "" {
		return nil, ErrUnsafeEndpoint
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return u, nil
	case "http":
		if allowInsecureLoopback && isLoopbackHost(host) {
			return u, nil
		}
		return nil, ErrUnsafeEndpoint
	default:
		return nil, ErrUnsafeEndpoint
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return addr.IsLoopback()
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// DiscoverOption customizes OIDC discovery behavior.
type DiscoverOption func(*discoverOpts)

type discoverOpts struct {
	allowInsecureLoopback bool
}

// WithInsecureLoopback permits plain HTTP endpoints exclusively on loopback
// addresses during local development and tests.
func WithInsecureLoopback(allow bool) DiscoverOption {
	return func(o *discoverOpts) {
		o.allowInsecureLoopback = allow
	}
}

// Discover fetches and validates the OpenID Connect provider configuration from
// <issuer>/.well-known/openid-configuration.
func Discover(ctx context.Context, client *http.Client, issuer string, opts ...DiscoverOption) (DiscoveryMetadata, error) {
	var o discoverOpts
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	issuer = strings.TrimSpace(issuer)
	u, err := ValidateEndpointURL(issuer, o.allowInsecureLoopback)
	if err != nil {
		return DiscoveryMetadata{}, err
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return DiscoveryMetadata{}, ErrDiscoveryFailed
	}

	discoveryURL := strings.TrimRight(issuer, "/") + "/.well-known/openid-configuration"
	parsedDiscovery, err := ValidateEndpointURL(discoveryURL, o.allowInsecureLoopback)
	if err != nil {
		return DiscoveryMetadata{}, err
	}

	if client == nil {
		client = NewHTTPClient(o.allowInsecureLoopback)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedDiscovery.String(), nil)
	if err != nil {
		return DiscoveryMetadata{}, fmt.Errorf("%w: %v", ErrDiscoveryFailed, err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req) // #nosec G704 -- discovery URL scheme, userinfo, and loopback rules are validated via ValidateEndpointURL.
	if err != nil {
		return DiscoveryMetadata{}, fmt.Errorf("%w: %v", ErrDiscoveryFailed, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return DiscoveryMetadata{}, fmt.Errorf("%w: unexpected HTTP status %d", ErrDiscoveryFailed, resp.StatusCode)
	}

	body, err := readBounded(resp.Body, MaxDiscoveryBytes)
	if err != nil {
		return DiscoveryMetadata{}, fmt.Errorf("%w: %v", ErrDiscoveryFailed, err)
	}

	var meta DiscoveryMetadata
	if err := json.Unmarshal(body, &meta); err != nil {
		return DiscoveryMetadata{}, fmt.Errorf("%w: invalid JSON: %v", ErrDiscoveryFailed, err)
	}
	if meta.Issuer != issuer {
		return DiscoveryMetadata{}, fmt.Errorf("%w: issuer mismatch", ErrDiscoveryFailed)
	}
	if _, err := ValidateEndpointURL(meta.AuthorizationEndpoint, o.allowInsecureLoopback); err != nil {
		return DiscoveryMetadata{}, fmt.Errorf("%w: invalid authorization_endpoint: %v", ErrDiscoveryFailed, err)
	}
	if _, err := ValidateEndpointURL(meta.TokenEndpoint, o.allowInsecureLoopback); err != nil {
		return DiscoveryMetadata{}, fmt.Errorf("%w: invalid token_endpoint: %v", ErrDiscoveryFailed, err)
	}
	if _, err := ValidateEndpointURL(meta.JWKSURI, o.allowInsecureLoopback); err != nil {
		return DiscoveryMetadata{}, fmt.Errorf("%w: invalid jwks_uri: %v", ErrDiscoveryFailed, err)
	}
	if meta.UserinfoEndpoint != "" {
		if _, err := ValidateEndpointURL(meta.UserinfoEndpoint, o.allowInsecureLoopback); err != nil {
			return DiscoveryMetadata{}, fmt.Errorf("%w: invalid userinfo_endpoint: %v", ErrDiscoveryFailed, err)
		}
	}
	if len(meta.CodeChallengeMethodsSupported) > 0 && !slices.Contains(meta.CodeChallengeMethodsSupported, "S256") {
		return DiscoveryMetadata{}, fmt.Errorf("%w: provider does not support PKCE S256", ErrDiscoveryFailed)
	}
	if len(meta.ResponseTypesSupported) > 0 && !slices.Contains(meta.ResponseTypesSupported, "code") {
		return DiscoveryMetadata{}, fmt.Errorf("%w: provider does not support response_type=code", ErrDiscoveryFailed)
	}
	return meta, nil
}

// PKCEChallenge validates a PKCE verifier per RFC 7636 section 4.1 and computes
// its S256 code_challenge.
func PKCEChallenge(verifier string) (string, error) {
	if len(verifier) < MinPKCEVerifierLen || len(verifier) > MaxPKCEVerifierLen {
		return "", ErrInvalidConfig
	}
	for i := 0; i < len(verifier); i++ {
		c := verifier[i]
		isUnreserved := (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '.' || c == '_' || c == '~'
		if !isUnreserved {
			return "", ErrInvalidConfig
		}
	}
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// AuthTransaction holds the ephemeral parameters created before redirecting a
// user to the identity provider's authorization endpoint.
type AuthTransaction struct {
	State         string
	Nonce         string
	CodeVerifier  string `json:"-"`
	CodeChallenge string
	RedirectURL   string
	ReturnPath    string `json:"-"`
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

// RetryUntil bounds the lifetime of the state cookie and local navigation
// hint only. Authentication always ends at ExpiresAt.
func (tx AuthTransaction) RetryUntil() time.Time {
	if tx.ReturnPath == "" || tx.ReturnPath == "/web/" {
		return tx.ExpiresAt
	}
	return tx.ExpiresAt.Add(5 * time.Minute)
}

// TransactionStore issues and validates single-use PKCE S256 login
// transactions in memory with bounded capacity and automatic expiration pruning.
type TransactionStore struct {
	mu      sync.Mutex
	ttl     time.Duration
	clock   func() time.Time
	entries map[string]AuthTransaction
}

// NewTransactionStore creates a bounded in-memory TransactionStore.
func NewTransactionStore(ttl time.Duration, clock func() time.Time) *TransactionStore {
	if ttl <= 0 {
		ttl = DefaultTransactionTTL
	}
	if ttl > MaxTransactionTTL {
		ttl = MaxTransactionTTL
	}
	if clock == nil {
		clock = time.Now
	}
	return &TransactionStore{
		ttl:     ttl,
		clock:   clock,
		entries: make(map[string]AuthTransaction),
	}
}

// Start allocates a cryptographically random state, nonce, and PKCE S256
// verifier/challenge pair and records the transaction until Consume or TTL expiry.
func (s *TransactionStore) Start(redirectURL string) (AuthTransaction, error) {
	return s.StartWithReturnPath(redirectURL, "")
}

// StartWithReturnPath binds a caller-validated local destination to this
// single-use transaction. It is never sent to the identity provider.
func (s *TransactionStore) StartWithReturnPath(redirectURL, returnPath string) (AuthTransaction, error) {
	state, err := randomURLToken(32)
	if err != nil {
		return AuthTransaction{}, err
	}
	nonce, err := randomURLToken(32)
	if err != nil {
		return AuthTransaction{}, err
	}
	verifier, err := randomURLToken(32) // 32 raw bytes base64url = 43 chars (>= MinPKCEVerifierLen)
	if err != nil {
		return AuthTransaction{}, err
	}
	challenge, err := PKCEChallenge(verifier)
	if err != nil {
		return AuthTransaction{}, err
	}

	now := s.clock().UTC()
	tx := AuthTransaction{
		State:         state,
		Nonce:         nonce,
		CodeVerifier:  verifier,
		CodeChallenge: challenge,
		RedirectURL:   strings.TrimSpace(redirectURL),
		ReturnPath:    returnPath,
		CreatedAt:     now,
		ExpiresAt:     now.Add(s.ttl),
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.pruneLocked(now)
	if len(s.entries) >= MaxPendingTransactions {
		s.evictOldestLocked()
	}
	s.entries[state] = tx
	return tx, nil
}

// Consume atomically removes and returns the transaction for state. A state may
// only be consumed once. On expiry, return only the local retry destination
// alongside ErrExpiredTransaction. Never return expired login material.
func (s *TransactionStore) Consume(state string) (AuthTransaction, error) {
	if state == "" {
		return AuthTransaction{}, ErrInvalidTransaction
	}
	now := s.clock().UTC()

	s.mu.Lock()
	tx, ok := s.entries[state]
	if ok {
		delete(s.entries, state)
	}
	s.mu.Unlock()

	if !ok {
		return AuthTransaction{}, ErrInvalidTransaction
	}
	if tx.State == "" || !now.Before(tx.ExpiresAt) {
		if !now.Before(tx.RetryUntil()) {
			return AuthTransaction{}, ErrExpiredTransaction
		}
		return AuthTransaction{ReturnPath: tx.ReturnPath}, ErrExpiredTransaction
	}
	return tx, nil
}

// Count reports the number of currently stored non-pruned entries.
func (s *TransactionStore) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(s.clock().UTC())
	return len(s.entries)
}

func (s *TransactionStore) pruneLocked(now time.Time) {
	for k, tx := range s.entries {
		if !now.Before(tx.RetryUntil()) {
			delete(s.entries, k)
		} else if !now.Before(tx.ExpiresAt) {
			// Keep the hint under the same capacity bound, without any login material.
			s.entries[k] = AuthTransaction{ReturnPath: tx.ReturnPath, ExpiresAt: tx.ExpiresAt}
		}
	}
}

func (s *TransactionStore) evictOldestLocked() {
	var oldestKey string
	var oldestTime time.Time
	first := true
	for k, tx := range s.entries {
		if first || tx.CreatedAt.Before(oldestTime) {
			oldestKey = k
			oldestTime = tx.CreatedAt
			first = false
		}
	}
	if oldestKey != "" {
		delete(s.entries, oldestKey)
	}
}

// AuthorizeURL builds the identity provider authorization redirect URL bound to
// the transaction's state, nonce, and PKCE S256 challenge.
func AuthorizeURL(cfg ProviderConfig, meta DiscoveryMetadata, tx AuthTransaction) (string, error) {
	cfg, err := ValidateProviderConfig(cfg)
	if err != nil {
		return "", err
	}
	authURL, err := ValidateEndpointURL(meta.AuthorizationEndpoint, cfg.AllowInsecureLoopback)
	if err != nil {
		return "", err
	}
	redirect := tx.RedirectURL
	if redirect == "" {
		redirect = cfg.RedirectURL
	}
	if _, err := ValidateEndpointURL(redirect, cfg.AllowInsecureLoopback); err != nil {
		return "", ErrInvalidConfig
	}
	if tx.State == "" || tx.Nonce == "" || tx.CodeChallenge == "" {
		return "", ErrInvalidTransaction
	}

	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", redirect)
	q.Set("scope", strings.Join(cfg.Scopes, " "))
	q.Set("state", tx.State)
	q.Set("nonce", tx.Nonce)
	q.Set("code_challenge", tx.CodeChallenge)
	q.Set("code_challenge_method", "S256")
	authURL.RawQuery = q.Encode()
	return authURL.String(), nil
}

// TokenResponse represents a decoded response from an OIDC token endpoint.
type TokenResponse struct {
	AccessToken string `json:"access_token,omitempty"`
	TokenType   string `json:"token_type,omitempty"`
	IDToken     string `json:"id_token"`
	ExpiresIn   int64  `json:"expires_in,omitempty"`
	Scope       string `json:"scope,omitempty"`
}

// ExchangeCode exchanges an authorization code and its matching PKCE
// code_verifier at meta.TokenEndpoint.
func ExchangeCode(ctx context.Context, client *http.Client, cfg ProviderConfig, meta DiscoveryMetadata, code string, tx AuthTransaction) (TokenResponse, error) {
	cfg, err := ValidateProviderConfig(cfg)
	if err != nil {
		return TokenResponse{}, err
	}
	code = strings.TrimSpace(code)
	if code == "" || tx.CodeVerifier == "" {
		return TokenResponse{}, ErrTokenExchange
	}
	tokenURL, err := ValidateEndpointURL(meta.TokenEndpoint, cfg.AllowInsecureLoopback)
	if err != nil {
		return TokenResponse{}, err
	}
	redirect := tx.RedirectURL
	if redirect == "" {
		redirect = cfg.RedirectURL
	}
	if _, err := ValidateEndpointURL(redirect, cfg.AllowInsecureLoopback); err != nil {
		return TokenResponse{}, ErrInvalidConfig
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirect)
	form.Set("client_id", cfg.ClientID)
	form.Set("code_verifier", tx.CodeVerifier)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}

	if client == nil {
		client = NewHTTPClient(cfg.AllowInsecureLoopback)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return TokenResponse{}, fmt.Errorf("%w: %v", ErrTokenExchange, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req) // #nosec G704 -- token endpoint URL is validated via ValidateEndpointURL.
	if err != nil {
		return TokenResponse{}, fmt.Errorf("%w: %v", ErrTokenExchange, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return TokenResponse{}, fmt.Errorf("%w: unexpected HTTP status %d", ErrTokenExchange, resp.StatusCode)
	}
	body, err := readBounded(resp.Body, MaxTokenResponseBytes)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("%w: %v", ErrTokenExchange, err)
	}

	var out TokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return TokenResponse{}, fmt.Errorf("%w: invalid JSON: %v", ErrTokenExchange, err)
	}
	if strings.TrimSpace(out.IDToken) == "" {
		return TokenResponse{}, fmt.Errorf("%w: response omitted id_token", ErrTokenExchange)
	}
	return out, nil
}

// SubjectKey returns a deterministic, length-delimited SHA-256 key binding an
// OIDC (issuer, subject) pair so subjects cannot collide across providers or
// separator characters.
func SubjectKey(issuer, subject string) (string, error) {
	if issuer == "" || subject == "" || hasControlChars(issuer) || hasControlChars(subject) {
		return "", ErrInvalidClaims
	}
	h := sha256.New()
	_, _ = h.Write([]byte("beamfall:oidc:subject:v1\x00"))
	writeLenPrefixed(h, issuer)
	writeLenPrefixed(h, subject)
	return "oidc:v1:" + hex.EncodeToString(h.Sum(nil)), nil
}

func writeLenPrefixed(w io.Writer, s string) {
	var lenBuf [4]byte
	// Cap length encoding safely: OIDC issuers and subjects fit in uint32.
	n := len(s)
	if n > 0x7fffffff {
		n = 0x7fffffff
	}
	binary.BigEndian.PutUint32(lenBuf[:], uint32(n)) // #nosec G115 -- n is bounded to [0, 0x7fffffff].
	_, _ = w.Write(lenBuf[:])
	_, _ = w.Write([]byte(s[:n]))
}

// Audience decodes JWT "aud" claims whether serialized as a single JSON string
// or a JSON string array.
type Audience []string

// UnmarshalJSON implements json.Unmarshaler for Audience.
func (a *Audience) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*a = nil
		return nil
	}
	if trimmed[0] == '"' {
		var single string
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return err
		}
		*a = Audience{single}
		return nil
	}
	var multi []string
	if err := json.Unmarshal(trimmed, &multi); err != nil {
		return err
	}
	*a = Audience(multi)
	return nil
}

// IDTokenClaims represents validated claims extracted from an OIDC ID token.
type IDTokenClaims struct {
	Issuer            string   `json:"iss"`
	Subject           string   `json:"sub"`
	Audience          Audience `json:"aud"`
	AuthorizedParty   string   `json:"azp,omitempty"`
	ExpiresAt         int64    `json:"exp"`
	NotBefore         int64    `json:"nbf,omitempty"`
	IssuedAt          int64    `json:"iat,omitempty"`
	Nonce             string   `json:"nonce"`
	Email             string   `json:"email,omitempty"`
	EmailVerified     bool     `json:"email_verified,omitempty"`
	Name              string   `json:"name,omitempty"`
	PreferredUsername string   `json:"preferred_username,omitempty"`
}

// VerifierConfig configures remote JWKS fetching, caching, and ID token checks.
type VerifierConfig struct {
	Issuer                string
	ClientID              string
	JWKSURI               string
	AllowInsecureLoopback bool
	CacheTTL              time.Duration
	MinRefreshInterval    time.Duration
	ClockSkew             time.Duration
	Client                *http.Client
	Clock                 func() time.Time
}

// Verifier verifies OIDC ID tokens against a cached and rotation-aware JWKS.
type Verifier struct {
	issuer                string
	clientID              string
	jwksURI               string
	allowInsecureLoopback bool
	cacheTTL              time.Duration
	minRefreshInterval    time.Duration
	clockSkew             time.Duration
	client                *http.Client
	clock                 func() time.Time

	fetchMu      sync.Mutex
	mu           sync.RWMutex
	keys         []parsedJWK
	fetchedAt    time.Time
	lastForcedAt time.Time
}

type parsedJWK struct {
	kid string
	alg string
	kty string
	pub crypto.PublicKey
}

type jwksDocument struct {
	Keys []jwkEntry `json:"keys"`
}

type jwkEntry struct {
	Kty string `json:"kty"`
	Use string `json:"use,omitempty"`
	Alg string `json:"alg,omitempty"`
	Kid string `json:"kid,omitempty"`
	Crv string `json:"crv,omitempty"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
}

type joseHeader struct {
	Alg  string          `json:"alg"`
	Typ  string          `json:"typ,omitempty"`
	Kid  string          `json:"kid,omitempty"`
	JWK  json.RawMessage `json:"jwk,omitempty"`
	JKU  string          `json:"jku,omitempty"`
	X5U  string          `json:"x5u,omitempty"`
	X5C  json.RawMessage `json:"x5c,omitempty"`
	Crit []string        `json:"crit,omitempty"`
}

// NewVerifier creates a JWKS-backed ID token Verifier.
func NewVerifier(cfg VerifierConfig) (*Verifier, error) {
	cfg.Issuer = strings.TrimSpace(cfg.Issuer)
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.JWKSURI = strings.TrimSpace(cfg.JWKSURI)
	if cfg.Issuer == "" || cfg.ClientID == "" || cfg.JWKSURI == "" {
		return nil, ErrInvalidConfig
	}
	if _, err := ValidateEndpointURL(cfg.Issuer, cfg.AllowInsecureLoopback); err != nil {
		return nil, err
	}
	if _, err := ValidateEndpointURL(cfg.JWKSURI, cfg.AllowInsecureLoopback); err != nil {
		return nil, err
	}
	cacheTTL := cfg.CacheTTL
	if cacheTTL <= 0 {
		cacheTTL = DefaultJWKSCacheTTL
	}
	minRefresh := cfg.MinRefreshInterval
	if minRefresh <= 0 {
		minRefresh = MinJWKSRefreshInterval
	}
	skew := cfg.ClockSkew
	if skew < 0 {
		return nil, ErrInvalidConfig
	}
	if skew == 0 {
		skew = DefaultClockSkew
	}
	if skew > MaxClockSkew {
		skew = MaxClockSkew
	}
	client := cfg.Client
	if client == nil {
		client = NewHTTPClient(cfg.AllowInsecureLoopback)
	}
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}

	return &Verifier{
		issuer:                cfg.Issuer,
		clientID:              cfg.ClientID,
		jwksURI:               cfg.JWKSURI,
		allowInsecureLoopback: cfg.AllowInsecureLoopback,
		cacheTTL:              cacheTTL,
		minRefreshInterval:    minRefresh,
		clockSkew:             skew,
		client:                client,
		clock:                 clock,
	}, nil
}

// VerifyIDToken validates the JOSE header, resolves and checks the asymmetric
// signature against the provider's JWKS (refreshing keys safely on rotation),
// and enforces OIDC issuer, subject, audience, azp, nonce, and time claims.
func (v *Verifier) VerifyIDToken(ctx context.Context, rawToken, expectedNonce string) (IDTokenClaims, error) {
	if expectedNonce == "" {
		return IDTokenClaims{}, ErrInvalidClaims
	}

	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return IDTokenClaims{}, ErrInvalidToken
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return IDTokenClaims{}, ErrInvalidToken
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return IDTokenClaims{}, ErrInvalidToken
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return IDTokenClaims{}, ErrInvalidToken
	}

	var hdr joseHeader
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return IDTokenClaims{}, ErrInvalidToken
	}
	if err := validateHeader(hdr); err != nil {
		return IDTokenClaims{}, err
	}

	signingInput := []byte(parts[0] + "." + parts[1])
	key, err := v.resolveKey(ctx, hdr.Kid, hdr.Alg)
	if err != nil {
		return IDTokenClaims{}, err
	}
	if err := verifySignature(hdr.Alg, key.pub, signingInput, sigBytes); err != nil {
		return IDTokenClaims{}, err
	}

	var claims IDTokenClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return IDTokenClaims{}, ErrInvalidClaims
	}
	if err := v.validateClaims(claims, expectedNonce); err != nil {
		return IDTokenClaims{}, err
	}
	return claims, nil
}

func validateHeader(hdr joseHeader) error {
	// Reject embedded keys, remote key references, and unhandled critical headers.
	if len(bytes.TrimSpace(hdr.JWK)) > 0 ||
		strings.TrimSpace(hdr.JKU) != "" ||
		strings.TrimSpace(hdr.X5U) != "" ||
		len(bytes.TrimSpace(hdr.X5C)) > 0 ||
		len(hdr.Crit) > 0 {
		return ErrUntrustedKeyHeader
	}
	switch hdr.Alg {
	case "RS256", "RS384", "RS512",
		"PS256", "PS384", "PS512",
		"ES256", "ES384", "ES512",
		"EdDSA":
		return nil
	default:
		return ErrUnsupportedAlg
	}
}

func (v *Verifier) resolveKey(ctx context.Context, kid, alg string) (parsedJWK, error) {
	now := v.clock().UTC()

	v.mu.RLock()
	hasFreshCache := len(v.keys) > 0 && now.Sub(v.fetchedAt) < v.cacheTTL
	key, found := matchJWK(v.keys, kid, alg)
	v.mu.RUnlock()

	if hasFreshCache && found {
		return key, nil
	}

	if err := v.refreshJWKS(ctx, hasFreshCache); err != nil && !hasFreshCache {
		return parsedJWK{}, err
	}

	v.mu.RLock()
	key, found = matchJWK(v.keys, kid, alg)
	v.mu.RUnlock()
	if !found {
		return parsedJWK{}, ErrUnknownKeyID
	}
	return key, nil
}

func (v *Verifier) refreshJWKS(ctx context.Context, forced bool) error {
	v.fetchMu.Lock()
	defer v.fetchMu.Unlock()

	now := v.clock().UTC()
	v.mu.RLock()
	if !forced && len(v.keys) > 0 && now.Sub(v.fetchedAt) < v.cacheTTL {
		v.mu.RUnlock()
		return nil
	}
	if forced && !v.lastForcedAt.IsZero() && now.Sub(v.lastForcedAt) < v.minRefreshInterval {
		v.mu.RUnlock()
		return nil
	}
	v.mu.RUnlock()

	jwksURL, err := ValidateEndpointURL(v.jwksURI, v.allowInsecureLoopback)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURL.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := v.client.Do(req) // #nosec G704 -- JWKS URI is pre-validated via ValidateEndpointURL.
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("oidc: JWKS fetch returned HTTP %d", resp.StatusCode)
	}
	body, err := readBounded(resp.Body, MaxJWKSBytes)
	if err != nil {
		return err
	}

	var doc jwksDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return err
	}

	parsed := make([]parsedJWK, 0, len(doc.Keys))
	for _, entry := range doc.Keys {
		if k, ok := parseJWK(entry); ok {
			parsed = append(parsed, k)
		}
	}

	v.mu.Lock()
	v.keys = parsed
	v.fetchedAt = v.clock().UTC()
	if forced {
		v.lastForcedAt = v.fetchedAt
	}
	v.mu.Unlock()
	return nil
}

func matchJWK(keys []parsedJWK, kid, alg string) (parsedJWK, bool) {
	var candidates []parsedJWK
	for _, k := range keys {
		if !keyCompatible(k, alg) {
			continue
		}
		if kid != "" {
			if k.kid == kid {
				return k, true
			}
			continue
		}
		candidates = append(candidates, k)
	}
	// If header omitted kid, succeed only when a single compatible key exists.
	if kid == "" && len(candidates) == 1 {
		return candidates[0], true
	}
	return parsedJWK{}, false
}

func keyCompatible(k parsedJWK, alg string) bool {
	if k.alg != "" && k.alg != alg {
		return false
	}
	switch alg {
	case "RS256", "RS384", "RS512", "PS256", "PS384", "PS512":
		_, ok := k.pub.(*rsa.PublicKey)
		return ok
	case "ES256":
		pk, ok := k.pub.(*ecdsa.PublicKey)
		return ok && pk.Curve == elliptic.P256()
	case "ES384":
		pk, ok := k.pub.(*ecdsa.PublicKey)
		return ok && pk.Curve == elliptic.P384()
	case "ES512":
		pk, ok := k.pub.(*ecdsa.PublicKey)
		return ok && pk.Curve == elliptic.P521()
	case "EdDSA":
		_, ok := k.pub.(ed25519.PublicKey)
		return ok
	default:
		return false
	}
}

func parseJWK(entry jwkEntry) (parsedJWK, bool) {
	if entry.Use != "" && entry.Use != "sig" {
		return parsedJWK{}, false
	}
	switch entry.Kty {
	case "RSA":
		nBytes, err := base64.RawURLEncoding.DecodeString(entry.N)
		if err != nil || len(nBytes) == 0 {
			return parsedJWK{}, false
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(entry.E)
		if err != nil || len(eBytes) == 0 || len(eBytes) > 4 {
			return parsedJWK{}, false
		}
		n := new(big.Int).SetBytes(nBytes)
		if n.BitLen() < MinRSABits {
			return parsedJWK{}, false
		}
		var eVal int
		for _, b := range eBytes {
			eVal = (eVal << 8) | int(b)
		}
		if eVal < 3 || eVal%2 == 0 {
			return parsedJWK{}, false
		}
		return parsedJWK{
			kid: entry.Kid,
			alg: entry.Alg,
			kty: entry.Kty,
			pub: &rsa.PublicKey{N: n, E: eVal},
		}, true

	case "EC":
		var ecCurve elliptic.Curve
		var coordLen int
		switch entry.Crv {
		case "P-256":
			ecCurve = elliptic.P256()
			coordLen = 32
		case "P-384":
			ecCurve = elliptic.P384()
			coordLen = 48
		case "P-521":
			ecCurve = elliptic.P521()
			coordLen = 66
		default:
			return parsedJWK{}, false
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(entry.X)
		if err != nil || len(xBytes) != coordLen {
			return parsedJWK{}, false
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(entry.Y)
		if err != nil || len(yBytes) != coordLen {
			return parsedJWK{}, false
		}
		uncompressed := make([]byte, 1+2*coordLen)
		uncompressed[0] = 0x04
		copy(uncompressed[1:1+coordLen], xBytes)
		copy(uncompressed[1+coordLen:], yBytes)
		// ParseUncompressedPublicKey checks curve membership and rejects the identity point.
		pub, err := ecdsa.ParseUncompressedPublicKey(ecCurve, uncompressed)
		if err != nil {
			return parsedJWK{}, false
		}
		return parsedJWK{
			kid: entry.Kid,
			alg: entry.Alg,
			kty: entry.Kty,
			pub: pub,
		}, true

	case "OKP":
		if entry.Crv != "Ed25519" {
			return parsedJWK{}, false
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(entry.X)
		if err != nil || len(xBytes) != ed25519.PublicKeySize {
			return parsedJWK{}, false
		}
		return parsedJWK{
			kid: entry.Kid,
			alg: entry.Alg,
			kty: entry.Kty,
			pub: ed25519.PublicKey(xBytes),
		}, true

	default:
		return parsedJWK{}, false
	}
}

func verifySignature(alg string, pub crypto.PublicKey, signingInput, sig []byte) error {
	switch alg {
	case "RS256", "RS384", "RS512", "PS256", "PS384", "PS512":
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok {
			return ErrInvalidToken
		}
		h, digest, err := hashForAlg(alg, signingInput)
		if err != nil {
			return err
		}
		if strings.HasPrefix(alg, "RS") {
			if err := rsa.VerifyPKCS1v15(rsaPub, h, digest, sig); err != nil {
				return ErrInvalidToken
			}
			return nil
		}
		opts := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}
		if err := rsa.VerifyPSS(rsaPub, h, digest, sig, opts); err != nil {
			return ErrInvalidToken
		}
		return nil

	case "ES256", "ES384", "ES512":
		ecPub, ok := pub.(*ecdsa.PublicKey)
		if !ok {
			return ErrInvalidToken
		}
		var coordLen int
		switch alg {
		case "ES256":
			coordLen = 32
		case "ES384":
			coordLen = 48
		case "ES512":
			coordLen = 66
		}
		if len(sig) != 2*coordLen {
			return ErrInvalidToken
		}
		_, digest, err := hashForAlg(alg, signingInput)
		if err != nil {
			return err
		}
		r := new(big.Int).SetBytes(sig[:coordLen])
		s := new(big.Int).SetBytes(sig[coordLen:])
		if r.Sign() <= 0 || s.Sign() <= 0 || !ecdsa.Verify(ecPub, digest, r, s) {
			return ErrInvalidToken
		}
		return nil

	case "EdDSA":
		edPub, ok := pub.(ed25519.PublicKey)
		if !ok || len(sig) != ed25519.SignatureSize {
			return ErrInvalidToken
		}
		if !ed25519.Verify(edPub, signingInput, sig) {
			return ErrInvalidToken
		}
		return nil

	default:
		return ErrUnsupportedAlg
	}
}

func hashForAlg(alg string, input []byte) (crypto.Hash, []byte, error) {
	switch alg {
	case "RS256", "PS256", "ES256":
		sum := sha256.Sum256(input)
		return crypto.SHA256, sum[:], nil
	case "RS384", "PS384", "ES384":
		sum := sha512.Sum384(input)
		return crypto.SHA384, sum[:], nil
	case "RS512", "PS512", "ES512":
		sum := sha512.Sum512(input)
		return crypto.SHA512, sum[:], nil
	default:
		return 0, nil, ErrUnsupportedAlg
	}
}

func (v *Verifier) validateClaims(claims IDTokenClaims, expectedNonce string) error {
	if claims.Issuer != v.issuer {
		return ErrInvalidClaims
	}
	if strings.TrimSpace(claims.Subject) == "" || hasControlChars(claims.Subject) {
		return ErrInvalidClaims
	}
	if len(claims.Audience) == 0 || !slices.Contains([]string(claims.Audience), v.clientID) {
		return ErrInvalidClaims
	}
	if len(claims.Audience) > 1 && claims.AuthorizedParty != v.clientID {
		return ErrInvalidClaims
	}
	if claims.AuthorizedParty != "" && claims.AuthorizedParty != v.clientID {
		return ErrInvalidClaims
	}
	if subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(expectedNonce)) != 1 {
		return ErrInvalidClaims
	}
	if claims.ExpiresAt <= 0 {
		return ErrInvalidClaims
	}

	now := v.clock().UTC()
	exp := time.Unix(claims.ExpiresAt, 0).UTC().Add(v.clockSkew)
	if !now.Before(exp) {
		return ErrInvalidClaims
	}
	if claims.NotBefore > 0 {
		nbf := time.Unix(claims.NotBefore, 0).UTC()
		if now.Add(v.clockSkew).Before(nbf) {
			return ErrInvalidClaims
		}
	}
	if claims.IssuedAt > 0 {
		iat := time.Unix(claims.IssuedAt, 0).UTC()
		if iat.After(now.Add(v.clockSkew)) {
			return ErrInvalidClaims
		}
	}
	return nil
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response body exceeds %d byte limit", limit)
	}
	return data, nil
}

func randomURLToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
