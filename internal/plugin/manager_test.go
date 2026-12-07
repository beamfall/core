package plugin

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/pluginserver"
	sdk "github.com/beamfall/plugin-sdk"
	"github.com/beamfall/plugin-sdk/catalogindex"
)

func TestAddonManagerE2ERegistryInstallOfflineSideloadRemoveRollback(t *testing.T) {
	ctx := context.Background()

	// Registry + author + policy reviewer keys.
	regPub, regPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	authPub, authPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	revPub, revPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	const (
		regKeyID      = "reg-main"
		authorKeyID   = "author-1"
		checksVersion = "checks-v1"
	)

	// Build a valid declarative bundle artifact for a first-party catalog ID ("music")
	// served by pluginserver.NewServer.
	musicBundle := inventoryBundle("music")
	musicBundle.Version = "2.1.0"
	musicBundle.SDKFloor = sdk.Version
	musicArtifact := inventoryArtifact(t, musicBundle)
	musicSum := sha256.Sum256(musicArtifact)
	musicHex := hex.EncodeToString(musicSum[:])
	musicDelivery := "music-2.1.0.json"
	musicEnv := buildCountersignedEnvelope(t, string(musicBundle.ID), musicBundle.Version, musicHex, authorKeyID, authPriv, regKeyID, regPriv, checksVersion)

	serverDir := t.TempDir()
	artifactsDir := filepath.Join(serverDir, "artifacts")
	if err := os.MkdirAll(artifactsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifactsDir, musicDelivery), musicArtifact, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifactsDir, musicDelivery+".sig.json"), musicEnv, 0o600); err != nil {
		t.Fatal(err)
	}

	catalogBytes := buildManagerTestCatalog(t, regPriv, regKeyID, 1, musicBundle.ID, musicBundle.Version, musicDelivery, musicHex, revPub, revPriv)
	catalogPath := filepath.Join(serverDir, "catalog-index.v2.json")
	if err := os.WriteFile(catalogPath, catalogBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	revPath := filepath.Join(serverDir, "revocations.json")
	if err := os.WriteFile(revPath, signedRevocationJSON(t, regPriv, regKeyID, 1, []string{"revoked-old"}), 0o600); err != nil {
		t.Fatal(err)
	}

	ps, err := pluginserver.NewServer(pluginserver.ServerConfig{
		CatalogPath:     catalogPath,
		RevocationsPath: revPath,
		ArtifactsDir:    artifactsDir,
		TrustedKeys:     map[string]ed25519.PublicKey{regKeyID: regPub},
	})
	if err != nil {
		t.Fatalf("pluginserver.NewServer: %v", err)
	}
	defer func() { _ = ps.Close() }()

	var serverHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverHits.Add(1)
		ps.Handler().ServeHTTP(w, r)
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	compiledBase := inventoryBundle("filmtv")
	invDir := filepath.Join(dataDir, "plugins", "inventory")
	inv, err := OpenInventory(invDir, []Bundle{compiledBase})
	if err != nil {
		t.Fatal(err)
	}

	roots := PluginTrustRoots{
		Authors:        map[string]ed25519.PublicKey{authorKeyID: authPub},
		ChecksVersions: map[string]struct{}{checksVersion: {}},
	}
	mgr := NewAddonManager(dataDir, inv, roots)

	// 1. Save & validate registry config.
	if _, err := mgr.SaveConfig(RegistryConfig{
		SchemaVersion: 1,
		Registries:    []RegistrySource{{ID: "bad id", Name: "Bad", BaseURL: srv.URL, Enabled: true}},
	}); err == nil {
		t.Fatal("expected SaveConfig to reject invalid registry ID")
	}

	regPubEncoded := base64.RawURLEncoding.EncodeToString(regPub)
	savedCfg, err := mgr.SaveConfig(RegistryConfig{
		SchemaVersion: 1,
		Registries: []RegistrySource{{
			ID:            "selfhosted",
			Name:          "Self-Hosted Registry",
			BaseURL:       srv.URL,
			PublicKeys:    map[string]string{regKeyID: regPubEncoded},
			ChecksVersion: checksVersion,
			Enabled:       true,
		}},
	})
	if err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	if len(savedCfg.Registries) != 1 || savedCfg.Registries[0].BaseURL != srv.URL {
		t.Fatalf("savedCfg = %#v", savedCfg)
	}

	// 2. Pull catalog from live pluginserver + third-party community registry test.
	catalogEntries, stale, err := mgr.Catalog(ctx, "", true)
	if err != nil || stale || len(catalogEntries) != 1 || catalogEntries[0].Entry.PluginID != "music" {
		t.Fatalf("Catalog = (%#v, %v, %v), want 1 music entry", catalogEntries, stale, err)
	}

	// Also verify AllowThirdParty=true against an httptest registry hosting a non-first-party ID.
	tpBundle := inventoryBundle("community-comics")
	tpArt := inventoryArtifact(t, tpBundle)
	tpSum := sha256.Sum256(tpArt)
	tpHex := hex.EncodeToString(tpSum[:])
	tpCatalog := buildManagerTestCatalog(t, regPriv, regKeyID, 1, tpBundle.ID, tpBundle.Version, "comics.json", tpHex, revPub, revPriv)
	tpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/catalog-index.v2.json" {
			_, _ = w.Write(tpCatalog)
			return
		}
		http.NotFound(w, r)
	}))
	defer tpSrv.Close()

	_, err = mgr.SaveConfig(RegistryConfig{
		SchemaVersion: 1,
		Registries: []RegistrySource{
			savedCfg.Registries[0],
			{
				ID:              "community",
				Name:            "Community",
				BaseURL:         tpSrv.URL,
				PublicKeys:      map[string]string{regKeyID: regPubEncoded},
				AllowThirdParty: true,
				Enabled:         true,
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveConfig community: %v", err)
	}
	allEntries, _, err := mgr.Catalog(ctx, "community", true)
	if err != nil || len(allEntries) != 1 || allEntries[0].Entry.PluginID != "community-comics" {
		t.Fatalf("community Catalog = (%#v, %v), want community-comics", allEntries, err)
	}

	// 3. Offline mode returns cached catalog with zero HTTP calls and refuses remote install.
	if _, err := mgr.SaveConfig(RegistryConfig{
		SchemaVersion: 1,
		OfflineMode:   true,
		Registries:    []RegistrySource{savedCfg.Registries[0]},
	}); err != nil {
		t.Fatal(err)
	}
	hitsBefore := serverHits.Load()
	offlineCatalog, offlineStale, err := mgr.Catalog(ctx, "", true)
	if err != nil || !offlineStale || len(offlineCatalog) != 1 || offlineCatalog[0].Entry.PluginID != "music" {
		t.Fatalf("offline Catalog = (%#v, %v, %v)", offlineCatalog, offlineStale, err)
	}
	if serverHits.Load() != hitsBefore {
		t.Fatalf("offline Catalog made %d HTTP calls, want 0", serverHits.Load()-hitsBefore)
	}
	if _, err := mgr.InstallFromCatalog(ctx, "selfhosted", "music", ""); !errors.Is(err, ErrOfflineMode) {
		t.Fatalf("offline InstallFromCatalog = %v, want ErrOfflineMode", err)
	}

	// Re-enable online mode.
	if _, err := mgr.SaveConfig(savedCfg); err != nil {
		t.Fatal(err)
	}

	// 4. Install signed addon from live pluginserver catalog -> stages -> Apply activates it.
	stagedEntry, err := mgr.InstallFromCatalog(ctx, "selfhosted", "music", "")
	if err != nil {
		t.Fatalf("InstallFromCatalog(music): %v", err)
	}
	if stagedEntry.Trust.State != PluginTrusted {
		t.Fatalf("staged Trust = %q, want Trusted", stagedEntry.Trust.State)
	}
	if !mgr.HasPendingStaged() {
		t.Fatal("expected HasPendingStaged() == true after InstallFromCatalog")
	}

	restartedInv, err := OpenInventory(invDir, []Bundle{compiledBase})
	if err != nil {
		t.Fatal(err)
	}
	appliedBundles, applied, err := restartedInv.Apply()
	if err != nil || !applied || !hasInventoryBundle(appliedBundles, "music") {
		t.Fatalf("Apply after InstallFromCatalog = (%v, %v, %v)", bundleIDs(appliedBundles), applied, err)
	}
	mgr = NewAddonManager(dataDir, restartedInv, roots)

	// 5a. Revoked author key is rejected before staging.
	if err := os.WriteFile(revPath, signedRevocationJSON(t, regPriv, regKeyID, 2, []string{authorKeyID}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ps.Reload(); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.InstallFromCatalog(ctx, "selfhosted", "music", ""); !errors.Is(err, ErrArtifactRejected) {
		t.Fatalf("InstallFromCatalog with revoked author = %v, want ErrArtifactRejected", err)
	}

	// 5b. Tampered artifact bytes fail SHA-256 verification before staging.
	badBytes := []byte("tampered")
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog-index.v2.json":
			_, _ = w.Write(catalogBytes)
		case "/revocations.json":
			_, _ = w.Write(signedRevocationJSON(t, regPriv, regKeyID, 1, nil))
		case "/artifacts/" + musicDelivery:
			_, _ = w.Write(badBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer badSrv.Close()
	if _, err := mgr.SaveConfig(RegistryConfig{
		SchemaVersion: 1,
		Registries: []RegistrySource{{
			ID:            "tamper",
			Name:          "Tamper",
			BaseURL:       badSrv.URL,
			PublicKeys:    map[string]string{regKeyID: regPubEncoded},
			ChecksVersion: checksVersion,
			Enabled:       true,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.InstallFromCatalog(ctx, "tamper", "music", ""); !errors.Is(err, ErrArtifactRejected) {
		t.Fatalf("InstallFromCatalog with tampered artifact = %v, want ErrArtifactRejected", err)
	}

	// 6. Sideload requires explicit confirm: true.
	sideloadBundle := inventoryBundle("local-addon")
	sideloadArt := inventoryArtifact(t, sideloadBundle)
	if _, err := mgr.Sideload(sideloadArt, nil, false); !errors.Is(err, ErrInventoryConfirmation) {
		t.Fatalf("unconfirmed Sideload = %v, want ErrInventoryConfirmation", err)
	}
	sideEntry, err := mgr.Sideload(sideloadArt, nil, true)
	if err != nil {
		t.Fatalf("confirmed Sideload: %v", err)
	}
	if sideEntry.Provenance != ProvenanceSideloaded {
		t.Fatalf("sideload provenance = %q", sideEntry.Provenance)
	}
	restartedInv, err = OpenInventory(invDir, []Bundle{compiledBase})
	if err != nil {
		t.Fatal(err)
	}
	appliedBundles, applied, err = restartedInv.Apply()
	if err != nil || !applied || !hasInventoryBundle(appliedBundles, "local-addon") || !hasInventoryBundle(appliedBundles, "music") {
		t.Fatalf("Apply after Sideload = (%v, %v, %v)", bundleIDs(appliedBundles), applied, err)
	}
	mgr = NewAddonManager(dataDir, restartedInv, roots)

	// 7. Remove stages removal -> Apply drops local-addon -> Rollback stages previous state -> Apply restores it.
	if err := mgr.Remove("local-addon"); err != nil {
		t.Fatalf("Remove(local-addon): %v", err)
	}
	restartedInv, err = OpenInventory(invDir, []Bundle{compiledBase})
	if err != nil {
		t.Fatal(err)
	}
	appliedBundles, applied, err = restartedInv.Apply()
	if err != nil || !applied || hasInventoryBundle(appliedBundles, "local-addon") {
		t.Fatalf("Apply after Remove = (%v, %v, %v)", bundleIDs(appliedBundles), applied, err)
	}
	mgr = NewAddonManager(dataDir, restartedInv, roots)

	restoredCount, err := mgr.Rollback()
	if err != nil || restoredCount != 2 {
		t.Fatalf("Rollback = (%d, %v), want (2, nil)", restoredCount, err)
	}
	restartedInv, err = OpenInventory(invDir, []Bundle{compiledBase})
	if err != nil {
		t.Fatal(err)
	}
	appliedBundles, applied, err = restartedInv.Apply()
	if err != nil || !applied || !hasInventoryBundle(appliedBundles, "local-addon") {
		t.Fatalf("Apply after Rollback = (%v, %v, %v)", bundleIDs(appliedBundles), applied, err)
	}

	listed, err := NewAddonManager(dataDir, restartedInv, roots).ListInstalled()
	if err != nil || len(listed) != 3 {
		t.Fatalf("ListInstalled = (%#v, %v), want 3 entries (filmtv + music + local-addon)", listed, err)
	}
}

func buildCountersignedEnvelope(
	t *testing.T,
	pluginID, version, digestHex string,
	authorKeyID string, authorPriv ed25519.PrivateKey,
	regKeyID string, regPriv ed25519.PrivateKey,
	checksVersion string,
) []byte {
	t.Helper()
	m := artifactManifest{
		PluginID:       pluginID,
		Version:        version,
		ArtifactSHA256: digestHex,
		AuthorKeyID:    authorKeyID,
		IssuedAt:       time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC),
	}
	canonM, err := canonicalManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	authSig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(authorPriv, canonM))
	canonRegPayload, err := canonicalArtifactSigned(canonM, authSig)
	if err != nil {
		t.Fatal(err)
	}
	env := countersignedArtifact{
		AuthorSigned: authorSignedArtifact{
			Manifest:        m,
			AuthorSignature: authSig,
		},
		ChecksVersion:            checksVersion,
		RegistryKeyID:            regKeyID,
		RegistryCountersignature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(regPriv, canonRegPayload)),
	}
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func buildManagerTestCatalog(
	t *testing.T,
	regPriv ed25519.PrivateKey,
	regKeyID string,
	seq uint64,
	pluginID ID,
	version string,
	deliveryRef string,
	artifactHex string,
	revPub ed25519.PublicKey,
	revPriv ed25519.PrivateKey,
) []byte {
	t.Helper()
	const license = "LicenseRef-Test-Fixture"
	const reviewerID = "Test fixture reviewer"
	policy, err := catalogindex.SignPolicy(catalogindex.Policy{
		PolicyID:              "TEST-POLICY",
		IssuedAt:              time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
		Licenses:              []catalogindex.PolicyLicense{{Expression: license}},
		Reviewers:             []catalogindex.PolicyReviewer{{KeyID: "reviewer", Identity: reviewerID, PublicKey: base64.RawURLEncoding.EncodeToString(revPub)}},
		AttestationMaxAgeDays: 365,
	}, regKeyID, regPriv)
	if err != nil {
		t.Fatal(err)
	}
	policyDigest, err := catalogindex.PolicyDigest(policy.Policy)
	if err != nil {
		t.Fatal(err)
	}
	entry := catalogindex.Entry{
		PluginID:       string(pluginID),
		Version:        version,
		SDKFloor:       sdk.Version,
		SDKCeiling:     sdk.Version,
		ArtifactSHA256: artifactHex,
		DeliveryRef:    deliveryRef,
		Legal: catalogindex.Legal{
			LicenseExpression: license,
			Notices:           []catalogindex.Notice{{Path: "LICENSE", SHA256: strings.Repeat("b", 64)}},
			SourceRepository:  "https://example.invalid/plugins/" + string(pluginID),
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
	entry.Legal.RightsAttestation, err = catalogindex.SignRightsAttestation(entry, policyDigest, revPriv)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := catalogindex.SignIndex(catalogindex.Index{
		SchemaVersion: catalogindex.SchemaVersion,
		Sequence:      seq,
		IssuedAt:      time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
		Entries:       []catalogindex.Entry{entry},
	}, policy, regKeyID, regPriv)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(signed)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
