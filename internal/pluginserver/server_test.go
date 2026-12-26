package pluginserver

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/plugin-sdk/catalogindex"
)

func buildSignedCatalog(t *testing.T, priv ed25519.PrivateKey, keyID string, seq uint64, pluginID, deliveryRef, artifactHex string) []byte {
	t.Helper()
	_, reviewer, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	const license = "LicenseRef-Test-Fixture"
	const reviewerID = "Test fixture reviewer (not a real person)"
	policy, err := catalogindex.SignPolicy(catalogindex.Policy{
		PolicyID:              "TEST-FIXTURE-POLICY-not-for-production",
		IssuedAt:              time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
		Licenses:              []catalogindex.PolicyLicense{{Expression: license}},
		Reviewers:             []catalogindex.PolicyReviewer{{KeyID: "reviewer", Identity: reviewerID, PublicKey: base64.RawURLEncoding.EncodeToString(reviewer.Public().(ed25519.PublicKey))}},
		AttestationMaxAgeDays: 365,
	}, keyID, priv)
	if err != nil {
		t.Fatal(err)
	}
	policyDigest, err := catalogindex.PolicyDigest(policy.Policy)
	if err != nil {
		t.Fatal(err)
	}
	entry := catalogindex.Entry{
		PluginID:       pluginID,
		Version:        "1.0.0",
		SDKFloor:       "0.4.0",
		SDKCeiling:     "0.5.1",
		ArtifactSHA256: artifactHex,
		DeliveryRef:    deliveryRef,
		Legal: catalogindex.Legal{
			LicenseExpression: license,
			Notices:           []catalogindex.Notice{{Path: "LICENSE", SHA256: strings.Repeat("b", 64)}},
			SourceRepository:  "https://example.invalid/fixture/" + pluginID,
			SourceCommit:      strings.Repeat("c", 40),
			SourceSHA256:      strings.Repeat("d", 64),
			ProvenanceSHA256:  strings.Repeat("e", 64),
			RightsAttestation: catalogindex.RightsAttestation{
				ReviewerKeyID:    "reviewer",
				ReviewerIdentity: reviewerID,
				ReviewedAt:       time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC),
				Disposition:      catalogindex.DispositionApproved,
			},
		},
	}
	entry.Legal.RightsAttestation, err = catalogindex.SignRightsAttestation(entry, policyDigest, reviewer)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := catalogindex.SignIndex(catalogindex.Index{
		SchemaVersion: catalogindex.SchemaVersion,
		Sequence:      seq,
		IssuedAt:      time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
		Entries:       []catalogindex.Entry{entry},
	}, policy, keyID, priv)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(signed)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func buildSignedRevocations(t *testing.T, priv ed25519.PrivateKey, keyID string, version int, revoked []string) []byte {
	t.Helper()
	list := RevocationList{
		Version:       version,
		IssuedAt:      time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
		RevokedKeyIDs: revoked,
	}
	canonical, err := canonicalRevocationPayload(list, keyID)
	if err != nil {
		t.Fatal(err)
	}
	doc := SignedRevocationList{
		List:          list,
		RegistryKeyID: keyID,
		Signature:     base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, canonical)),
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func buildSignedSidecar(t *testing.T, priv ed25519.PrivateKey, keyID, pluginID, version, artifactHex string) []byte {
	t.Helper()
	issuedAt := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	manifestMap := map[string]any{
		"artifact_sha256": artifactHex,
		"author_key_id":   "author-1",
		"issued_at":       issuedAt,
		"plugin_id":       pluginID,
		"version":         version,
	}
	manifestBytes, err := json.Marshal(manifestMap)
	if err != nil {
		t.Fatal(err)
	}
	var genericManifest any
	if err := json.Unmarshal(manifestBytes, &genericManifest); err != nil {
		t.Fatal(err)
	}
	authorSig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, manifestBytes))
	payload, err := json.Marshal(map[string]any{
		"author_signature": authorSig,
		"manifest":         genericManifest,
	})
	if err != nil {
		t.Fatal(err)
	}
	regSig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, payload))
	doc := map[string]any{
		"author_signed": map[string]any{
			"manifest":         genericManifest,
			"author_signature": authorSig,
		},
		"checks_version":            "1",
		"registry_key_id":           keyID,
		"registry_countersignature": regSig,
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestServerServesCatalogRevocationsKeysArtifactsAndSidecars(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	artifactsDir := filepath.Join(dir, "artifacts")
	if err := os.MkdirAll(artifactsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	artifactBytes := []byte("signed-plugin-artifact-payload")
	sum := sha256.Sum256(artifactBytes)
	artifactHex := hex.EncodeToString(sum[:])
	deliveryRef := "filmtv-1.0.0.tar.gz"
	if err := os.WriteFile(filepath.Join(artifactsDir, deliveryRef), artifactBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	sigDoc := buildSignedSidecar(t, priv, "reg-1", "filmtv", "1.0.0", artifactHex)
	if err := os.WriteFile(filepath.Join(artifactsDir, deliveryRef+".sig.json"), sigDoc, 0o600); err != nil {
		t.Fatal(err)
	}

	catalogPath := filepath.Join(dir, "catalog-index.v2.json")
	catalogBytes := buildSignedCatalog(t, priv, "reg-1", 1, "filmtv", deliveryRef, artifactHex)
	if err := os.WriteFile(catalogPath, catalogBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	revPath := filepath.Join(dir, "revocations.json")
	revBytes := buildSignedRevocations(t, priv, "reg-1", 1, []string{"author-old"})
	if err := os.WriteFile(revPath, revBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(ServerConfig{
		CatalogPath:     catalogPath,
		RevocationsPath: revPath,
		ArtifactsDir:    artifactsDir,
		TrustedKeys:     map[string]ed25519.PublicKey{"reg-1": pub},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer func() { _ = srv.Close() }()

	h := srv.Handler()

	// Health and readiness probes.
	for _, probe := range []string{"/healthz", "/readyz"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, probe, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", probe, rec.Code)
		}
	}

	// Method and query-string enforcement.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/catalog-index.v2.json", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST catalog = %d, want 405", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/catalog-index.v2.json?foo=bar", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET catalog with query = %d, want 400", rec.Code)
	}

	// Catalog GET, ETag 304, and HEAD.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/catalog-index.v2.json", nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), catalogBytes) {
		t.Fatalf("GET catalog = %d, bytes match=%v", rec.Code, bytes.Equal(rec.Body.Bytes(), catalogBytes))
	}
	etag := rec.Header().Get("ETag")
	req304 := httptest.NewRequest(http.MethodGet, "/catalog-index.v2.json", nil)
	req304.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req304)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("GET catalog with matching ETag = %d, want 304", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/catalog-index.v2.json", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD catalog = %d len=%d, want 200 empty body", rec.Code, rec.Body.Len())
	}

	// Revocations and keys.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/revocations.json", nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), revBytes) {
		t.Fatalf("GET revocations = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/keys.json", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"key_id":"reg-1"`) {
		t.Fatalf("GET keys = %d body=%q", rec.Code, rec.Body.String())
	}

	// Artifact delivery, sidecar signature, path traversal rejection, and tamper fail-closed.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/artifacts/"+deliveryRef, nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), artifactBytes) {
		t.Fatalf("GET artifact = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/artifacts/"+deliveryRef+".sig.json", nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), sigDoc) {
		t.Fatalf("GET artifact sig = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/artifacts/..%2Fcatalog-index.v2.json", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("traversal artifact = %d, want 400", rec.Code)
	}

	// Tamper artifact on disk -> must fail closed with 500 and serve no tampered bytes.
	if err := os.WriteFile(filepath.Join(artifactsDir, deliveryRef), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/artifacts/"+deliveryRef, nil))
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "tampered") {
		t.Fatalf("tampered artifact = %d body=%q, want 500 without tampered bytes", rec.Code, rec.Body.String())
	}

	// Tamper sidecar to untrusted registry key -> must fail closed with 500.
	if err := os.WriteFile(filepath.Join(artifactsDir, deliveryRef+".sig.json"), []byte(`{"author_signed":{"manifest":{"plugin_id":"filmtv","version":"1.0.0","artifact_sha256":"`+artifactHex+`"}},"registry_key_id":"unknown"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/artifacts/"+deliveryRef+".sig.json", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("untrusted sidecar = %d, want 500", rec.Code)
	}
}

func TestServerReloadGuardsRollbackEquivocationAndConcurrentReaders(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	catalogPath := filepath.Join(dir, "catalog-index.v2.json")
	revPath := filepath.Join(dir, "revocations.json")

	catSeq2 := buildSignedCatalog(t, priv, "reg-1", 2, "music", "music-1.0.0.tar.gz", strings.Repeat("a", 64))
	revV2 := buildSignedRevocations(t, priv, "reg-1", 2, []string{"k1"})
	if err := os.WriteFile(catalogPath, catSeq2, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(revPath, revV2, 0o600); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(ServerConfig{
		CatalogPath:     catalogPath,
		RevocationsPath: revPath,
		TrustedKeys:     map[string]ed25519.PublicKey{"reg-1": pub},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer func() { _ = srv.Close() }()

	// Rollback catalog sequence 1 < 2 must fail and keep sequence 2 active.
	catSeq1 := buildSignedCatalog(t, priv, "reg-1", 1, "music", "music-1.0.0.tar.gz", strings.Repeat("a", 64))
	if err := os.WriteFile(catalogPath, catSeq1, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := srv.Reload(); err == nil {
		t.Fatal("Reload accepted catalog sequence rollback")
	}

	// Equivocation at sequence 2 with different bytes must fail.
	catSeq2Alt := buildSignedCatalog(t, priv, "reg-1", 2, "photos", "photos-1.0.0.tar.gz", strings.Repeat("f", 64))
	if err := os.WriteFile(catalogPath, catSeq2Alt, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := srv.Reload(); err == nil {
		t.Fatal("Reload accepted catalog sequence equivocation")
	}

	// Rollback revocations version 1 < 2 must fail.
	if err := os.WriteFile(catalogPath, catSeq2, 0o600); err != nil {
		t.Fatal(err)
	}
	revV1 := buildSignedRevocations(t, priv, "reg-1", 1, []string{"k1"})
	if err := os.WriteFile(revPath, revV1, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := srv.Reload(); err == nil {
		t.Fatal("Reload accepted revocation version rollback")
	}

	// Concurrent reads while advancing to sequence 3 / revocation version 3 under -race.
	catSeq3 := buildSignedCatalog(t, priv, "reg-1", 3, "photos", "photos-1.0.0.tar.gz", strings.Repeat("f", 64))
	revV3 := buildSignedRevocations(t, priv, "reg-1", 3, []string{"k1", "k2"})
	if err := os.WriteFile(catalogPath, catSeq3, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(revPath, revV3, 0o600); err != nil {
		t.Fatal(err)
	}

	h := srv.Handler()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/catalog-index.v2.json", nil))
				if rec.Code != http.StatusOK {
					t.Errorf("concurrent GET catalog = %d", rec.Code)
				}
			}
		}()
	}
	if err := srv.Reload(); err != nil {
		t.Fatalf("Reload to seq 3: %v", err)
	}
	wg.Wait()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/catalog-index.v2.json", nil))
	if !bytes.Equal(rec.Body.Bytes(), catSeq3) {
		t.Fatal("active catalog did not advance to sequence 3")
	}
}

func TestServerAllowThirdPartyHostsCommunityPluginsAndRejectsByDefault(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	artifactsDir := filepath.Join(dir, "artifacts")
	if err := os.MkdirAll(artifactsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	unsignedBytes := []byte("unsigned-community-addon")
	unsignedSum := sha256.Sum256(unsignedBytes)
	unsignedHex := hex.EncodeToString(unsignedSum[:])
	deliveryRef := "community-comics-1.0.0.bfp"
	if err := os.WriteFile(filepath.Join(artifactsDir, deliveryRef), unsignedBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	catalogPath := filepath.Join(dir, "catalog-index.v2.json")
	catalogBytes := buildSignedCatalog(t, priv, "comm-1", 1, "community-comics", deliveryRef, unsignedHex)
	if err := os.WriteFile(catalogPath, catalogBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Default configuration rejects non-first-party plugin IDs.
	if _, err := NewServer(ServerConfig{
		CatalogPath:  catalogPath,
		ArtifactsDir: artifactsDir,
		TrustedKeys:  map[string]ed25519.PublicKey{"comm-1": pub},
	}); err == nil {
		t.Fatal("expected NewServer with AllowThirdParty=false to reject third-party plugin ID")
	}

	// Non-official mode serves third-party catalogs, keys, and verified artifacts (with 404 for absent .sig.json).
	srv, err := NewServer(ServerConfig{
		CatalogPath:     catalogPath,
		ArtifactsDir:    artifactsDir,
		TrustedKeys:     map[string]ed25519.PublicKey{"comm-1": pub},
		AllowThirdParty: true,
	})
	if err != nil {
		t.Fatalf("NewServer(AllowThirdParty=true): %v", err)
	}
	defer func() { _ = srv.Close() }()

	h := srv.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/catalog-index.v2.json", nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), catalogBytes) {
		t.Fatalf("GET catalog = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/keys.json", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"key_id":"comm-1"`) {
		t.Fatalf("GET keys = %d body=%q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/artifacts/"+deliveryRef, nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), unsignedBytes) {
		t.Fatalf("GET artifact = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/artifacts/"+deliveryRef+".sig.json", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET absent .sig.json = %d, want 404", rec.Code)
	}

	// Writing a valid countersigned sidecar switches .sig.json from 404 to 200.
	sigDoc := buildSignedSidecar(t, priv, "comm-1", "community-comics", "1.0.0", unsignedHex)
	if err := os.WriteFile(filepath.Join(artifactsDir, deliveryRef+".sig.json"), sigDoc, 0o600); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/artifacts/"+deliveryRef+".sig.json", nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), sigDoc) {
		t.Fatalf("GET present .sig.json = %d", rec.Code)
	}

	// Forged signature bytes in .sig.json must be rejected with 500.
	forgedDoc := bytes.Replace(sigDoc, []byte(`"checks_version":"1"`), []byte(`"checks_version":"1"`), 1)
	var parsed map[string]any
	if err := json.Unmarshal(forgedDoc, &parsed); err != nil {
		t.Fatal(err)
	}
	parsed["registry_countersignature"] = base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	forgedBytes, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifactsDir, deliveryRef+".sig.json"), forgedBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/artifacts/"+deliveryRef+".sig.json", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("GET forged .sig.json = %d, want 500", rec.Code)
	}

	// Second GET on artifact uses verified digest cache; cache stays bounded.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/artifacts/"+deliveryRef, nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), unsignedBytes) {
		t.Fatalf("GET cached artifact = %d", rec.Code)
	}
	srv.digestCacheMu.RLock()
	cachedLen := len(srv.digestCache)
	srv.digestCacheMu.RUnlock()
	if cachedLen != 1 {
		t.Fatalf("digestCache len = %d, want 1", cachedLen)
	}
}
