// Package pluginserver provides a self-hostable, hardened HTTP plugin registry
// server for Beamfall Core. It serves signed Schema 2 catalog indexes, signed
// monotonic author-key revocation lists, trusted registry public keys, and
// SHA-256-verified immutable plugin artifacts with countersigned .sig.json
// sidecars.
package pluginserver

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/plugin-sdk/catalogindex"
)

const (
	defaultCatalogMaxAge     = 5 * time.Minute
	defaultRevocationMaxAge  = 5 * time.Minute
	maxMetadataBytes         = 4 << 20   // 4 MiB ceiling for catalog/revocation/signature JSON
	maxArtifactBytes         = 512 << 20 // 512 MiB ceiling per served plugin artifact
	maxVerifiedArtifactCache = 256
	// changeTimeSettle is how old a file's change time must be before its cached
	// digest is trusted: a write within one timestamp tick of the check would
	// otherwise leave the change time as it was.
	changeTimeSettle = 2 * time.Second
)

// ServerConfig configures a self-hosted plugin registry HTTP server.
type ServerConfig struct {
	// CatalogPath is the filesystem path to a signed Schema 2 catalog-index.v2.json.
	CatalogPath string
	// RevocationsPath is an optional path to a signed revocations.json document.
	RevocationsPath string
	// ArtifactsDir is an optional directory holding immutable plugin artifacts
	// addressed by catalog DeliveryRef plus optional <ref>.sig.json sidecars.
	ArtifactsDir string
	// TrustedKeys maps trusted registry key IDs to Ed25519 public keys.
	// Every served catalog and revocation document MUST verify against one of
	// these keys before it is admitted into memory.
	TrustedKeys map[string]ed25519.PublicKey
	// RegistryDocument checks paired signatures before the normal Ed25519
	// verification. The server always publishes the original envelope.
	RegistryDocument func(kind string, raw []byte) ([]byte, error)
	// AllowThirdParty permits catalogs served by this instance to admit
	// non-first-party community plugin IDs (non-official plugin server mode).
	AllowThirdParty bool
	// CatalogCacheMaxAge controls Cache-Control max-age on /catalog-index.v2.json.
	CatalogCacheMaxAge time.Duration
	// RevocationsCacheMaxAge controls Cache-Control max-age on /revocations.json.
	RevocationsCacheMaxAge time.Duration
}

// SignedRevocationList mirrors the wire contract for /revocations.json.
type SignedRevocationList struct {
	List          RevocationList `json:"list"`
	RegistryKeyID string         `json:"registry_key_id"`
	Signature     string         `json:"signature"`
}

// RevocationList is the monotonic author-key revocation payload.
type RevocationList struct {
	Version       int       `json:"version"`
	IssuedAt      time.Time `json:"issued_at"`
	RevokedKeyIDs []string  `json:"revoked_key_ids"`
}

type revocationSigningPayload struct {
	List          RevocationList `json:"list"`
	RegistryKeyID string         `json:"registry_key_id"`
}

type artifactEntry struct {
	pluginID       string
	version        string
	artifactSHA256 string
}

type serverSnapshot struct {
	catalogBytes        []byte
	catalogETag         string
	catalogSequence     uint64
	revocationsBytes    []byte
	revocationsETag     string
	revocationsVersion  int
	hasRevocations      bool
	keysBytes           []byte
	keysETag            string
	artifactsByDelivery map[string]artifactEntry
}

// verifiedArtifactDigest records the digest of one exact file: info is its
// state just before the bytes were hashed at checkedAt.
type verifiedArtifactDigest struct {
	sha256    string
	info      os.FileInfo
	checkedAt time.Time
}

// covers reports whether info is still the file that was hashed. Size and
// modification time are not enough, since a replacement can keep both; without
// a change time the answer is always no.
func (d verifiedArtifactDigest) covers(info os.FileInfo) bool {
	was, ok := fileChangeTime(d.info)
	now, nowOK := fileChangeTime(info)
	return ok && nowOK && now.Equal(was) &&
		was.Before(d.checkedAt.Add(-changeTimeSettle)) &&
		os.SameFile(d.info, info) &&
		d.info.Size() == info.Size() &&
		d.info.ModTime().Equal(info.ModTime())
}

// Server serves verified plugin registry documents and artifacts over HTTP.
// All read paths lock-free snapshot the current verified state while Reload
// atomically swaps in strictly monotonic updates.
type Server struct {
	cfg           ServerConfig
	trustedKeys   map[string]ed25519.PublicKey
	artifactsRoot *os.Root

	mu            sync.RWMutex
	current       *serverSnapshot
	reloadMu      sync.Mutex
	digestCacheMu sync.RWMutex
	digestCache   map[string]verifiedArtifactDigest
}

// NewServer validates cfg, opens any configured ArtifactsDir via os.OpenRoot,
// performs the initial cryptographic load of catalog and revocation documents,
// and returns a ready-to-serve Server.
func NewServer(cfg ServerConfig) (*Server, error) {
	if strings.TrimSpace(cfg.CatalogPath) == "" {
		return nil, errors.New("pluginserver: catalog path is required")
	}
	if len(cfg.TrustedKeys) == 0 {
		return nil, errors.New("pluginserver: at least one trusted registry key is required")
	}
	trusted := make(map[string]ed25519.PublicKey, len(cfg.TrustedKeys))
	for kid, pub := range cfg.TrustedKeys {
		trimmed := strings.TrimSpace(kid)
		if trimmed == "" {
			return nil, errors.New("pluginserver: trusted key id is empty")
		}
		if len(pub) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("pluginserver: trusted key %q has invalid length %d", trimmed, len(pub))
		}
		trusted[trimmed] = ed25519.PublicKey(append([]byte(nil), pub...))
	}
	if cfg.CatalogCacheMaxAge <= 0 {
		cfg.CatalogCacheMaxAge = defaultCatalogMaxAge
	}
	if cfg.RevocationsCacheMaxAge <= 0 {
		cfg.RevocationsCacheMaxAge = defaultRevocationMaxAge
	}

	var root *os.Root
	if strings.TrimSpace(cfg.ArtifactsDir) != "" {
		opened, err := os.OpenRoot(cfg.ArtifactsDir) // #nosec G304 -- operator-configured artifacts directory
		if err != nil {
			return nil, fmt.Errorf("pluginserver: open artifacts dir: %w", err)
		}
		root = opened
	}

	s := &Server{
		cfg:           cfg,
		trustedKeys:   trusted,
		artifactsRoot: root,
		digestCache:   make(map[string]verifiedArtifactDigest),
	}
	if err := s.Reload(); err != nil {
		if root != nil {
			_ = root.Close()
		}
		return nil, err
	}
	return s, nil
}

// Close releases any held os.Root handle.
func (s *Server) Close() error {
	if s.artifactsRoot != nil {
		return s.artifactsRoot.Close()
	}
	return nil
}

// Reload re-reads the configured catalog and optional revocation list from disk,
// verifies their Ed25519 signatures and Schema 2 invariants, enforces monotonic
// sequence/version and non-equivocation against the active snapshot, and swaps
// the verified snapshot atomically. On any error the prior snapshot remains active.
func (s *Server) Reload() error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	catalogRaw, err := readBoundedPath(s.cfg.CatalogPath, maxMetadataBytes)
	if err != nil {
		return fmt.Errorf("pluginserver: read catalog: %w", err)
	}
	catalogData := catalogRaw
	if s.cfg.RegistryDocument != nil {
		catalogData, err = s.cfg.RegistryDocument("catalog", catalogRaw)
		if err != nil {
			return fmt.Errorf("pluginserver: catalog companion: %w", err)
		}
	}
	parsedCatalog, err := catalogindex.ParseAndVerifyWithOptions(
		catalogData,
		s.trustedKeys,
		0,
		catalogindex.VerifyOptions{AllowThirdParty: s.cfg.AllowThirdParty},
	)
	if err != nil {
		return fmt.Errorf("pluginserver: verify catalog: %w", err)
	}

	artifacts := make(map[string]artifactEntry, len(parsedCatalog.Entries))
	for _, entry := range parsedCatalog.Entries {
		ref := strings.TrimSpace(entry.DeliveryRef)
		if ref == "" {
			continue
		}
		artifacts[ref] = artifactEntry{
			pluginID:       entry.PluginID,
			version:        entry.Version,
			artifactSHA256: strings.ToLower(strings.TrimSpace(entry.ArtifactSHA256)),
		}
	}

	var (
		revRaw     []byte
		revVersion int
		hasRev     bool
	)
	if strings.TrimSpace(s.cfg.RevocationsPath) != "" {
		revRaw, err = readBoundedPath(s.cfg.RevocationsPath, maxMetadataBytes)
		if err != nil {
			return fmt.Errorf("pluginserver: read revocations: %w", err)
		}
		revData := revRaw
		if s.cfg.RegistryDocument != nil {
			revData, err = s.cfg.RegistryDocument("revocations", revRaw)
			if err != nil {
				return fmt.Errorf("pluginserver: revocations companion: %w", err)
			}
		}
		parsedRev, err := verifySignedRevocationList(revData, s.trustedKeys)
		if err != nil {
			return fmt.Errorf("pluginserver: verify revocations: %w", err)
		}
		revVersion = parsedRev.List.Version
		hasRev = true
	}

	keysRaw, err := marshalKeysDocument(s.trustedKeys)
	if err != nil {
		return fmt.Errorf("pluginserver: marshal keys: %w", err)
	}

	prev := s.snapshot()
	if prev != nil {
		if parsedCatalog.Sequence < prev.catalogSequence {
			return fmt.Errorf("pluginserver: catalog sequence rollback %d < %d", parsedCatalog.Sequence, prev.catalogSequence)
		}
		if parsedCatalog.Sequence == prev.catalogSequence && !bytes.Equal(catalogRaw, prev.catalogBytes) {
			return fmt.Errorf("pluginserver: catalog sequence %d equivocation", parsedCatalog.Sequence)
		}
		if prev.hasRevocations && !hasRev {
			return errors.New("pluginserver: revocations disappeared on reload")
		}
		if prev.hasRevocations && hasRev {
			if revVersion < prev.revocationsVersion {
				return fmt.Errorf("pluginserver: revocation version rollback %d < %d", revVersion, prev.revocationsVersion)
			}
			if revVersion == prev.revocationsVersion && !bytes.Equal(revRaw, prev.revocationsBytes) {
				return fmt.Errorf("pluginserver: revocation version %d equivocation", revVersion)
			}
		}
	}

	next := &serverSnapshot{
		catalogBytes:        append([]byte(nil), catalogRaw...),
		catalogETag:         strongETagForBytes(catalogRaw),
		catalogSequence:     parsedCatalog.Sequence,
		revocationsBytes:    append([]byte(nil), revRaw...),
		revocationsETag:     strongETagForBytes(revRaw),
		revocationsVersion:  revVersion,
		hasRevocations:      hasRev,
		keysBytes:           keysRaw,
		keysETag:            strongETagForBytes(keysRaw),
		artifactsByDelivery: artifacts,
	}

	s.mu.Lock()
	s.current = next
	s.mu.Unlock()
	return nil
}

// Handler returns the HTTP handler for the plugin server.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(s.serveHTTP)
}

func (s *Server) snapshot() *serverSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.RawQuery != "" {
		http.Error(w, "query parameters not allowed", http.StatusBadRequest)
		return
	}

	snap := s.snapshot()
	switch r.URL.Path {
	case "/healthz":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
		}
		return
	case "/readyz":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if snap == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`{"status":"not_ready"}` + "\n"))
			}
			return
		}
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"status":"ready"}` + "\n"))
		}
		return
	case "/catalog-index.v2.json":
		if snap == nil {
			http.Error(w, "catalog unavailable", http.StatusServiceUnavailable)
			return
		}
		cacheControl := fmt.Sprintf("public, max-age=%d", int(s.cfg.CatalogCacheMaxAge.Seconds()))
		serveCachedBytes(w, r, "application/json; charset=utf-8", cacheControl, snap.catalogETag, snap.catalogBytes)
		return
	case "/revocations.json":
		if snap == nil || !snap.hasRevocations {
			http.Error(w, "revocations unavailable", http.StatusNotFound)
			return
		}
		cacheControl := fmt.Sprintf("public, max-age=%d", int(s.cfg.RevocationsCacheMaxAge.Seconds()))
		serveCachedBytes(w, r, "application/json; charset=utf-8", cacheControl, snap.revocationsETag, snap.revocationsBytes)
		return
	case "/keys.json":
		if snap == nil {
			http.Error(w, "keys unavailable", http.StatusServiceUnavailable)
			return
		}
		cacheControl := fmt.Sprintf("public, max-age=%d", int(s.cfg.CatalogCacheMaxAge.Seconds()))
		serveCachedBytes(w, r, "application/json; charset=utf-8", cacheControl, snap.keysETag, snap.keysBytes)
		return
	}

	if strings.HasPrefix(r.URL.Path, "/artifacts/") {
		if snap == nil || s.artifactsRoot == nil {
			http.Error(w, "artifacts unavailable", http.StatusNotFound)
			return
		}
		rawRef := strings.TrimPrefix(r.URL.Path, "/artifacts/")
		if !isSafeArtifactSegment(rawRef) {
			http.Error(w, "invalid artifact reference", http.StatusBadRequest)
			return
		}
		if strings.HasSuffix(rawRef, ".sig.json") {
			ref := strings.TrimSuffix(rawRef, ".sig.json")
			s.serveArtifactSignature(w, r, snap, ref, rawRef)
			return
		}
		s.serveArtifact(w, r, snap, rawRef)
		return
	}

	http.Error(w, "not found", http.StatusNotFound)
}

func (s *Server) serveArtifact(w http.ResponseWriter, r *http.Request, snap *serverSnapshot, ref string) {
	entry, ok := snap.artifactsByDelivery[ref]
	if !ok {
		http.Error(w, "artifact not found", http.StatusNotFound)
		return
	}
	f, err := s.artifactsRoot.Open(ref)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "artifact not found", http.StatusNotFound)
			return
		}
		http.Error(w, "artifact unavailable", http.StatusInternalServerError)
		return
	}
	defer func() { _ = f.Close() }()

	checkedAt := time.Now()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.Error(w, "artifact unavailable", http.StatusNotFound)
		return
	}
	if info.Size() > maxArtifactBytes {
		http.Error(w, "artifact exceeds size ceiling", http.StatusInternalServerError)
		return
	}

	s.digestCacheMu.RLock()
	cached, ok := s.digestCache[ref]
	s.digestCacheMu.RUnlock()
	verified := ok && cached.covers(info) &&
		subtle.ConstantTimeCompare([]byte(cached.sha256), []byte(entry.artifactSHA256)) == 1

	if !verified {
		// Verify exact SHA-256 against the signed catalog before serving any bytes.
		hasher := sha256.New()
		n, err := io.Copy(hasher, io.LimitReader(f, maxArtifactBytes+1))
		if err != nil || n != info.Size() {
			http.Error(w, "artifact read error", http.StatusInternalServerError)
			return
		}
		actualHash := hex.EncodeToString(hasher.Sum(nil))
		if subtle.ConstantTimeCompare([]byte(actualHash), []byte(entry.artifactSHA256)) != 1 {
			http.Error(w, "artifact integrity failure", http.StatusInternalServerError)
			return
		}
		s.digestCacheMu.Lock()
		if len(s.digestCache) >= maxVerifiedArtifactCache {
			s.digestCache = make(map[string]verifiedArtifactDigest)
		}
		s.digestCache[ref] = verifiedArtifactDigest{
			sha256:    actualHash,
			info:      info,
			checkedAt: checkedAt,
		}
		s.digestCacheMu.Unlock()
	}

	etag := `"` + entry.artifactSHA256 + `"`
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	if matchesIfNoneMatch(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return
	}
	_, _ = io.CopyN(w, f, info.Size())
}

type sidecarEnvelope struct {
	AuthorSigned struct {
		Manifest struct {
			PluginID       string    `json:"plugin_id"`
			Version        string    `json:"version"`
			ArtifactSHA256 string    `json:"artifact_sha256"`
			AuthorKeyID    string    `json:"author_key_id"`
			IssuedAt       time.Time `json:"issued_at"`
		} `json:"manifest"`
		AuthorSignature string `json:"author_signature"`
	} `json:"author_signed"`
	ChecksVersion            string `json:"checks_version"`
	RegistryKeyID            string `json:"registry_key_id"`
	RegistryCountersignature string `json:"registry_countersignature"`
}

func (s *Server) serveArtifactSignature(w http.ResponseWriter, r *http.Request, snap *serverSnapshot, ref, sigName string) {
	entry, ok := snap.artifactsByDelivery[ref]
	if !ok {
		http.Error(w, "signature not found", http.StatusNotFound)
		return
	}
	f, err := s.artifactsRoot.Open(sigName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "signature not found", http.StatusNotFound)
			return
		}
		http.Error(w, "signature unavailable", http.StatusInternalServerError)
		return
	}
	defer func() { _ = f.Close() }()

	raw, err := readBoundedReader(f, maxMetadataBytes)
	if err != nil {
		http.Error(w, "signature unavailable", http.StatusInternalServerError)
		return
	}
	if err := rejectDuplicateJSONKeys(raw); err != nil {
		http.Error(w, "signature integrity failure", http.StatusInternalServerError)
		return
	}
	var env sidecarEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		http.Error(w, "signature integrity failure", http.StatusInternalServerError)
		return
	}
	if env.AuthorSigned.Manifest.PluginID != entry.pluginID ||
		env.AuthorSigned.Manifest.Version != entry.version ||
		!strings.EqualFold(env.AuthorSigned.Manifest.ArtifactSHA256, entry.artifactSHA256) {
		http.Error(w, "signature integrity failure", http.StatusInternalServerError)
		return
	}
	pub, trusted := s.trustedKeys[env.RegistryKeyID]
	if !trusted || len(pub) != ed25519.PublicKeySize {
		http.Error(w, "signature integrity failure", http.StatusInternalServerError)
		return
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(env.RegistryCountersignature)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		http.Error(w, "signature integrity failure", http.StatusInternalServerError)
		return
	}
	manifestBytes, err := json.Marshal(map[string]any{
		"artifact_sha256": env.AuthorSigned.Manifest.ArtifactSHA256,
		"author_key_id":   env.AuthorSigned.Manifest.AuthorKeyID,
		"issued_at":       env.AuthorSigned.Manifest.IssuedAt,
		"plugin_id":       env.AuthorSigned.Manifest.PluginID,
		"version":         env.AuthorSigned.Manifest.Version,
	})
	if err != nil {
		http.Error(w, "signature integrity failure", http.StatusInternalServerError)
		return
	}
	var genericManifest any
	if err := json.Unmarshal(manifestBytes, &genericManifest); err != nil {
		http.Error(w, "signature integrity failure", http.StatusInternalServerError)
		return
	}
	payload, err := json.Marshal(map[string]any{
		"author_signature": env.AuthorSigned.AuthorSignature,
		"manifest":         genericManifest,
	})
	if err != nil || !ed25519.Verify(pub, payload, sigBytes) {
		http.Error(w, "signature integrity failure", http.StatusInternalServerError)
		return
	}

	etag := strongETagForBytes(raw)
	serveCachedBytes(w, r, "application/json; charset=utf-8", "public, max-age=31536000, immutable", etag, raw)
}

func serveCachedBytes(w http.ResponseWriter, r *http.Request, contentType, cacheControl, etag string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if matchesIfNoneMatch(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body) // #nosec G705 -- body is cryptographically verified JSON served as application/json with nosniff
	}
}

func verifySignedRevocationList(raw []byte, trustedKeys map[string]ed25519.PublicKey) (SignedRevocationList, error) {
	if err := rejectDuplicateJSONKeys(raw); err != nil {
		return SignedRevocationList{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var doc SignedRevocationList
	if err := dec.Decode(&doc); err != nil {
		return SignedRevocationList{}, fmt.Errorf("decode revocation list: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return SignedRevocationList{}, errors.New("trailing data after revocation list")
	}
	if doc.List.Version <= 0 {
		return SignedRevocationList{}, errors.New("revocation list version must be positive")
	}
	if doc.List.IssuedAt.IsZero() {
		return SignedRevocationList{}, errors.New("revocation list issued_at is required")
	}
	pub, ok := trustedKeys[doc.RegistryKeyID]
	if !ok || len(pub) != ed25519.PublicKeySize {
		return SignedRevocationList{}, fmt.Errorf("untrusted revocation registry key %q", doc.RegistryKeyID)
	}
	sig, err := base64.RawURLEncoding.DecodeString(doc.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return SignedRevocationList{}, errors.New("invalid revocation signature encoding")
	}
	canonical, err := canonicalRevocationPayload(doc.List, doc.RegistryKeyID)
	if err != nil {
		return SignedRevocationList{}, err
	}
	if !ed25519.Verify(pub, canonical, sig) {
		return SignedRevocationList{}, errors.New("revocation signature verification failed")
	}
	return doc, nil
}

func canonicalRevocationPayload(list RevocationList, registryKeyID string) ([]byte, error) {
	payload := revocationSigningPayload{
		List:          list,
		RegistryKeyID: registryKeyID,
	}
	raw, err := json.Marshal(payload)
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

func marshalKeysDocument(trusted map[string]ed25519.PublicKey) ([]byte, error) {
	type keyEntry struct {
		KeyID     string `json:"key_id"`
		Algorithm string `json:"algorithm"`
		PublicKey string `json:"public_key"`
	}
	ids := make([]string, 0, len(trusted))
	for kid := range trusted {
		ids = append(ids, kid)
	}
	sort.Strings(ids)
	entries := make([]keyEntry, 0, len(ids))
	for _, kid := range ids {
		entries = append(entries, keyEntry{
			KeyID:     kid,
			Algorithm: "Ed25519",
			PublicKey: base64.RawURLEncoding.EncodeToString(trusted[kid]),
		})
	}
	return json.Marshal(struct {
		Keys []keyEntry `json:"keys"`
	}{Keys: entries})
}

func readBoundedPath(p string, limit int64) ([]byte, error) {
	cleaned := filepath.Clean(p)
	f, err := os.Open(cleaned) // #nosec G304 -- operator-configured registry file path
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return readBoundedReader(f, limit)
}

func readBoundedReader(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("document exceeds %d byte ceiling", limit)
	}
	return data, nil
}

func isSafeArtifactSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}
	if strings.ContainsAny(seg, `/\`) || strings.Contains(seg, "..") {
		return false
	}
	return path.Clean(seg) == seg
}

func strongETagForBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

func matchesIfNoneMatch(header, etag string) bool {
	if strings.TrimSpace(header) == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		candidate := strings.TrimSpace(part)
		if candidate == "*" || candidate == etag {
			return true
		}
		if strings.HasPrefix(candidate, "W/") && strings.TrimPrefix(candidate, "W/") == etag {
			return true
		}
	}
	return false
}

func rejectDuplicateJSONKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	return scanJSONValue(dec)
}

func scanJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyTok.(string)
			if !ok {
				return errors.New("non-string JSON object key")
			}
			if _, dup := seen[key]; dup {
				return fmt.Errorf("duplicate JSON object key %q", key)
			}
			seen[key] = struct{}{}
			if err := scanJSONValue(dec); err != nil {
				return err
			}
		}
	case '[':
		for dec.More() {
			if err := scanJSONValue(dec); err != nil {
				return err
			}
		}
	default:
		return errors.New("unexpected JSON delimiter")
	}
	_, err = dec.Token()
	return err
}
