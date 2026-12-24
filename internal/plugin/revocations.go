package plugin

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

const (
	// RevocationsURL is the default signed author-key revocation list endpoint.
	RevocationsURL            = "https://registry.beamfall.com/revocations.json"
	revocationResponseMaxSize = 1 << 20
	revocationMaxStaleAge     = 24 * time.Hour
)

var (
	ErrRevocationUnavailable = errors.New("plugin revocation list unavailable")
	ErrRevocationCorrupt     = errors.New("plugin revocation list integrity failure")
	errRevocationNotFound    = fmt.Errorf("%w: HTTP status 404", ErrRevocationUnavailable)
	ErrRevocationRollback    = errors.New("plugin revocation list version rollback")
)

// RevocationList is the monotonic author-key revocation payload signed by a
// trusted registry key.
type RevocationList struct {
	Version       int       `json:"version"`
	IssuedAt      time.Time `json:"issued_at"`
	RevokedKeyIDs []string  `json:"revoked_key_ids"`
}

// SignedRevocationList is the wire envelope served at /revocations.json.
type SignedRevocationList struct {
	List          RevocationList `json:"list"`
	RegistryKeyID string         `json:"registry_key_id"`
	Signature     string         `json:"signature"`
}

type revocationSigningPayload struct {
	List          RevocationList `json:"list"`
	RegistryKeyID string         `json:"registry_key_id"`
}

// RevocationStatus is the verified revocation list returned by RevocationConsumer.
type RevocationStatus struct {
	List  RevocationList
	Stale bool
}

// ParseAndVerifyRevocationList strictly parses raw JSON (rejecting duplicate
// keys, unknown fields, and trailing data) and verifies its Ed25519 signature
// against roots.Registries.
func ParseAndVerifyRevocationList(raw []byte, roots PluginTrustRoots) (RevocationList, error) {
	raw, err := roots.RegistryDocument("revocations", raw)
	if err != nil {
		return RevocationList{}, fmt.Errorf("%w: %w", ErrRevocationCorrupt, err)
	}
	if err := rejectDuplicateJSONKeys(raw); err != nil {
		return RevocationList{}, fmt.Errorf("%w: %w", ErrRevocationCorrupt, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var doc SignedRevocationList
	if err := dec.Decode(&doc); err != nil {
		return RevocationList{}, fmt.Errorf("%w: %w", ErrRevocationCorrupt, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return RevocationList{}, fmt.Errorf("%w: trailing JSON data", ErrRevocationCorrupt)
	}
	if doc.List.Version <= 0 {
		return RevocationList{}, fmt.Errorf("%w: version must be positive", ErrRevocationCorrupt)
	}
	if doc.List.IssuedAt.IsZero() {
		return RevocationList{}, fmt.Errorf("%w: issued_at is required", ErrRevocationCorrupt)
	}
	root, ok := roots.Registries[doc.RegistryKeyID]
	if !ok || len(root.PublicKey) != ed25519.PublicKeySize {
		return RevocationList{}, fmt.Errorf("%w: untrusted registry key %q", ErrRevocationCorrupt, doc.RegistryKeyID)
	}
	sig, err := base64.RawURLEncoding.DecodeString(doc.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return RevocationList{}, fmt.Errorf("%w: invalid signature encoding", ErrRevocationCorrupt)
	}
	canonical, err := canonicalRevocationPayload(doc.List, doc.RegistryKeyID)
	if err != nil {
		return RevocationList{}, fmt.Errorf("%w: %w", ErrRevocationCorrupt, err)
	}
	if !ed25519.Verify(root.PublicKey, canonical, sig) {
		return RevocationList{}, fmt.Errorf("%w: signature verification failed", ErrRevocationCorrupt)
	}
	return doc.List, nil
}

func canonicalRevocationPayload(list RevocationList, registryKeyID string) ([]byte, error) {
	raw, err := json.Marshal(revocationSigningPayload{
		List:          list,
		RegistryKeyID: registryKeyID,
	})
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	return json.Marshal(generic)
}

// RevocationConsumer fetches, verifies, and atomically caches signed monotonic
// author-key revocation lists from a registry endpoint.
type RevocationConsumer struct {
	url       string
	cachePath string
	roots     PluginTrustRoots
	client    *http.Client
	now       func() time.Time
}

// NewRevocationConsumer builds a RevocationConsumer targeting revocationsURL
// (defaulting to RevocationsURL when empty).
func NewRevocationConsumer(revocationsURL, cachePath string, roots PluginTrustRoots) (*RevocationConsumer, error) {
	target := revocationsURL
	if target == "" {
		target = RevocationsURL
	}
	cleaned, err := validateRegistryEndpointURL(target)
	if err != nil {
		return nil, err
	}
	return &RevocationConsumer{
		url:       cleaned,
		cachePath: cachePath,
		roots:     roots,
		client:    newSafeRegistryHTTPClient(10 * time.Second),
		now:       time.Now,
	}, nil
}

func (c *RevocationConsumer) currentTime() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *RevocationConsumer) cacheWithinGrace(modTime time.Time) bool {
	if modTime.IsZero() {
		return false
	}
	age := c.currentTime().Sub(modTime)
	return age >= 0 && age <= revocationMaxStaleAge
}

// URL returns the configured revocation list endpoint URL.
func (c *RevocationConsumer) URL() string {
	return c.url
}

// Check fetches the latest revocation list, verifies its signature and version
// monotonicity against the cached copy, updates the atomic cache on version
// advance, and fails closed on rollback, corrupt/unverified signatures, or
// same-version byte mismatches. A verified cached copy is used (marked Stale)
// for up to 24 hours only on plain network/availability outages.
func (c *RevocationConsumer) Check(ctx context.Context) (RevocationStatus, error) {
	candidateRaw, err := c.fetch(ctx)
	lock := registryCacheLock(c.cachePath)
	lock.Lock()
	defer lock.Unlock()
	floor, cached, cachedRaw, cachedModTime, cacheErr := c.loadCache()
	if err != nil {
		isPlainOutage := errors.Is(err, ErrRevocationUnavailable) &&
			!errors.Is(err, errRevocationNotFound) &&
			!errors.Is(err, ErrRevocationCorrupt)
		if isPlainOutage && cacheErr == nil && cached.Version != 0 && c.cacheWithinGrace(cachedModTime) {
			return RevocationStatus{List: cached, Stale: true}, err
		}
		if cacheErr != nil {
			return RevocationStatus{}, errors.Join(cacheErr, err)
		}
		if errors.Is(err, errRevocationNotFound) && cached.Version != 0 {
			// The endpoint has published a list before, so it is no longer
			// optional: the joined error keeps installs from treating it so.
			return RevocationStatus{List: cached, Stale: true},
				errors.Join(fmt.Errorf("%w: previously published revocation list disappeared", ErrRevocationUnavailable), err)
		}
		return RevocationStatus{}, err
	}
	candidate, err := ParseAndVerifyRevocationList(candidateRaw, c.roots)
	if err != nil {
		if cacheErr != nil {
			return RevocationStatus{}, errors.Join(cacheErr, err)
		}
		return RevocationStatus{}, err
	}
	if candidate.Version < floor {
		return RevocationStatus{}, ErrRevocationRollback
	}
	if candidate.Version == cached.Version {
		if cacheErr == nil && len(cachedRaw) > 0 && !bytes.Equal(candidateRaw, cachedRaw) {
			return RevocationStatus{}, fmt.Errorf("%w: same-version byte mismatch (version %d)", ErrRevocationCorrupt, candidate.Version)
		}
		now := c.currentTime()
		_ = os.Chtimes(c.cachePath, now, now)
		return RevocationStatus{List: cached, Stale: false}, cacheErr
	}
	if err := writeStateFile(c.cachePath, candidateRaw); err != nil {
		if cacheErr != nil {
			return RevocationStatus{}, errors.Join(cacheErr, fmt.Errorf("cache plugin revocations: %w", err))
		}
		return RevocationStatus{}, fmt.Errorf("cache plugin revocations: %w", err)
	}
	if floor != 0 && cached.Version == 0 {
		cacheErr = nil // The paired response replaced the pre-pairing cache.
	}
	return RevocationStatus{List: candidate, Stale: false}, cacheErr
}

// CachedOnly returns the locally cached verified revocation list without network I/O,
// enforcing the 24-hour maximum cache age.
func (c *RevocationConsumer) CachedOnly() (RevocationStatus, error) {
	lock := registryCacheLock(c.cachePath)
	lock.Lock()
	defer lock.Unlock()
	_, cached, _, cachedModTime, cacheErr := c.loadCache()
	if cacheErr != nil || cached.Version == 0 {
		return RevocationStatus{}, cacheErr
	}
	if !c.cacheWithinGrace(cachedModTime) {
		return RevocationStatus{}, fmt.Errorf("%w: cached revocation list exceeded %s max age", ErrRevocationUnavailable, revocationMaxStaleAge)
	}
	return RevocationStatus{List: cached, Stale: true}, nil
}

func (c *RevocationConsumer) loadCache() (int, RevocationList, []byte, time.Time, error) {
	info, statErr := os.Stat(c.cachePath)
	if errors.Is(statErr, os.ErrNotExist) {
		return 0, RevocationList{}, nil, time.Time{}, nil
	}
	if statErr != nil {
		return 0, RevocationList{}, nil, time.Time{}, fmt.Errorf("read plugin revocation cache: %w", statErr)
	}
	raw, err := os.ReadFile(c.cachePath)
	if errors.Is(err, os.ErrNotExist) {
		return 0, RevocationList{}, nil, time.Time{}, nil
	}
	if err != nil {
		return 0, RevocationList{}, nil, time.Time{}, fmt.Errorf("read plugin revocation cache: %w", err)
	}
	list, err := ParseAndVerifyRevocationList(raw, c.roots)
	if err != nil {
		// A pre-pairing cache can authenticate a rollback floor only.
		// Never expose its contents as a fallback under the new policy.
		var floor int
		if len(c.roots.MLDSA65) != 0 {
			roots := c.roots
			roots.MLDSA65 = nil
			legacy, verifyErr := ParseAndVerifyRevocationList(raw, roots)
			if verifyErr == nil {
				floor = legacy.Version
			}
		}
		return floor, RevocationList{}, nil, time.Time{}, fmt.Errorf("cached revocation list: %w", err)
	}
	return list.Version, list, raw, info.ModTime(), nil
}

func (c *RevocationConsumer) fetch(ctx context.Context) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRevocationUnavailable, err)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRevocationUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errRevocationNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: HTTP status %d", ErrRevocationUnavailable, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, revocationResponseMaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read response: %v", ErrRevocationUnavailable, err)
	}
	if len(raw) > revocationResponseMaxSize {
		return nil, fmt.Errorf("%w: response exceeds %d bytes", ErrRevocationCorrupt, revocationResponseMaxSize)
	}
	return raw, nil
}
