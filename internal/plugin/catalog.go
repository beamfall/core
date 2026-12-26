package plugin

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/beamfall/plugin-sdk/catalogindex"
)

const (
	// CatalogURL includes IDs that older SDKs reject even in a signed
	// schema 2 document. Keep their original index independently readable.
	CatalogURL             = DefaultOfficialRegistryBaseURL + "/catalog-index.full.v2.json"
	legacyCatalogURL       = DefaultOfficialRegistryBaseURL + "/catalog-index.v2.json"
	catalogResponseMaxSize = 1 << 20
	catalogFetchTimeout    = 10 * time.Second
)

var (
	ErrCatalogUnavailable = errors.New("plugin catalog unavailable")
	ErrCatalogCorrupt     = errors.New("plugin catalog integrity failure")
	ErrCatalogRollback    = errors.New("plugin catalog sequence rollback")
)

type CatalogAvailability struct {
	Entries []catalogindex.Entry
	Stale   bool
}

type CatalogConsumer struct {
	url        string
	cachePath  string
	roots      PluginTrustRoots
	verifyOpts catalogindex.VerifyOptions
	client     *http.Client
}

func NewCatalogConsumer(cachePath string, roots PluginTrustRoots) *CatalogConsumer {
	return newCatalogConsumer(CatalogURL, cachePath, roots, catalogindex.VerifyOptions{})
}

// NewCatalogConsumerForURL creates a CatalogConsumer targeting a specific
// registry catalog URL (e.g. a self-hosted beamfall plugin-server). The URL
// must be http or https with a non-empty host and no query or fragment.
func NewCatalogConsumerForURL(catalogURL, cachePath string, roots PluginTrustRoots) (*CatalogConsumer, error) {
	return NewCatalogConsumerForURLWithOptions(catalogURL, cachePath, roots, catalogindex.VerifyOptions{})
}

// NewCatalogConsumerForURLWithOptions creates a CatalogConsumer targeting a
// specific registry catalog URL with explicit verification options.
func NewCatalogConsumerForURLWithOptions(catalogURL, cachePath string, roots PluginTrustRoots, opts catalogindex.VerifyOptions) (*CatalogConsumer, error) {
	cleaned, err := validateRegistryEndpointURL(catalogURL)
	if err != nil {
		return nil, err
	}
	return newCatalogConsumer(cleaned, cachePath, roots, opts), nil
}

func newCatalogConsumer(catalogURL, cachePath string, roots PluginTrustRoots, opts catalogindex.VerifyOptions) *CatalogConsumer {
	return &CatalogConsumer{
		url:        catalogURL,
		cachePath:  cachePath,
		roots:      roots,
		verifyOpts: opts,
		client:     newSafeRegistryHTTPClient(catalogFetchTimeout),
	}
}

// URL returns the configured catalog endpoint URL.
func (c *CatalogConsumer) URL() string {
	if c.url == "" {
		return CatalogURL
	}
	return c.url
}

func (c *CatalogConsumer) Check(ctx context.Context, installed []ID) (CatalogAvailability, error) {
	index, stale, err := c.checkIndex(ctx)
	return filterCatalog(index, installed, stale), err
}

// CheckAll fetches, verifies, and caches the signed catalog index and returns
// every verified entry without filtering by installed plugin IDs.
func (c *CatalogConsumer) CheckAll(ctx context.Context) (CatalogAvailability, error) {
	index, stale, err := c.checkIndex(ctx)
	entries := append([]catalogindex.Entry(nil), index.Entries...)
	return CatalogAvailability{Entries: entries, Stale: stale}, err
}

// CachedOnly returns verified entries from the local cache without network I/O.
func (c *CatalogConsumer) CachedOnly() (CatalogAvailability, error) {
	_, cached, cacheErr := c.loadCache()
	entries := append([]catalogindex.Entry(nil), cached.Entries...)
	return CatalogAvailability{Entries: entries, Stale: cached.Sequence != 0}, cacheErr
}

func (c *CatalogConsumer) verifyCatalog(raw []byte) (catalogindex.Index, error) {
	data, err := c.roots.RegistryDocument("catalog", raw)
	if err != nil {
		return catalogindex.Index{}, err
	}
	return catalogindex.ParseAndVerifyWithOptions(data, c.registryKeys(), 0, c.verifyOpts)
}

func (c *CatalogConsumer) checkIndex(ctx context.Context) (catalogindex.Index, bool, error) {
	candidateRaw, err := c.fetch(ctx)
	lock := registryCacheLock(c.cachePath)
	lock.Lock()
	defer lock.Unlock()
	floor, cached, cacheErr := c.loadCache()
	if err != nil {
		return cached, cached.Sequence != 0, errors.Join(cacheErr, err)
	}
	candidate, err := c.verifyCatalog(candidateRaw)
	if err != nil {
		return cached, cached.Sequence != 0, errors.Join(cacheErr, fmt.Errorf("%w: %w", ErrCatalogCorrupt, err))
	}
	if candidate.Sequence < floor {
		return cached, cached.Sequence != 0, ErrCatalogRollback
	}
	if candidate.Sequence == cached.Sequence {
		return cached, false, cacheErr
	}
	if err := writeStateFile(c.cachePath, candidateRaw); err != nil {
		return cached, cached.Sequence != 0, errors.Join(cacheErr, fmt.Errorf("cache plugin catalog: %w", err))
	}
	if floor != 0 && cached.Sequence == 0 {
		cacheErr = nil // The paired response replaced the pre-pairing cache.
	}
	return candidate, false, cacheErr
}

func (c *CatalogConsumer) loadCache() (uint64, catalogindex.Index, error) {
	raw, err := os.ReadFile(c.cachePath)
	if errors.Is(err, os.ErrNotExist) {
		return 0, catalogindex.Index{}, nil
	}
	if err != nil {
		return 0, catalogindex.Index{}, fmt.Errorf("read plugin catalog cache: %w", err)
	}
	index, err := c.verifyCatalog(raw)
	if errors.Is(err, catalogindex.ErrLegacySchema) {
		// A schema 1 cache from before the schema 2 upgrade is not corrupt,
		// only superseded: treat it as absent so the next fetch replaces it.
		return 0, catalogindex.Index{}, nil
	}
	if err != nil {
		// A pre-pairing cache can authenticate a rollback floor only.
		// Never expose its contents as a fallback under the new policy.
		var floor uint64
		if len(c.roots.MLDSA65) != 0 {
			legacy, verifyErr := catalogindex.ParseAndVerifyWithOptions(raw, c.registryKeys(), 0, c.verifyOpts)
			if verifyErr == nil {
				floor = legacy.Sequence
			}
		}
		return floor, catalogindex.Index{}, fmt.Errorf("%w: cached index: %w", ErrCatalogCorrupt, err)
	}
	return index.Sequence, index, nil
}

func (c *CatalogConsumer) fetch(ctx context.Context) ([]byte, error) {
	// Later registries still need verified cache fallback after the shared
	// deadline, but must not initiate another request.
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCatalogUnavailable, err)
	}
	// The shared and per-registry timers can expire together. The
	// deadline is binding even before the cancellation callback runs.
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= 0 {
		return nil, fmt.Errorf("%w: %w", ErrCatalogUnavailable, context.DeadlineExceeded)
	}
	parsedURL, err := url.Parse(c.URL())
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCatalogUnavailable, err)
	}
	if scheme := strings.ToLower(parsedURL.Scheme); scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrCatalogUnavailable, parsedURL.Scheme)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCatalogUnavailable, err)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCatalogUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: HTTP status %d", ErrCatalogUnavailable, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, catalogResponseMaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read response: %v", ErrCatalogUnavailable, err)
	}
	if len(raw) > catalogResponseMaxSize {
		return nil, fmt.Errorf("%w: response exceeds %d bytes", ErrCatalogCorrupt, catalogResponseMaxSize)
	}
	return raw, nil
}

func validateRegistryEndpointURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: registry endpoint URL is required", ErrInvalidRegistryEndpoint)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: invalid registry endpoint URL: %v", ErrInvalidRegistryEndpoint, err)
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return "", fmt.Errorf("%w: unsupported registry endpoint scheme %q", ErrInvalidRegistryEndpoint, parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("%w: registry endpoint URL requires a host", ErrInvalidRegistryEndpoint)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("%w: registry endpoint URL must not carry credentials", ErrInvalidRegistryEndpoint)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("%w: registry endpoint URL must not carry query or fragment", ErrInvalidRegistryEndpoint)
	}
	return parsed.String(), nil
}

func filterCatalog(index catalogindex.Index, installed []ID, stale bool) CatalogAvailability {
	ids := make(map[string]struct{}, len(installed))
	for _, id := range installed {
		for _, alias := range IDAliases(id) {
			ids[string(alias)] = struct{}{}
		}
	}
	return CatalogAvailability{Entries: catalogindex.Filter(index, ids), Stale: stale}
}

// registryKeys projects the release-bundled registry trust roots onto the
// verification-key map the SDK catalog verifier consumes.
func (c *CatalogConsumer) registryKeys() map[string]ed25519.PublicKey {
	keys := make(map[string]ed25519.PublicKey, len(c.roots.Registries))
	for id, root := range c.roots.Registries {
		keys[id] = root.PublicKey
	}
	return keys
}
