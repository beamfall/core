package plugin

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/plugin-sdk/catalogindex"
	"golang.org/x/mod/semver"
)

const (
	registryConfigSchemaVersion = 1
	maxArtifactDownloadBytes    = MaxBFPArchiveBytes
	maxEnvelopeDownloadBytes    = 256 << 10
	maxKeysDownloadBytes        = 64 << 10
)

var (
	registryIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

	ErrRegistryNotFound        = errors.New("plugin registry not found")
	ErrCatalogEntryNotFound    = errors.New("plugin not found in enabled registries")
	ErrOfflineMode             = errors.New("plugin remote operation is disabled in offline mode")
	ErrArtifactRejected        = errors.New("plugin artifact failed verification")
	ErrInvalidRegistryConfig   = errors.New("invalid plugin registry configuration")
	ErrInvalidRegistryEndpoint = errors.New("invalid plugin registry endpoint")
	ErrInvalidRegistryKeys     = errors.New("invalid plugin registry public keys")
	ErrRegistryUnavailable     = errors.New("plugin registry unavailable")
)

// RegistrySource configures one remote or self-hosted plugin registry endpoint.
type RegistrySource struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	BaseURL         string            `json:"baseURL"`
	CatalogURL      string            `json:"catalogURL,omitempty"`
	RevocationsURL  string            `json:"revocationsURL,omitempty"`
	PublicKeys      map[string]string `json:"publicKeys,omitempty"`
	AuthorKeys      map[string]string `json:"authorKeys,omitempty"`
	ChecksVersion   string            `json:"checksVersion,omitempty"`
	AllowThirdParty bool              `json:"allowThirdParty,omitempty"`
	AllowUnsigned   bool              `json:"allowUnsigned,omitempty"`
	Enabled         bool              `json:"enabled"`
}

// RegistryConfig stores the server's dynamic plugin registry sources and offline flag.
type RegistryConfig struct {
	SchemaVersion int              `json:"schema_version"`
	OfflineMode   bool             `json:"offlineMode,omitempty"`
	Registries    []RegistrySource `json:"registries"`
}

// CatalogPluginEntry pairs one verified catalog entry with its source registry
// and local installation standing.
type CatalogPluginEntry struct {
	RegistryID       string             `json:"registryID"`
	Entry            catalogindex.Entry `json:"entry"`
	Official         bool               `json:"official"`
	Installed        bool               `json:"installed"`
	UpdateAvailable  bool               `json:"updateAvailable"`
	InstalledVersion string             `json:"installedVersion,omitempty"`
	Staged           bool               `json:"staged"`
	Stale            bool               `json:"stale"`
}

// CatalogInstallOptions configures one plugin install from a configured registry.
type CatalogInstallOptions struct {
	RegistryID string
	PluginID   string
	Version    string
	Confirm    bool
}

// InstalledAddonInfo describes an installed, executable, or staged bundle on this server.
type InstalledAddonInfo struct {
	registryKeyID  string
	PluginID       string           `json:"pluginID"`
	Version        string           `json:"version"`
	ArtifactSHA256 string           `json:"artifactSHA256"`
	Origin         BundleOrigin     `json:"origin"`
	Provenance     PluginProvenance `json:"provenance"`
	TrustState     PluginTrustState `json:"trustState"`
	Executable     bool             `json:"executable"`
	HasWASM        bool             `json:"hasWASM,omitempty"`
	Staged         bool             `json:"staged"`
}

// Each refresh creates a new consumer. Serialize the final read, comparison
// and replacement across consumers without keeping a lock for every past path.
// Fetches run outside the locks, so unrelated endpoints never block on network I/O.
var registryCacheLocks [64]sync.Mutex

func registryCacheLock(path string) *sync.Mutex {
	digest := sha256.Sum256([]byte(filepath.Clean(path)))
	return &registryCacheLocks[int(digest[0])%len(registryCacheLocks)]
}

// AddonManager coordinates registry configuration, offline-aware catalog refresh,
// artifact download + verification, sideloading, removal, and rollback staging.
type AddonManager struct {
	halt func(RegistrySigner) error
	mu   sync.Mutex
	// staging serializes inventory changes. They can wait on a promotion, so
	// they must not hold mu, which catalog refresh and revocation need.
	staging   sync.Mutex
	dataDir   string
	inventory *Inventory
	roots     PluginTrustRoots
	client    *http.Client
}

// NewAddonManager constructs an AddonManager backed by dataDir and inventory.
func NewAddonManager(dataDir string, inventory *Inventory, roots PluginTrustRoots) *AddonManager {
	return &AddonManager{
		dataDir:   dataDir,
		inventory: inventory,
		roots:     cloneTrustRoots(roots),
		client:    newSafeRegistryHTTPClient(30 * time.Second),
	}
}

// An unavailable cache is a transient, non-loadable result. Never persist it
// over the original standing or treat it as an unsigned install.
var revocationUnavailable = PluginTrustAssessment{State: PluginUnrecognized, Diagnostic: "revocation_cache_unavailable"}

// WithRegistryTrustVerifier rechecks each registry package with the same
// source-specific keys and checks policy used at install. Read local config
// again on staging: operators can add a registry after opening the inventory.
func WithRegistryTrustVerifier(dataDir string, roots PluginTrustRoots) InventoryOption {
	mgr := NewAddonManager(dataDir, nil, roots)
	verify := WithTrustVerifier(func(entry InventoryEntry) PluginTrustAssessment {
		if entry.Origin != BundleOriginRegistry {
			return AssessPluginTrust(entry.Artifact, entry.Envelope, roots, nil)
		}
		cfg, err := mgr.Config()
		if err != nil {
			return trustAssessment(PluginTampered)
		}
		src, ok := mgr.entrySource(cfg, entry)
		if !ok {
			return AssessPluginTrust(entry.Artifact, entry.Envelope, roots, nil)
		}
		catalog, artifact, err := mgr.rootsForRegistry(src)
		if err != nil {
			return trustAssessment(PluginTampered)
		}
		var revoked []string
		consumer, err := mgr.newRevocationConsumer(src, catalog)
		if err != nil {
			return revocationUnavailable
		}
		if consumer != nil {
			status, err := consumer.CachedOnly()
			if err != nil {
				return revocationUnavailable
			}
			revoked = status.List.RevokedKeyIDs
		}
		return AssessPluginTrust(entry.Artifact, entry.Envelope, artifact, revoked)
	})
	return func(i *Inventory) {
		verify(i)
		i.sourceFor = func(entry InventoryEntry) string {
			cfg, err := mgr.Config()
			if err != nil {
				return ""
			}
			src, _ := mgr.entrySource(cfg, entry)
			return src.ID
		}
	}
}

// Legacy inventories lack source IDs. Match the actual countersigner, never
// a key inherited by every source from the release roots. A custom source
// cannot claim a bundled signer by listing its public key.
func (m *AddonManager) entrySource(cfg RegistryConfig, entry InventoryEntry) (RegistrySource, bool) {
	var env countersignedArtifact
	if entry.Origin != BundleOriginRegistry || decodeTrustEnvelope(entry.Envelope, &env) != nil {
		return RegistrySource{}, false
	}
	_, bundled := m.roots.Registries[env.RegistryKeyID]
	var match RegistrySource
	for _, src := range cfg.Registries {
		if entry.RegistryID != "" {
			if src.ID == entry.RegistryID {
				return src, true
			}
			continue
		}
		if _, declared := src.PublicKeys[env.RegistryKeyID]; !declared || bundled && !m.IsOfficialRegistry(src) {
			continue
		}
		_, artifact, err := m.rootsForRegistry(src)
		if err != nil {
			continue
		}
		// A pinned countersigner authenticates author_signed even when the
		// author is unknown. AssessPluginTrust verifies known registry keys
		// before reporting Unrecognized for an unpinned author.
		if _, known := artifact.Registries[env.RegistryKeyID]; !known {
			continue
		}
		state := AssessPluginTrust(entry.Artifact, entry.Envelope, artifact, nil).State
		if state != PluginTrusted && state != PluginUnrecognized {
			continue
		}
		if match.ID != "" {
			return RegistrySource{}, false
		}
		match = src
	}
	return match, match.ID != ""
}

// SetRevocationHandler connects verified registry refreshes to the live host.
func (m *AddonManager) SetRevocationHandler(halt func(RegistrySigner) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.halt = halt
}

func (m *AddonManager) hasRevocationHandler() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.halt != nil
}

func (m *AddonManager) checkRevocations(ctx context.Context, src RegistrySource, c *RevocationConsumer) (RevocationStatus, error) {
	status, err := c.Check(ctx)
	m.mu.Lock()
	halt := m.halt
	m.mu.Unlock()
	if halt == nil || len(status.List.RevokedKeyIDs) == 0 {
		return status, err
	}
	// Enforce the verified list before any subsequent download or install
	// can fail, including when falling back to a stale verified cache.
	// The running set can lag the inventory, and old calls can outlive a
	// swap. Only the host knows which generations are still executing.
	for _, author := range status.List.RevokedKeyIDs {
		if haltErr := halt(RegistrySigner{RegistryID: src.ID, AuthorKeyID: author}); haltErr != nil {
			err = errors.Join(err, haltErr)
		}
	}
	return status, err
}

// SetHTTPClient replaces the HTTP client used for registry/artifact fetches (tests).
func (m *AddonManager) SetHTTPClient(client *http.Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if client != nil {
		m.client = client
	}
}

func (m *AddonManager) configPath() string {
	return filepath.Join(m.dataDir, "plugins", "registries.json")
}

func (m *AddonManager) cachePath(registryID, kind string) string {
	return filepath.Join(m.dataDir, "plugins", "cache", registryID+"-"+kind+".json")
}

// Config reads and validates the persisted registry configuration.
func (m *AddonManager) Config() (RegistryConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadConfigLocked()
}

func (m *AddonManager) loadConfigLocked() (RegistryConfig, error) {
	raw, err := os.ReadFile(m.configPath()) // #nosec G304 -- fixed filename inside manager dataDir.
	if errors.Is(err, os.ErrNotExist) {
		return DefaultRegistryConfig(m.roots), nil
	}
	if err != nil {
		return RegistryConfig{}, fmt.Errorf("read plugin registry config: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var cfg RegistryConfig
	if err := decoder.Decode(&cfg); err != nil {
		return RegistryConfig{}, fmt.Errorf("decode plugin registry config: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return RegistryConfig{}, errors.New("plugin registry config has trailing JSON")
	}
	normalized, err := m.validateConfig(cfg)
	if err != nil {
		return RegistryConfig{}, err
	}
	return normalized, nil
}

// SaveConfig validates and atomically persists the registry configuration.
func (m *AddonManager) SaveConfig(cfg RegistryConfig) (RegistryConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	normalized, err := m.validateConfig(cfg)
	if err != nil {
		return RegistryConfig{}, err
	}
	raw, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return RegistryConfig{}, err
	}
	if err := writeStateFile(m.configPath(), raw); err != nil {
		return RegistryConfig{}, fmt.Errorf("save plugin registry config: %w", err)
	}
	return normalized, nil
}

func (m *AddonManager) validateConfig(cfg RegistryConfig) (RegistryConfig, error) {
	if cfg.SchemaVersion == 0 {
		cfg.SchemaVersion = registryConfigSchemaVersion
	}
	if cfg.SchemaVersion != registryConfigSchemaVersion {
		return RegistryConfig{}, fmt.Errorf("%w: unsupported plugin registry config schema %d", ErrInvalidRegistryConfig, cfg.SchemaVersion)
	}
	seen := make(map[string]struct{}, len(cfg.Registries))
	out := RegistryConfig{
		SchemaVersion: registryConfigSchemaVersion,
		OfflineMode:   cfg.OfflineMode,
		Registries:    make([]RegistrySource, 0, len(cfg.Registries)),
	}
	for _, src := range cfg.Registries {
		src.ID = strings.TrimSpace(src.ID)
		src.Name = strings.TrimSpace(src.Name)
		src.BaseURL = strings.TrimSpace(src.BaseURL)
		src.CatalogURL = strings.TrimSpace(src.CatalogURL)
		src.RevocationsURL = strings.TrimSpace(src.RevocationsURL)
		src.ChecksVersion = strings.TrimSpace(src.ChecksVersion)
		if !registryIDPattern.MatchString(src.ID) {
			return RegistryConfig{}, fmt.Errorf("%w: invalid registry id %q", ErrInvalidRegistryConfig, src.ID)
		}
		if _, dup := seen[src.ID]; dup {
			return RegistryConfig{}, fmt.Errorf("%w: duplicate registry id %q", ErrInvalidRegistryConfig, src.ID)
		}
		seen[src.ID] = struct{}{}
		if src.BaseURL == "" && src.CatalogURL == "" {
			return RegistryConfig{}, fmt.Errorf("%w: registry %q requires baseURL or catalogURL", ErrInvalidRegistryConfig, src.ID)
		}
		if src.BaseURL != "" {
			cleaned, err := validateRegistryEndpointURL(src.BaseURL)
			if err != nil {
				return RegistryConfig{}, fmt.Errorf("%w: registry %q baseURL: %w", ErrInvalidRegistryConfig, src.ID, err)
			}
			src.BaseURL = strings.TrimRight(cleaned, "/")
		}
		if src.CatalogURL != "" {
			cleaned, err := validateRegistryEndpointURL(src.CatalogURL)
			if err != nil {
				return RegistryConfig{}, fmt.Errorf("%w: registry %q catalogURL: %w", ErrInvalidRegistryConfig, src.ID, err)
			}
			src.CatalogURL = cleaned
		}
		if src.RevocationsURL != "" {
			cleaned, err := validateRegistryEndpointURL(src.RevocationsURL)
			if err != nil {
				return RegistryConfig{}, fmt.Errorf("%w: registry %q revocationsURL: %w", ErrInvalidRegistryConfig, src.ID, err)
			}
			src.RevocationsURL = cleaned
		}
		publicKeys, err := normalizeRegistryKeyMap(src.ID, "public", src.PublicKeys)
		if err != nil {
			return RegistryConfig{}, fmt.Errorf("%w: %w", ErrInvalidRegistryConfig, err)
		}
		src.PublicKeys = publicKeys
		authorKeys, err := normalizeRegistryKeyMap(src.ID, "author", src.AuthorKeys)
		if err != nil {
			return RegistryConfig{}, fmt.Errorf("%w: %w", ErrInvalidRegistryConfig, err)
		}
		src.AuthorKeys = authorKeys
		out.Registries = append(out.Registries, src)
	}
	return out, nil
}

func normalizeRegistryKeyMap(registryID, kind string, raw map[string]string) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	cleanKeys := make(map[string]string, len(raw))
	for kid, encoded := range raw {
		kid = strings.TrimSpace(kid)
		encoded = strings.TrimSpace(encoded)
		if kid == "" || encoded == "" {
			return nil, fmt.Errorf("registry %q %s key requires non-empty kid and value", registryID, kind)
		}
		if _, err := decodeEd25519PublicKey(encoded); err != nil {
			return nil, fmt.Errorf("registry %q %s key %q: %w", registryID, kind, kid, err)
		}
		cleanKeys[kid] = encoded
	}
	return cleanKeys, nil
}

func (src RegistrySource) effectiveCatalogURL() string {
	if src.CatalogURL != "" {
		return src.CatalogURL
	}
	return strings.TrimRight(src.BaseURL, "/") + "/catalog-index.v2.json"
}

func (src RegistrySource) effectiveRevocationsURL() string {
	if src.RevocationsURL != "" {
		return src.RevocationsURL
	}
	if src.BaseURL != "" {
		return strings.TrimRight(src.BaseURL, "/") + "/revocations.json"
	}
	return ""
}

// IsOfficialRegistry reports whether src strictly points to the official
// registry endpoint and release-bundled official registry trust roots with
// third-party/unsigned overrides disabled.
func (m *AddonManager) IsOfficialRegistry(src RegistrySource) bool {
	if m == nil || len(m.roots.Registries) == 0 || src.AllowThirdParty || src.AllowUnsigned || len(src.AuthorKeys) > 0 {
		return false
	}
	if len(src.PublicKeys) == 0 || !matchesOfficialRegistryURLs(src) {
		return false
	}
	for kid, encoded := range src.PublicKeys {
		pub, err := decodeEd25519PublicKey(encoded)
		if err != nil {
			return false
		}
		root, ok := m.roots.Registries[kid]
		if !ok || !bytes.Equal(root.PublicKey, pub) {
			return false
		}
	}
	return true
}

func matchesOfficialRegistryURLs(src RegistrySource) bool {
	base := strings.TrimRight(strings.TrimSpace(src.BaseURL), "/")
	cat := strings.TrimSpace(src.CatalogURL)
	rev := strings.TrimSpace(src.RevocationsURL)
	if base == "" && cat == "" {
		return false
	}
	if base != "" && base != strings.TrimRight(DefaultOfficialRegistryBaseURL, "/") {
		return false
	}
	if cat != "" && cat != CatalogURL && cat != legacyCatalogURL {
		return false
	}
	if rev != "" && rev != RevocationsURL {
		return false
	}
	if base == "" && rev != RevocationsURL {
		return false
	}
	return true
}

// FetchRegistryKeys retrieves Ed25519 public keys from a plugin server's
// /keys.json endpoint for operator TOFU pinning.
func (m *AddonManager) FetchRegistryKeys(ctx context.Context, rawURL string) (map[string]string, error) {
	cfg, err := m.Config()
	if err != nil {
		return nil, err
	}
	if cfg.OfflineMode {
		return nil, ErrOfflineMode
	}
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: registry URL is required", ErrInvalidRegistryEndpoint)
	}
	if !strings.HasSuffix(trimmed, "/keys.json") {
		trimmed = strings.TrimRight(trimmed, "/") + "/keys.json"
	}
	keysURL, err := validateRegistryEndpointURL(trimmed)
	if err != nil {
		return nil, fmt.Errorf("registry keys URL: %w", err)
	}
	body, statusCode, err := m.downloadBounded(ctx, keysURL, maxKeysDownloadBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: fetch registry keys: %w", ErrRegistryUnavailable, err)
	}
	if statusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: fetch registry keys: HTTP status %d", ErrRegistryUnavailable, statusCode)
	}
	if err := RejectDuplicateJSONKeys(body); err != nil {
		return nil, fmt.Errorf("%w: decode registry keys: %v", ErrInvalidRegistryKeys, err)
	}
	var doc struct {
		Keys []struct {
			KeyID     string `json:"key_id"`
			Algorithm string `json:"algorithm"`
			PublicKey string `json:"public_key"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("%w: decode registry keys: %v", ErrInvalidRegistryKeys, err)
	}
	if len(doc.Keys) == 0 {
		return nil, fmt.Errorf("%w: registry returned zero public keys", ErrInvalidRegistryKeys)
	}
	out := make(map[string]string, len(doc.Keys))
	for _, entry := range doc.Keys {
		kid := strings.TrimSpace(entry.KeyID)
		pub := strings.TrimSpace(entry.PublicKey)
		alg := strings.TrimSpace(entry.Algorithm)
		if kid == "" || pub == "" {
			return nil, fmt.Errorf("%w: registry keys entry has empty key_id or public_key", ErrInvalidRegistryKeys)
		}
		if alg != "" && alg != "Ed25519" {
			return nil, fmt.Errorf("%w: unsupported registry key algorithm %q for %q", ErrInvalidRegistryKeys, alg, kid)
		}
		if _, err := decodeEd25519PublicKey(pub); err != nil {
			return nil, fmt.Errorf("%w: registry key %q: %v", ErrInvalidRegistryKeys, kid, err)
		}
		out[kid] = pub
	}
	return out, nil
}

func (m *AddonManager) rootsForRegistry(src RegistrySource) (PluginTrustRoots, PluginTrustRoots, error) {
	catalogRoots := cloneTrustRoots(m.roots)
	artifactRoots := cloneTrustRoots(m.roots)
	if catalogRoots.Registries == nil {
		catalogRoots.Registries = make(map[string]RegistryTrustRoot)
	}
	if artifactRoots.Registries == nil {
		artifactRoots.Registries = make(map[string]RegistryTrustRoot)
	}
	if artifactRoots.Authors == nil {
		artifactRoots.Authors = make(map[string]ed25519.PublicKey)
	}
	var boundChecks map[string]struct{}
	if src.ChecksVersion != "" {
		boundChecks = map[string]struct{}{src.ChecksVersion: {}}
		if artifactRoots.ChecksVersions == nil {
			artifactRoots.ChecksVersions = make(map[string]struct{})
		}
		artifactRoots.ChecksVersions[src.ChecksVersion] = struct{}{}
	} else if len(m.roots.ChecksVersions) == 1 {
		boundChecks = cloneStringSet(m.roots.ChecksVersions)
	}
	for kid, encoded := range src.PublicKeys {
		pub, err := decodeEd25519PublicKey(encoded)
		if err != nil {
			return PluginTrustRoots{}, PluginTrustRoots{}, fmt.Errorf("%w: %w", ErrInvalidRegistryKeys, err)
		}
		if existing, exists := m.roots.Registries[kid]; exists && !bytes.Equal(existing.PublicKey, pub) {
			return PluginTrustRoots{}, PluginTrustRoots{}, fmt.Errorf("%w: registry %q public key %q conflicts with bundled trust root", ErrInvalidRegistryConfig, src.ID, kid)
		}
		catalogChecks := cloneStringSet(boundChecks)
		if existing, exists := catalogRoots.Registries[kid]; exists && len(catalogChecks) == 0 {
			catalogChecks = cloneStringSet(existing.ChecksVersions)
		}
		catalogRoots.Registries[kid] = RegistryTrustRoot{PublicKey: pub, ChecksVersions: catalogChecks}

		artifactChecks := cloneStringSet(boundChecks)
		if existing, exists := artifactRoots.Registries[kid]; exists && len(artifactChecks) == 0 {
			artifactChecks = cloneStringSet(existing.ChecksVersions)
		}
		artifactRoots.Registries[kid] = RegistryTrustRoot{PublicKey: pub, ChecksVersions: artifactChecks}
	}
	for kid, encoded := range src.AuthorKeys {
		pub, err := decodeEd25519PublicKey(encoded)
		if err != nil {
			return PluginTrustRoots{}, PluginTrustRoots{}, err
		}
		if _, firstParty := m.roots.FirstPartyAuthorKeyIDs[kid]; firstParty {
			return PluginTrustRoots{}, PluginTrustRoots{}, fmt.Errorf("registry %q author key %q conflicts with first-party trust root", src.ID, kid)
		}
		if existing, exists := m.roots.Authors[kid]; exists && !bytes.Equal(existing, pub) {
			return PluginTrustRoots{}, PluginTrustRoots{}, fmt.Errorf("registry %q author key %q conflicts with bundled author key", src.ID, kid)
		}
		artifactRoots.Authors[kid] = pub
	}
	// Non-official plugin servers must never mint First-Party provenance even if an
	// author signature uses a key ID present in m.roots.FirstPartyAuthorKeyIDs.
	if !m.IsOfficialRegistry(src) {
		artifactRoots.FirstPartyAuthorKeyIDs = nil
	}
	return catalogRoots, artifactRoots, nil
}

func (m *AddonManager) newCatalogConsumer(src RegistrySource, roots PluginTrustRoots) (*CatalogConsumer, error) {
	endpoint := src.effectiveCatalogURL()
	// Upgrade saved official sources without rewriting their configuration
	// or resetting the cached sequence floor.
	if m.IsOfficialRegistry(src) {
		endpoint = CatalogURL
	}
	consumer, err := NewCatalogConsumerForURLWithOptions(
		endpoint,
		m.cachePath(src.ID, "catalog.v2"),
		roots,
		catalogindex.VerifyOptions{AllowThirdParty: src.AllowThirdParty},
	)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	client := m.client
	m.mu.Unlock()
	if client != nil {
		consumer.client = client
	}
	return consumer, nil
}

func (m *AddonManager) newRevocationConsumer(src RegistrySource, roots PluginTrustRoots) (*RevocationConsumer, error) {
	revURL := src.effectiveRevocationsURL()
	if revURL == "" {
		return nil, nil
	}
	// rootsForRegistry also includes bundled keys. A configured source's
	// revocation endpoint may only speak for its own declared keys.
	if len(src.PublicKeys) > 0 {
		scoped := make(map[string]RegistryTrustRoot, len(src.PublicKeys))
		for id := range src.PublicKeys {
			if key, ok := roots.Registries[id]; ok {
				scoped[id] = key
			}
		}
		roots.Registries = scoped
	}
	consumer, err := NewRevocationConsumer(revURL, m.cachePath(src.ID, "revocations"), roots)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	client := m.client
	m.mu.Unlock()
	if client != nil {
		consumer.client = client
	}
	return consumer, nil
}

// Catalog fetches (or reads cached) verified entries across enabled registries,
// annotating installed/staged status from the local inventory.
func (m *AddonManager) Catalog(ctx context.Context, registryID string, refresh bool) ([]CatalogPluginEntry, bool, error) {
	cfg, err := m.Config()
	if err != nil {
		return nil, false, err
	}
	registryID = strings.TrimSpace(registryID)
	items, err := m.ListInstalled()
	if err != nil {
		return nil, false, err
	}
	installedByID := installationIndex(items)

	// Leave time for verified cache fallback before the web client's 30s
	// deadline, even when several registries stall in sequence.
	if refresh && !cfg.OfflineMode {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
	}

	var (
		results  []CatalogPluginEntry
		anyStale bool
		errs     []error
		matched  bool
	)
	for _, src := range cfg.Registries {
		if !src.Enabled {
			continue
		}
		if registryID != "" && src.ID != registryID {
			continue
		}
		matched = true
		catalogRoots, _, err := m.rootsForRegistry(src)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		consumer, err := m.newCatalogConsumer(src, catalogRoots)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var avail CatalogAvailability
		if cfg.OfflineMode || !refresh {
			avail, err = consumer.CachedOnly()
		} else {
			if m.hasRevocationHandler() {
				rev, revErr := m.newRevocationConsumer(src, catalogRoots)
				if revErr == nil && rev != nil {
					revCtx, stop := context.WithTimeout(ctx, catalogFetchTimeout)
					_, revErr = m.checkRevocations(revCtx, src, rev)
					stop()
				}
				if revErr != nil && !(src.RevocationsURL == "" && revErr == errRevocationNotFound) {
					anyStale = true
				}
			}
			// Keep the shared artifact client's longer timeout for downloads.
			fetchCtx, cancel := context.WithTimeout(ctx, catalogFetchTimeout)
			avail, err = consumer.CheckAll(fetchCtx)
			cancel()
		}
		if avail.Stale {
			anyStale = true
		}
		if err != nil && len(avail.Entries) == 0 {
			errs = append(errs, fmt.Errorf("registry %s: %w", src.ID, err))
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("registry %s: %w", src.ID, err))
		}
		official := m.IsOfficialRegistry(src)
		for _, entry := range avail.Entries {
			item, installed := installedByID[entry.PluginID]
			results = append(results, CatalogPluginEntry{
				RegistryID:       src.ID,
				Entry:            entry,
				Official:         official,
				Installed:        installed,
				InstalledVersion: item.Version,
				UpdateAvailable:  official && refresh && !cfg.OfflineMode && !avail.Stale && err == nil && item.canUpdate(catalogRoots, entry),
				Staged:           item.Staged,
				Stale:            avail.Stale,
			})
		}
	}
	if registryID != "" && !matched {
		return nil, false, fmt.Errorf("%w: %s", ErrRegistryNotFound, registryID)
	}
	if len(results) == 0 && len(errs) > 0 {
		return nil, anyStale, errors.Join(errs...)
	}
	return results, anyStale, errors.Join(errs...)
}

// InstallFromCatalog resolves one plugin entry from enabled registries, verifies
// revocations, artifact digest, and countersignature, and stages it into inventory.
func (m *AddonManager) InstallFromCatalog(ctx context.Context, registryID, pluginID, version string) (InventoryEntry, error) {
	return m.InstallFromCatalogWithOptions(ctx, CatalogInstallOptions{
		RegistryID: registryID,
		PluginID:   pluginID,
		Version:    version,
	})
}

// InstallFromCatalogWithOptions resolves one plugin entry from enabled
// registries, verifies revocations, artifact digest, and optional signature
// envelope, and stages it into inventory (admitting unsigned non-official
// artifacts only when Confirm or registry AllowUnsigned is explicitly set).
func (m *AddonManager) InstallFromCatalogWithOptions(ctx context.Context, opts CatalogInstallOptions) (InventoryEntry, error) {
	cfg, err := m.Config()
	if err != nil {
		return InventoryEntry{}, err
	}
	if cfg.OfflineMode {
		return InventoryEntry{}, ErrOfflineMode
	}
	pluginID := strings.TrimSpace(opts.PluginID)
	version := strings.TrimSpace(opts.Version)
	registryID := strings.TrimSpace(opts.RegistryID)
	if pluginID == "" {
		return InventoryEntry{}, errors.New("pluginID is required")
	}

	var (
		chosenSrc   *RegistrySource
		chosenEntry *catalogindex.Entry
		lastErr     error
	)
	for i := range cfg.Registries {
		src := cfg.Registries[i]
		if !src.Enabled {
			continue
		}
		if registryID != "" && src.ID != registryID {
			continue
		}
		catalogRoots, _, err := m.rootsForRegistry(src)
		if err != nil {
			lastErr = err
			continue
		}
		consumer, err := m.newCatalogConsumer(src, catalogRoots)
		if err != nil {
			lastErr = err
			continue
		}
		avail, checkErr := consumer.CheckAll(ctx)
		if checkErr != nil && (len(avail.Entries) == 0 || m.IsOfficialRegistry(src)) {
			lastErr = checkErr
			continue
		}
		for j := range avail.Entries {
			candidate := avail.Entries[j]
			if candidate.PluginID != pluginID && CanonicalID(ID(candidate.PluginID)) != CanonicalID(ID(pluginID)) {
				continue
			}
			if version != "" && candidate.Version != version {
				continue
			}
			chosenSrc = &src
			entryCopy := cloneCatalogEntry(&candidate)
			chosenEntry = entryCopy
			if candidate.PluginID == pluginID {
				break
			}
		}
		if chosenEntry != nil {
			break
		}
	}
	if chosenSrc == nil || chosenEntry == nil {
		if lastErr != nil {
			return InventoryEntry{}, fmt.Errorf("%w (%s): %v", ErrCatalogEntryNotFound, pluginID, lastErr)
		}
		return InventoryEntry{}, fmt.Errorf("%w: %s", ErrCatalogEntryNotFound, pluginID)
	}

	catalogRoots, artifactRoots, err := m.rootsForRegistry(*chosenSrc)
	if err != nil {
		return InventoryEntry{}, err
	}

	var revokedAuthorKeyIDs []string
	revConsumer, err := m.newRevocationConsumer(*chosenSrc, catalogRoots)
	if err != nil {
		return InventoryEntry{}, err
	}
	if revConsumer != nil {
		revStatus, revErr := m.checkRevocations(ctx, *chosenSrc, revConsumer)
		if revErr != nil {
			// Only a bare 404 with no prior cache is optional. A joined cache
			// error must block installation even for an implicit endpoint.
			implicit404 := chosenSrc.RevocationsURL == "" && revErr == errRevocationNotFound
			if !implicit404 && !revStatus.Stale {
				return InventoryEntry{}, fmt.Errorf("check plugin revocations: %w", revErr)
			}
		}
		revokedAuthorKeyIDs = revStatus.List.RevokedKeyIDs
	}

	artifactURL, err := resolveArtifactURL(*chosenSrc, chosenEntry.DeliveryRef)
	if err != nil {
		return InventoryEntry{}, err
	}
	artifact, statusCode, err := m.downloadBounded(ctx, artifactURL, maxArtifactDownloadBytes)
	if err != nil {
		return InventoryEntry{}, fmt.Errorf("download plugin artifact: %w", err)
	}
	if statusCode != http.StatusOK {
		return InventoryEntry{}, fmt.Errorf("download plugin artifact: HTTP status %d", statusCode)
	}

	sum := sha256.Sum256(artifact)
	digestHex := hex.EncodeToString(sum[:])
	if !strings.EqualFold(digestHex, strings.TrimSpace(chosenEntry.ArtifactSHA256)) {
		return InventoryEntry{}, fmt.Errorf("%w: artifact digest mismatch (got %s, want %s)", ErrArtifactRejected, digestHex, chosenEntry.ArtifactSHA256)
	}

	sigURL, err := validateRegistryEndpointURL(artifactURL + ".sig.json")
	if err != nil {
		return InventoryEntry{}, err
	}
	var envelope []byte
	sigBytes, sigStatus, sigErr := m.downloadBounded(ctx, sigURL, maxEnvelopeDownloadBytes)
	if sigErr != nil {
		return InventoryEntry{}, fmt.Errorf("download plugin signature envelope: %w", sigErr)
	}
	switch sigStatus {
	case http.StatusOK:
		envelope = sigBytes
	case http.StatusNotFound:
		envelope = nil
	default:
		return InventoryEntry{}, fmt.Errorf("download plugin signature envelope: HTTP status %d", sigStatus)
	}

	assessment := AssessPluginTrust(artifact, envelope, artifactRoots, revokedAuthorKeyIDs)
	if assessment.State == PluginTampered || assessment.State == PluginRevoked {
		return InventoryEntry{}, fmt.Errorf("%w: trust state %s", ErrArtifactRejected, assessment.State)
	}

	var confirmation *StageConfirmation
	if assessment.State != PluginTrusted {
		if !opts.Confirm && !chosenSrc.AllowUnsigned {
			return InventoryEntry{}, fmt.Errorf("%w: trust state %s requires explicit confirmation", ErrInventoryConfirmation, assessment.State)
		}
		confirmation = &StageConfirmation{
			Origin:         BundleOriginRegistry,
			PluginID:       ID(chosenEntry.PluginID),
			Version:        chosenEntry.Version,
			ArtifactSHA256: digestHex,
		}
	}

	m.staging.Lock()
	defer m.staging.Unlock()
	if m.inventory == nil {
		return InventoryEntry{}, errors.New("plugin inventory is not initialized")
	}
	// Check the active package again after downloading. The Store may have
	// refreshed before another request changed the inventory.
	if m.IsOfficialRegistry(*chosenSrc) {
		items, err := listInstalled(m.inventory)
		if err != nil {
			return InventoryEntry{}, err
		}
		if current, exists := installationIndex(items)[chosenEntry.PluginID]; exists {
			if assessment.State != PluginTrusted || !current.canUpdate(catalogRoots, *chosenEntry) {
				return InventoryEntry{}, fmt.Errorf("%w: no eligible official update", ErrArtifactRejected)
			}
		}
	}
	return m.inventory.Stage(StageBundleRequest{
		RegistryID:          chosenSrc.ID,
		Artifact:            artifact,
		Envelope:            envelope,
		Roots:               artifactRoots,
		RevokedAuthorKeyIDs: revokedAuthorKeyIDs,
		Catalog:             chosenEntry,
		Origin:              BundleOriginRegistry,
		Confirmation:        confirmation,
	})
}

// Sideload validates an operator-supplied plugin bundle artifact (and optional
// countersigned trust envelope) and stages it when confirm is true.
func (m *AddonManager) Sideload(artifact, envelope []byte, confirm bool) (InventoryEntry, error) {
	if len(artifact) == 0 {
		return InventoryEntry{}, errors.New("plugin artifact is empty")
	}
	bundle, err := decodeInventoryBundle(artifact)
	if err != nil {
		return InventoryEntry{}, err
	}
	sum := sha256.Sum256(artifact)
	digestHex := hex.EncodeToString(sum[:])

	var confirmation *StageConfirmation
	if confirm {
		confirmation = &StageConfirmation{
			Origin:         BundleOriginSideloaded,
			PluginID:       bundle.ID,
			Version:        bundle.Version,
			ArtifactSHA256: digestHex,
		}
	}

	m.staging.Lock()
	defer m.staging.Unlock()
	if m.inventory == nil {
		return InventoryEntry{}, errors.New("plugin inventory is not initialized")
	}
	return m.inventory.Stage(StageBundleRequest{
		Artifact:     artifact,
		Envelope:     envelope,
		Roots:        m.roots,
		Origin:       BundleOriginSideloaded,
		Confirmation: confirmation,
	})
}

// RecoveryAlert returns the persisted operator notice, optionally acknowledging it.
func (m *AddonManager) RecoveryAlert(acknowledge bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inventory == nil {
		return "", errors.New("plugin inventory is not initialized")
	}
	if acknowledge {
		return "", m.inventory.AcknowledgeRecoveryAlert()
	}
	return m.inventory.RecoveryAlert()
}

// Remove stages removal of one dynamically installed plugin bundle.
func (m *AddonManager) Remove(pluginID ID) error {
	m.staging.Lock()
	defer m.staging.Unlock()
	if m.inventory == nil {
		return errors.New("plugin inventory is not initialized")
	}
	return m.inventory.StageRemove(pluginID)
}

// Rollback stages the most recent inventory snapshot from history.json.
func (m *AddonManager) Rollback() (int, error) {
	m.staging.Lock()
	defer m.staging.Unlock()
	if m.inventory == nil {
		return 0, errors.New("plugin inventory is not initialized")
	}
	return m.inventory.StageRollback()
}

// HasPendingStaged reports whether staged.json currently holds pending changes.
func (m *AddonManager) HasPendingStaged() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inventory == nil {
		return false
	}
	_, found, err := m.inventory.StagedEntries()
	return err == nil && found
}

// HistoryCount returns the number of rollback snapshots available in history.json.
func (m *AddonManager) HistoryCount() (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inventory == nil {
		return 0, nil
	}
	return m.inventory.HistoryCount()
}

// ListInstalled returns executable, active dynamic, and staged dynamic bundles.
func (m *AddonManager) ListInstalled() ([]InstalledAddonInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return listInstalled(m.inventory)
}

func listInstalled(inv *Inventory) ([]InstalledAddonInfo, error) {
	if inv == nil {
		return nil, errors.New("plugin inventory is not initialized")
	}

	active := inv.snapshot()
	out := make([]InstalledAddonInfo, 0, len(inv.executable)+len(active.Entries))
	for _, b := range normalizedBundleVersions(inv.executable) {
		out = append(out, InstalledAddonInfo{
			PluginID:   string(b.ID),
			Version:    b.Version,
			Provenance: ProvenanceFirstParty,
			TrustState: PluginTrusted,
			Executable: true,
		})
	}

	stagedEntries, hasStaged, err := inv.StagedEntries()
	if err != nil {
		return nil, err
	}
	stagedByID := make(map[string]InventoryEntry, len(stagedEntries))
	if hasStaged {
		for _, entry := range stagedEntries {
			bundle, err := decodeInventoryBundle(entry.Artifact)
			if err != nil {
				continue
			}
			stagedByID[string(bundle.ID)] = entry
		}
	}

	activeIDs := make(map[string]struct{}, len(active.Entries))
	for _, entry := range active.Entries {
		bundle, err := decodeInventoryBundle(entry.Artifact)
		if err != nil {
			continue
		}
		id := string(bundle.ID)
		activeIDs[id] = struct{}{}
		// Inventory predates registry IDs. Bind updates to the original countersigner.
		var envelope countersignedArtifact
		if decodeTrustEnvelope(entry.Envelope, &envelope) != nil {
			envelope = countersignedArtifact{}
		}
		staged := false
		if hasStaged {
			if stagedEntry, ok := stagedByID[id]; !ok || stagedEntry.ArtifactSHA256 != entry.ArtifactSHA256 {
				staged = true
			}
		}
		out = append(out, InstalledAddonInfo{
			registryKeyID:  envelope.RegistryKeyID,
			PluginID:       id,
			Version:        bundle.Version,
			ArtifactSHA256: entry.ArtifactSHA256,
			Origin:         entry.Origin,
			Provenance:     entry.Provenance,
			TrustState:     inv.effectiveTrust(entry).State,
			Executable:     false,
			HasWASM:        artifactHasWASM(entry.Artifact),
			Staged:         staged,
		})
	}

	if hasStaged {
		for id, entry := range stagedByID {
			if _, ok := activeIDs[id]; ok {
				continue
			}
			bundle, err := decodeInventoryBundle(entry.Artifact)
			if err != nil {
				continue
			}
			out = append(out, InstalledAddonInfo{
				PluginID:       id,
				Version:        bundle.Version,
				ArtifactSHA256: entry.ArtifactSHA256,
				Origin:         entry.Origin,
				Provenance:     entry.Provenance,
				TrustState:     inv.effectiveTrust(entry).State,
				Executable:     false,
				HasWASM:        artifactHasWASM(entry.Artifact),
				Staged:         true,
			})
		}
	}

	slices.SortFunc(out, func(a, b InstalledAddonInfo) int {
		return strings.Compare(a.PluginID, b.PluginID)
	})
	return out, nil
}

func artifactHasWASM(raw []byte) bool {
	if !IsBFP(raw) {
		return false
	}
	pkg, err := ParseBFP(raw)
	return err == nil && pkg.Manifest.Runtime == BFPRuntimeWasmWASIV1
}

func installationIndex(items []InstalledAddonInfo) map[string]InstalledAddonInfo {
	index := make(map[string]InstalledAddonInfo, len(items))
	for _, item := range items {
		index[item.PluginID] = item
	}
	return index
}

// Use the effective verification roots, not the configured subset. With more
// than one possible countersigner the verified index alone cannot identify it.
func (item InstalledAddonInfo) canUpdate(roots PluginTrustRoots, entry catalogindex.Entry) bool {
	if item.Executable || item.Staged || item.Origin != BundleOriginRegistry ||
		item.TrustState != PluginTrusted || item.Provenance != ProvenanceFirstParty ||
		len(roots.Registries) != 1 || item.registryKeyID == "" || roots.Registries[item.registryKeyID].PublicKey == nil {
		return false
	}
	current, next := normalizeSemver(item.Version), normalizeSemver(entry.Version)
	return semver.IsValid(current) && semver.IsValid(next) && semver.Compare(next, current) > 0 &&
		validateSDKCompatibility(Bundle{SDKFloor: entry.SDKFloor, SDKCeiling: entry.SDKCeiling}) == nil
}

func (m *AddonManager) downloadBounded(ctx context.Context, rawURL string, maxBytes int64) ([]byte, int, error) {
	cleaned, err := validateRegistryEndpointURL(rawURL)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cleaned, nil)
	if err != nil {
		return nil, 0, err
	}
	m.mu.Lock()
	client := m.client
	m.mu.Unlock()
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if int64(len(body)) > maxBytes {
		return nil, resp.StatusCode, fmt.Errorf("response exceeds %d bytes", maxBytes)
	}
	return body, resp.StatusCode, nil
}

func resolveArtifactURL(src RegistrySource, deliveryRef string) (string, error) {
	ref := strings.TrimSpace(deliveryRef)
	if ref == "" {
		return "", errors.New("catalog entry has empty delivery reference")
	}
	if strings.HasPrefix(ref, "https://") || strings.HasPrefix(ref, "http://") {
		return validateRegistryEndpointURL(ref)
	}
	if strings.Contains(ref, "..") || strings.Contains(ref, "\\") || strings.HasPrefix(ref, "/") {
		return "", fmt.Errorf("invalid catalog delivery reference %q", deliveryRef)
	}
	base := strings.TrimRight(src.BaseURL, "/")
	if base == "" && src.CatalogURL != "" {
		if parsed, err := url.Parse(src.CatalogURL); err == nil {
			parsed.Path = ""
			parsed.RawPath = ""
			base = strings.TrimRight(parsed.String(), "/")
		}
	}
	if base == "" {
		return "", fmt.Errorf("registry %q cannot resolve relative delivery reference %q without baseURL", src.ID, ref)
	}
	parts := strings.Split(ref, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("invalid catalog delivery reference %q", deliveryRef)
		}
		parts[i] = url.PathEscape(part)
	}
	return validateRegistryEndpointURL(base + "/artifacts/" + strings.Join(parts, "/"))
}

func decodeEd25519PublicKey(encoded string) (ed25519.PublicKey, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("invalid Ed25519 public key (expected base64url 32 bytes)")
	}
	return ed25519.PublicKey(raw), nil
}

func cloneTrustRoots(roots PluginTrustRoots) PluginTrustRoots {
	out := PluginTrustRoots{
		MLDSA65:                maps.Clone(roots.MLDSA65),
		Authors:                make(map[string]ed25519.PublicKey, len(roots.Authors)),
		Registries:             make(map[string]RegistryTrustRoot, len(roots.Registries)),
		ChecksVersions:         cloneStringSet(roots.ChecksVersions),
		FirstPartyAuthorKeyIDs: cloneStringSet(roots.FirstPartyAuthorKeyIDs),
	}
	for k, v := range roots.Authors {
		out.Authors[k] = append(ed25519.PublicKey(nil), v...)
	}
	for k, v := range roots.Registries {
		out.Registries[k] = RegistryTrustRoot{
			PublicKey:      append(ed25519.PublicKey(nil), v.PublicKey...),
			ChecksVersions: cloneStringSet(v.ChecksVersions),
		}
	}
	return out
}

func cloneStringSet(src map[string]struct{}) map[string]struct{} {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(src))
	for k := range src {
		out[k] = struct{}{}
	}
	return out
}
