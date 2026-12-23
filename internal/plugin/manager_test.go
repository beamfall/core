package plugin

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/beamfall/core/internal/pluginserver"
	sdk "github.com/beamfall/plugin-sdk"
	"github.com/beamfall/plugin-sdk/catalogindex"
)

func TestInventoryScopedRegistryRevocations(t *testing.T) {
	dir := t.TempDir()
	key := func() (ed25519.PublicKey, ed25519.PrivateKey) {
		pub, priv, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		return pub, priv
	}
	official, officialPriv := key()
	custom, customPriv := key()
	author, authorPriv := key()
	roots := PluginTrustRoots{
		Authors:        map[string]ed25519.PublicKey{"same-author": author},
		Registries:     map[string]RegistryTrustRoot{"official-key": {PublicKey: official, ChecksVersions: map[string]struct{}{"checks": {}}}},
		ChecksVersions: map[string]struct{}{"checks": {}},
	}
	invDir := filepath.Join(dir, "inventory")
	option := WithRegistryTrustVerifier(dir, roots)
	inv, err := OpenInventory(invDir, nil, option)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewAddonManager(dir, inv, roots)
	customSource := RegistrySource{ID: "custom", BaseURL: "https://custom.example.org", Enabled: true, ChecksVersion: "checks",
		PublicKeys: map[string]string{"custom-key": base64.RawURLEncoding.EncodeToString(custom)}}
	cfg := DefaultRegistryConfig(roots)
	cfg.Registries = append([]RegistrySource{customSource}, cfg.Registries...)
	if _, err := mgr.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	stage := func(id, source, signer string, priv ed25519.PrivateKey, wasm bool) {
		t.Helper()
		b := inventoryBundle(id)
		req := signedRegistryRequest(t, b, false)
		req.RegistryID = source
		req.Roots = roots
		if signer == "custom-key" {
			_, r, err := mgr.rootsForRegistry(customSource)
			if err != nil {
				t.Fatal(err)
			}
			req.Roots = r
		}
		if wasm {
			raw, err := BuildBFP(b, []byte{0, 'a', 's', 'm', 1, 0, 0, 0}, []string{"parser"})
			if err != nil {
				t.Fatal(err)
			}
			req.Artifact = raw
			req.Catalog.ArtifactSHA256 = artifactDigest(raw)
		}
		req.Envelope = buildCountersignedEnvelope(t, id, b.Version, req.Catalog.ArtifactSHA256, "same-author", authorPriv, signer, priv, "checks")
		if _, err := inv.Stage(req); err != nil {
			t.Fatal(err)
		}
	}
	stage("legacy-official", "", "official-key", officialPriv, false)
	stage("official-wasm", DefaultOfficialRegistryID, "official-key", officialPriv, true)
	stage("custom-wasm", "custom", "custom-key", customPriv, true)
	stage("legacy-custom", "", "custom-key", customPriv, false)
	if _, ok, err := inv.Apply(); err != nil || !ok {
		t.Fatalf("apply: %v %v", ok, err)
	}

	// A failed catalog fetch must not defer the halt once the signed
	// revocation list has been accepted.
	list := signedRevocationJSON(t, customPriv, "custom-key", 1, []string{"same-author"})
	mgr.SetHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/revocations.json" {
			return nil, errors.New("catalog offline")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(list)))}, nil
	})})
	halted := map[RegistrySigner]bool{}
	mgr.SetRevocationHandler(func(signer RegistrySigner) error { halted[signer] = true; return nil })
	_, _, _ = mgr.Catalog(t.Context(), "custom", true)
	if len(halted) != 1 || !halted[RegistrySigner{RegistryID: "custom", AuthorKeyID: "same-author"}] {
		t.Fatalf("halted %v", halted)
	}

	restarted, err := OpenInventory(invDir, nil, option)
	if err != nil {
		t.Fatal(err)
	}
	active, _, err := restarted.Apply()
	if err != nil || len(active) != 2 || !hasInventoryBundle(active, "official-wasm") || !hasInventoryBundle(active, "legacy-official") {
		t.Fatalf("active: %v %v", bundleIDs(active), err)
	}
	mods, err := restarted.ActiveWASMModules()
	if err != nil || len(mods) != 1 || mods[0].Bundle.ID != "official-wasm" {
		t.Fatalf("wasm: %v %v", mods, err)
	}
	digests, err := restarted.ActiveDeclarativeDigests()
	if err != nil || len(digests) != 1 || digests["legacy-official"] == "" {
		t.Fatalf("declarative: %v %v", digests, err)
	}
	inc, err := restarted.Incompatible()
	if err != nil || len(inc) != 2 || inc[0].Standing.TrustState != PluginRevoked {
		t.Fatalf("incompatible: %v %v", inc, err)
	}
	standings, err := restarted.ActiveStandings()
	if err != nil || standings["custom-wasm"].TrustState != PluginRevoked || standings["official-wasm"].TrustState != PluginTrusted {
		t.Fatalf("standings: %v %v", standings, err)
	}
	// An unreadable list must not restore anything its registry supplied, and
	// must not be mistaken for a tampered or unsigned install.
	cache := mgr.cachePath("custom", "revocations")
	good, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken, err := OpenInventory(invDir, nil, option)
	if err != nil {
		t.Fatal(err)
	}
	active, _, err = broken.Apply()
	if err != nil || len(active) != 2 || hasInventoryBundle(active, "custom-wasm") || hasInventoryBundle(active, "legacy-custom") {
		t.Fatalf("corrupt cache: %v %v", bundleIDs(active), err)
	}
	if err := os.WriteFile(cache, good, 0o600); err != nil {
		t.Fatal(err)
	}
	cli := NewAddonManager(dir, restarted, roots)
	items, err := cli.ListInstalled()
	if err != nil || installationIndex(items)["custom-wasm"].TrustState != PluginRevoked {
		t.Fatalf("list: %v %v", items, err)
	}
	if err := cli.Remove("custom-wasm"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := restarted.Apply(); err != nil || !ok {
		t.Fatalf("remove: %v %v", ok, err)
	}
	if _, found := restarted.findActiveEntry("custom-wasm"); found {
		t.Fatal("revoked entry survived removal")
	}
}

func TestStagingWaitDoesNotBlockRevocation(t *testing.T) {
	inv, err := OpenInventory(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewAddonManager(t.TempDir(), inv, PluginTrustRoots{})
	inv.stageMu.Lock() // a promotion in progress
	removed := make(chan error, 1)
	go func() { removed <- mgr.Remove("missing") }()
	for mgr.staging.TryLock() {
		mgr.staging.Unlock()
		runtime.Gosched()
	}
	free := mgr.mu.TryLock()
	if free {
		mgr.mu.Unlock()
	}
	inv.stageMu.Unlock()
	<-removed
	if !free {
		t.Fatal("manager lock held while waiting for a promotion")
	}
}

func TestEntrySourceMatchesUnrecognizedAuthor(t *testing.T) {
	regPub, regPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, authorPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	bundle := inventoryBundle("unpinned")
	artifact := inventoryArtifact(t, bundle)
	entry := InventoryEntry{
		Origin:   BundleOriginRegistry,
		Artifact: artifact,
		Envelope: buildCountersignedEnvelope(t, "unpinned", bundle.Version, artifactDigest(artifact), "unpinned-author", authorPriv, "custom-key", regPriv, "checks"),
	}
	mgr := NewAddonManager(t.TempDir(), nil, PluginTrustRoots{ChecksVersions: map[string]struct{}{"checks": {}}})
	cfg := RegistryConfig{Registries: []RegistrySource{{ID: "custom", Enabled: true, ChecksVersion: "checks",
		PublicKeys: map[string]string{"custom-key": base64.RawURLEncoding.EncodeToString(regPub)}}}}
	if src, ok := mgr.entrySource(cfg, entry); !ok || src.ID != "custom" {
		t.Fatalf("source = %q %v", src.ID, ok)
	}
}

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
	var halted RegistrySigner
	mgr.SetRevocationHandler(func(signer RegistrySigner) error { halted = signer; return nil })
	if err := os.WriteFile(revPath, signedRevocationJSON(t, regPriv, regKeyID, 2, []string{authorKeyID}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ps.Reload(); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.InstallFromCatalog(ctx, "selfhosted", "music", ""); !errors.Is(err, ErrArtifactRejected) {
		t.Fatalf("InstallFromCatalog with revoked author = %v, want ErrArtifactRejected", err)
	}
	if want := (RegistrySigner{RegistryID: "selfhosted", AuthorKeyID: authorKeyID}); halted != want {
		t.Fatalf("halted %v, want %v", halted, want)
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

func TestAddonManagerNonOfficialServerTrustAndMobileStanding(t *testing.T) {
	ctx := context.Background()

	// Official trust roots (separate keys from any non-official community server).
	officialRegPub, officialRegPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	officialAuthPub, officialAuthPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	officialRevPub, officialRevPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	// Non-official plugin server & community author keys.
	commRegPub, commRegPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	commAuthPub, commAuthPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	commRevPub, commRevPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	const (
		officialRegKeyID  = "official-reg"
		officialAuthKeyID = "official-author"
		commRegKeyID      = "community-reg"
		commAuthKeyID     = "community-author"
		checksVersion     = "checks-v1"
	)

	// Official server artifacts: dynamic signed "music".
	officialBundle := inventoryBundle("music")
	officialBundle.Version = "2.2.0"
	officialBundle.SDKFloor = sdk.Version
	officialArt := inventoryArtifact(t, officialBundle)
	officialSum := sha256.Sum256(officialArt)
	officialHex := hex.EncodeToString(officialSum[:])
	officialDelivery := "music-2.2.0.json"
	officialEnv := buildCountersignedEnvelope(t, string(officialBundle.ID), officialBundle.Version, officialHex, officialAuthKeyID, officialAuthPriv, officialRegKeyID, officialRegPriv, checksVersion)

	offDir := t.TempDir()
	offArtDir := filepath.Join(offDir, "artifacts")
	if err := os.MkdirAll(offArtDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(offArtDir, officialDelivery), officialArt, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(offArtDir, officialDelivery+".sig.json"), officialEnv, 0o600); err != nil {
		t.Fatal(err)
	}
	offCatalogPath := filepath.Join(offDir, "catalog-index.v2.json")
	if err := os.WriteFile(offCatalogPath, buildManagerTestCatalog(t, officialRegPriv, officialRegKeyID, 1, officialBundle.ID, officialBundle.Version, officialDelivery, officialHex, officialRevPub, officialRevPriv), 0o600); err != nil {
		t.Fatal(err)
	}
	officialPS, err := pluginserver.NewServer(pluginserver.ServerConfig{
		CatalogPath:  offCatalogPath,
		ArtifactsDir: offArtDir,
		TrustedKeys:  map[string]ed25519.PublicKey{officialRegKeyID: officialRegPub},
	})
	if err != nil {
		t.Fatalf("official pluginserver: %v", err)
	}
	defer func() { _ = officialPS.Close() }()
	officialSrv := httptest.NewServer(officialPS.Handler())
	defer officialSrv.Close()

	// Non-official community server:
	//   1) community-signed "community-comics"
	//   2) unsigned "community-zine"
	//   3) spoofed first-party author signature countersigned by non-official server (must never yield First-Party)
	commSigned := inventoryBundle("community-comics")
	commSigned.Version = "1.1.0"
	commSigned.SDKFloor = sdk.Version
	commSignedArt := inventoryArtifact(t, commSigned)
	commSignedSum := sha256.Sum256(commSignedArt)
	commSignedHex := hex.EncodeToString(commSignedSum[:])
	commSignedDelivery := "community-comics-1.1.0.json"
	commSignedEnv := buildCountersignedEnvelope(t, string(commSigned.ID), commSigned.Version, commSignedHex, commAuthKeyID, commAuthPriv, commRegKeyID, commRegPriv, checksVersion)

	commUnsigned := inventoryBundle("community-zine")
	commUnsigned.Version = "0.9.0"
	commUnsigned.SDKFloor = sdk.Version
	commUnsignedArt := inventoryArtifact(t, commUnsigned)
	commUnsignedSum := sha256.Sum256(commUnsignedArt)
	commUnsignedHex := hex.EncodeToString(commUnsignedSum[:])
	commUnsignedDelivery := "community-zine-0.9.0.json"

	spoofBundle := inventoryBundle("community-spoof")
	spoofBundle.Version = "1.0.0"
	spoofBundle.SDKFloor = sdk.Version
	spoofArt := inventoryArtifact(t, spoofBundle)
	spoofSum := sha256.Sum256(spoofArt)
	spoofHex := hex.EncodeToString(spoofSum[:])
	spoofDelivery := "community-spoof-1.0.0.json"
	spoofEnv := buildCountersignedEnvelope(t, string(spoofBundle.ID), spoofBundle.Version, spoofHex, officialAuthKeyID, officialAuthPriv, commRegKeyID, commRegPriv, checksVersion)

	commDir := t.TempDir()
	commArtDir := filepath.Join(commDir, "artifacts")
	if err := os.MkdirAll(commArtDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		commSignedDelivery:               commSignedArt,
		commSignedDelivery + ".sig.json": commSignedEnv,
		commUnsignedDelivery:             commUnsignedArt,
		spoofDelivery:                    spoofArt,
		spoofDelivery + ".sig.json":      spoofEnv,
	} {
		if err := os.WriteFile(filepath.Join(commArtDir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Build a multi-entry signed catalog for the community pluginserver.
	const commLicense = "LicenseRef-Test-Community"
	const commReviewerID = "Community reviewer"
	commPolicy, err := catalogindex.SignPolicy(catalogindex.Policy{
		PolicyID:              "COMM-POLICY",
		IssuedAt:              time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
		Licenses:              []catalogindex.PolicyLicense{{Expression: commLicense}},
		Reviewers:             []catalogindex.PolicyReviewer{{KeyID: "reviewer", Identity: commReviewerID, PublicKey: base64.RawURLEncoding.EncodeToString(commRevPub)}},
		AttestationMaxAgeDays: 365,
	}, commRegKeyID, commRegPriv)
	if err != nil {
		t.Fatal(err)
	}
	commPolicyDigest, err := catalogindex.PolicyDigest(commPolicy.Policy)
	if err != nil {
		t.Fatal(err)
	}
	makeCommEntry := func(b Bundle, ref, sumHex string) catalogindex.Entry {
		e := catalogindex.Entry{
			PluginID:       string(b.ID),
			Version:        b.Version,
			SDKFloor:       sdk.Version,
			SDKCeiling:     sdk.Version,
			ArtifactSHA256: sumHex,
			DeliveryRef:    ref,
			Legal: catalogindex.Legal{
				LicenseExpression: commLicense,
				Notices:           []catalogindex.Notice{{Path: "LICENSE", SHA256: strings.Repeat("b", 64)}},
				SourceRepository:  "https://example.invalid/community/" + string(b.ID),
				SourceCommit:      strings.Repeat("c", 40),
				SourceSHA256:      strings.Repeat("d", 64),
				ProvenanceSHA256:  strings.Repeat("e", 64),
				RightsAttestation: catalogindex.RightsAttestation{
					ReviewerKeyID:    "reviewer",
					ReviewerIdentity: commReviewerID,
					ReviewedAt:       time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC),
					Disposition:      catalogindex.DispositionApproved,
				},
			},
		}
		signedAtt, err := catalogindex.SignRightsAttestation(e, commPolicyDigest, commRevPriv)
		if err != nil {
			t.Fatal(err)
		}
		e.Legal.RightsAttestation = signedAtt
		return e
	}
	commSignedCatalog, err := catalogindex.SignIndex(catalogindex.Index{
		SchemaVersion: catalogindex.SchemaVersion,
		Sequence:      1,
		IssuedAt:      time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
		Entries: []catalogindex.Entry{
			makeCommEntry(commSigned, commSignedDelivery, commSignedHex),
			makeCommEntry(commUnsigned, commUnsignedDelivery, commUnsignedHex),
			makeCommEntry(spoofBundle, spoofDelivery, spoofHex),
		},
	}, commPolicy, commRegKeyID, commRegPriv)
	if err != nil {
		t.Fatal(err)
	}
	commCatalogBytes, err := json.Marshal(commSignedCatalog)
	if err != nil {
		t.Fatal(err)
	}
	commCatalogPath := filepath.Join(commDir, "catalog-index.v2.json")
	if err := os.WriteFile(commCatalogPath, commCatalogBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	commPS, err := pluginserver.NewServer(pluginserver.ServerConfig{
		CatalogPath:     commCatalogPath,
		ArtifactsDir:    commArtDir,
		TrustedKeys:     map[string]ed25519.PublicKey{commRegKeyID: commRegPub},
		AllowThirdParty: true,
	})
	if err != nil {
		t.Fatalf("community pluginserver: %v", err)
	}
	defer func() { _ = commPS.Close() }()
	commSrv := httptest.NewServer(commPS.Handler())
	defer commSrv.Close()

	dataDir := t.TempDir()
	invDir := filepath.Join(dataDir, "plugins", "inventory")
	builtin := inventoryBundle("filmtv")
	inv, err := OpenInventory(invDir, []Bundle{builtin})
	if err != nil {
		t.Fatal(err)
	}

	roots := PluginTrustRoots{
		Authors: map[string]ed25519.PublicKey{officialAuthKeyID: officialAuthPub},
		Registries: map[string]RegistryTrustRoot{
			officialRegKeyID: {
				PublicKey:      officialRegPub,
				ChecksVersions: map[string]struct{}{checksVersion: {}},
			},
		},
		ChecksVersions:         map[string]struct{}{checksVersion: {}},
		FirstPartyAuthorKeyIDs: map[string]struct{}{officialAuthKeyID: {}},
	}
	mgr := NewAddonManager(dataDir, inv, roots)
	mgr.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "registry.beamfall.com" {
				clone := req.Clone(req.Context())
				clone.URL.Scheme = "http"
				clone.URL.Host = strings.TrimPrefix(officialSrv.URL, "http://")
				// The test pluginserver exposes only the generic schema 2 path.
				if req.URL.String() == CatalogURL {
					clone.URL.Path = "/catalog-index.v2.json"
				}
				return http.DefaultTransport.RoundTrip(clone)
			}
			return http.DefaultTransport.RoundTrip(req)
		}),
	})

	// Discover community server keys via /keys.json.
	discoveredKeys, err := mgr.FetchRegistryKeys(ctx, commSrv.URL)
	if err != nil {
		t.Fatalf("FetchRegistryKeys: %v", err)
	}
	if discoveredKeys[commRegKeyID] != base64.RawURLEncoding.EncodeToString(commRegPub) {
		t.Fatalf("discovered keys = %#v, want %s", discoveredKeys, commRegKeyID)
	}

	officialSrc := RegistrySource{
		ID:            "official",
		Name:          "Official",
		BaseURL:       DefaultOfficialRegistryBaseURL,
		PublicKeys:    map[string]string{officialRegKeyID: base64.RawURLEncoding.EncodeToString(officialRegPub)},
		ChecksVersion: checksVersion,
		Enabled:       true,
	}
	communitySrc := RegistrySource{
		ID:              "community",
		Name:            "Community Server",
		BaseURL:         commSrv.URL,
		PublicKeys:      discoveredKeys,
		AuthorKeys:      map[string]string{commAuthKeyID: base64.RawURLEncoding.EncodeToString(commAuthPub)},
		ChecksVersion:   checksVersion,
		AllowThirdParty: true,
		Enabled:         true,
	}
	if !mgr.IsOfficialRegistry(officialSrc) {
		t.Fatal("expected IsOfficialRegistry(officialSrc) == true")
	}
	if mgr.IsOfficialRegistry(communitySrc) {
		t.Fatal("expected IsOfficialRegistry(communitySrc) == false")
	}
	// Arbitrary third-party URL with empty PublicKeys cannot spoof Official: true.
	if mgr.IsOfficialRegistry(RegistrySource{
		ID:      "third-party-empty-keys",
		Name:    "Spoof",
		BaseURL: commSrv.URL,
		Enabled: true,
	}) {
		t.Fatal("expected arbitrary URL with empty PublicKeys to fail IsOfficialRegistry")
	}

	// Anti-spoofing: colliding official registry key ID or first-party author key ID must fail closed.
	badKeyEncoded := base64.RawURLEncoding.EncodeToString(commRegPub)
	if _, _, err := mgr.rootsForRegistry(RegistrySource{
		ID:         "bad-reg",
		BaseURL:    commSrv.URL,
		PublicKeys: map[string]string{officialRegKeyID: badKeyEncoded},
		Enabled:    true,
	}); err == nil {
		t.Fatal("expected conflicting PublicKeys over bundled official registry key to fail")
	}
	if _, _, err := mgr.rootsForRegistry(RegistrySource{
		ID:         "bad-author",
		BaseURL:    commSrv.URL,
		AuthorKeys: map[string]string{officialAuthKeyID: badKeyEncoded},
		Enabled:    true,
	}); err == nil {
		t.Fatal("expected conflicting AuthorKeys over FirstPartyAuthorKeyIDs to fail")
	}

	if _, err := mgr.SaveConfig(RegistryConfig{
		SchemaVersion: 1,
		Registries:    []RegistrySource{officialSrc, communitySrc},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	entries, _, err := mgr.Catalog(ctx, "", true)
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	officialFlags := map[string]bool{}
	for _, item := range entries {
		officialFlags[item.RegistryID+":"+item.Entry.PluginID] = item.Official
	}
	if !officialFlags["official:music"] {
		t.Fatalf("expected official:music Official == true, got %#v", officialFlags)
	}
	if officialFlags["community:community-comics"] || officialFlags["community:community-zine"] {
		t.Fatalf("expected community entries Official == false, got %#v", officialFlags)
	}

	// 1. Official signed plugin installs as First-Party / Trusted.
	offEntry, err := mgr.InstallFromCatalog(ctx, "official", "music", "")
	if err != nil {
		t.Fatalf("install official: %v", err)
	}
	if offEntry.Provenance != ProvenanceFirstParty || offEntry.Trust.State != PluginTrusted {
		t.Fatalf("official entry standing = (%q, %q), want (First-Party, Trusted)", offEntry.Provenance, offEntry.Trust.State)
	}

	// 2. Community signed plugin installs cleanly as Third-Party / Trusted.
	commEntry, err := mgr.InstallFromCatalog(ctx, "community", "community-comics", "")
	if err != nil {
		t.Fatalf("install community-comics: %v", err)
	}
	if commEntry.Provenance != ProvenanceThirdParty || commEntry.Trust.State != PluginTrusted {
		t.Fatalf("community signed standing = (%q, %q), want (Third-Party, Trusted)", commEntry.Provenance, commEntry.Trust.State)
	}

	// 3. Unsigned non-official plugin requires confirmation (or AllowUnsigned), never succeeds unconfirmed.
	if _, err := mgr.InstallFromCatalog(ctx, "community", "community-zine", ""); !errors.Is(err, ErrInventoryConfirmation) {
		t.Fatalf("unconfirmed unsigned install = %v, want ErrInventoryConfirmation", err)
	}
	unsEntry, err := mgr.InstallFromCatalogWithOptions(ctx, CatalogInstallOptions{
		RegistryID: "community",
		PluginID:   "community-zine",
		Confirm:    true,
	})
	if err != nil {
		t.Fatalf("confirmed unsigned install: %v", err)
	}
	if unsEntry.Provenance != ProvenanceSideloaded || unsEntry.Trust.State != PluginUnsigned {
		t.Fatalf("unsigned standing = (%q, %q), want (Sideloaded, Unsigned)", unsEntry.Provenance, unsEntry.Trust.State)
	}

	// AllowUnsigned on the registry source also admits unsigned entries without per-call Confirm.
	communityAllowUnsigned := communitySrc
	communityAllowUnsigned.AllowUnsigned = true
	if _, err := mgr.SaveConfig(RegistryConfig{
		SchemaVersion: 1,
		Registries:    []RegistrySource{officialSrc, communityAllowUnsigned},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.InstallFromCatalog(ctx, "community", "community-zine", ""); err != nil {
		t.Fatalf("AllowUnsigned registry install: %v", err)
	}

	// 4. First-party author signature countersigned by a non-official server never grants First-Party provenance.
	spoofEntry, err := mgr.InstallFromCatalogWithOptions(ctx, CatalogInstallOptions{
		RegistryID: "community",
		PluginID:   "community-spoof",
		Confirm:    true,
	})
	if err != nil {
		t.Fatalf("spoof install: %v", err)
	}
	if spoofEntry.Provenance == ProvenanceFirstParty {
		t.Fatalf("non-official server granted First-Party provenance on spoofed artifact: %#v", spoofEntry)
	}

	// 5. Tampered .sig.json fails closed even with Confirm: true and AllowUnsigned: true.
	tamperedSigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog-index.v2.json":
			_, _ = w.Write(commCatalogBytes)
		case "/artifacts/" + commUnsignedDelivery:
			_, _ = w.Write(commUnsignedArt)
		case "/artifacts/" + commUnsignedDelivery + ".sig.json":
			_, _ = w.Write([]byte(`{"corrupt":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer tamperedSigSrv.Close()
	tamperedSrc := communityAllowUnsigned
	tamperedSrc.ID = "community-tampered-sig"
	tamperedSrc.BaseURL = tamperedSigSrv.URL
	if _, err := mgr.SaveConfig(RegistryConfig{
		SchemaVersion: 1,
		Registries:    []RegistrySource{tamperedSrc},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.InstallFromCatalogWithOptions(ctx, CatalogInstallOptions{
		RegistryID: "community-tampered-sig",
		PluginID:   "community-zine",
		Confirm:    true,
	}); !errors.Is(err, ErrArtifactRejected) {
		t.Fatalf("tampered .sig.json with Confirm+AllowUnsigned = %v, want ErrArtifactRejected", err)
	}

	// Apply inventory and verify Registry.IsOfficialSigned distinguishes official vs non-official addons.
	restartedInv, err := OpenInventory(invDir, []Bundle{builtin})
	if err != nil {
		t.Fatal(err)
	}
	appliedBundles, applied, err := restartedInv.Apply()
	if err != nil || !applied {
		t.Fatalf("Apply = (%v, %v, %v)", bundleIDs(appliedBundles), applied, err)
	}
	listed, err := NewAddonManager(dataDir, restartedInv, roots).ListInstalled()
	if err != nil {
		t.Fatal(err)
	}
	standings := make(map[ID]PluginStanding, len(listed))
	for _, item := range listed {
		if !item.Executable {
			standings[ID(item.PluginID)] = PluginStanding{
				Provenance: item.Provenance,
				TrustState: item.TrustState,
			}
		}
	}
	reg, err := NewInventoryRegistry(appliedBundles, map[ID]bool{builtin.ID: true}, standings)
	if err != nil {
		t.Fatalf("NewInventoryRegistry: %v", err)
	}
	if !reg.IsOfficialSigned(builtin.ID) {
		t.Fatal("builtin plugin must be IsOfficialSigned == true")
	}
	if !reg.IsOfficialSigned(officialBundle.ID) {
		t.Fatal("signed official dynamic plugin must be IsOfficialSigned == true")
	}
	for _, id := range []ID{commSigned.ID, commUnsigned.ID, spoofBundle.ID} {
		if reg.IsOfficialSigned(id) {
			t.Fatalf("non-official plugin %s must have IsOfficialSigned == false", id)
		}
	}
	// Builtin (ADR-0246 Bundled) is the compiled-in load path only: a signed
	// official install is Trusted, never Bundled.
	if !reg.Builtin(builtin.ID) {
		t.Fatal("compiled-in plugin must be Builtin")
	}
	for _, id := range []ID{officialBundle.ID, commSigned.ID, commUnsigned.ID, spoofBundle.ID} {
		if reg.Builtin(id) {
			t.Fatalf("installed plugin %s must not be Builtin", id)
		}
	}
}

type staticHostIPResolver map[string][]net.IPAddr

func (r staticHostIPResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	return r[host], nil
}

func TestAddonManagerCustomPublicKeysPreservedWithoutChecksVersion(t *testing.T) {
	ctx := context.Background()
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

	bundle := inventoryBundle("custom-pinned")
	bundle.SDKFloor = sdk.Version
	art := inventoryArtifact(t, bundle)
	sum := sha256.Sum256(art)
	hexSum := hex.EncodeToString(sum[:])

	// Sign with custom registry key and custom author key under checks_version "1".
	envBytes := buildCountersignedEnvelope(t, string(bundle.ID), bundle.Version, hexSum, "custom-auth", authPriv, "custom-reg", regPriv, "1")
	tamperedEnv := append([]byte(nil), envBytes...)
	var envMap map[string]any
	_ = json.Unmarshal(tamperedEnv, &envMap)
	envMap["registry_countersignature"] = base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	badRegEnv, _ := json.Marshal(envMap)

	catBytes := buildManagerTestCatalog(t, regPriv, "custom-reg", 1, bundle.ID, bundle.Version, "custom.json", hexSum, revPub, revPriv)

	var serveTampered atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog-index.v2.json":
			_, _ = w.Write(catBytes)
		case "/artifacts/custom.json":
			_, _ = w.Write(art)
		case "/artifacts/custom.json.sig.json":
			if serveTampered.Load() {
				_, _ = w.Write(badRegEnv)
			} else {
				_, _ = w.Write(envBytes)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	inv, err := OpenInventory(filepath.Join(dataDir, "inv"), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Empty bundled trust roots (0 ChecksVersions) simulates dev/operator-only setup.
	mgr := NewAddonManager(dataDir, inv, PluginTrustRoots{})
	src := RegistrySource{
		ID:              "custom-ops",
		Name:            "Custom",
		BaseURL:         srv.URL,
		PublicKeys:      map[string]string{"custom-reg": base64.RawURLEncoding.EncodeToString(regPub)},
		AuthorKeys:      map[string]string{"custom-auth": base64.RawURLEncoding.EncodeToString(authPub)},
		AllowThirdParty: true,
		AllowUnsigned:   false,
		Enabled:         true,
	}

	_, artifactRoots, err := mgr.rootsForRegistry(src)
	if err != nil {
		t.Fatalf("rootsForRegistry: %v", err)
	}
	pinned, ok := artifactRoots.Registries["custom-reg"]
	if !ok || !pinned.PublicKey.Equal(regPub) {
		t.Fatalf("artifactRoots.Registries missing custom operator PublicKey: %#v", artifactRoots.Registries)
	}

	if _, err := mgr.SaveConfig(RegistryConfig{SchemaVersion: 1, Registries: []RegistrySource{src}}); err != nil {
		t.Fatal(err)
	}

	// Unpinned checksVersion yields PluginUnrecognized: must reject without confirmation.
	if _, err := mgr.InstallFromCatalog(ctx, "custom-ops", string(bundle.ID), ""); !errors.Is(err, ErrInventoryConfirmation) {
		t.Fatalf("unconfirmed PluginUnrecognized install = %v, want ErrInventoryConfirmation", err)
	}

	// Forged registry signature must be detected against pinned custom-reg and fail with ErrArtifactRejected even if confirmed.
	serveTampered.Store(true)
	if _, err := mgr.InstallFromCatalogWithOptions(ctx, CatalogInstallOptions{
		RegistryID: "custom-ops",
		PluginID:   string(bundle.ID),
		Confirm:    true,
	}); !errors.Is(err, ErrArtifactRejected) {
		t.Fatalf("tampered registry signature with custom PublicKeys = %v, want ErrArtifactRejected", err)
	}

	// With valid signature and explicit confirmation, operator-pinned custom install succeeds.
	serveTampered.Store(false)
	entry, err := mgr.InstallFromCatalogWithOptions(ctx, CatalogInstallOptions{
		RegistryID: "custom-ops",
		PluginID:   string(bundle.ID),
		Confirm:    true,
	})
	if err != nil {
		t.Fatalf("confirmed custom install: %v", err)
	}
	if entry.Trust.State != PluginUnrecognized || entry.Provenance != ProvenanceSideloaded {
		t.Fatalf("entry standing = (%q, %q), want (Unrecognized, Sideloaded)", entry.Trust.State, entry.Provenance)
	}
}

func TestAddonManagerDefaultSSRFHygiene(t *testing.T) {
	ctx := context.Background()
	inv, err := OpenInventory(filepath.Join(t.TempDir(), "inv"), nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewAddonManager(t.TempDir(), inv, PluginTrustRoots{})

	// Non-HTTP/HTTPS schemes must fail closed.
	if _, _, err := mgr.downloadBounded(ctx, "file:///etc/passwd", 1024); err == nil {
		t.Fatal("expected file:// scheme to be rejected")
	}
	if _, _, err := mgr.downloadBounded(ctx, "gopher://127.0.0.1:70/1", 1024); err == nil {
		t.Fatal("expected gopher:// scheme to be rejected")
	}

	dialFn := safeRegistryDialContext(&net.Dialer{Timeout: time.Second}, staticHostIPResolver{
		"metadata.internal": {{IP: net.ParseIP("169.254.169.254")}},
		"linklocal6.test":   {{IP: net.ParseIP("fe80::1")}},
		"ec2v6.test":        {{IP: net.ParseIP("fd00:ec2::254")}},
	})
	for _, blocked := range []string{
		"169.254.169.254:80",
		"[::ffff:169.254.169.254]:80",
		"[fe80::1]:80",
		"[fd00:ec2::254]:80",
		"0.0.0.0:80",
		"metadata.internal:80",
		"linklocal6.test:80",
		"ec2v6.test:80",
	} {
		if conn, err := dialFn(ctx, "tcp", blocked); err == nil {
			_ = conn.Close()
			t.Fatalf("expected SSRF dialer to block %s", blocked)
		}
	}

	// Redirect responses must never be followed and httptest loopback remains reachable.
	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirectSrv.Close()
	if _, status, err := mgr.downloadBounded(ctx, redirectSrv.URL+"/keys.json", 1024); err != nil || status != http.StatusFound {
		t.Fatalf("redirect response = (%d, %v), want (302, nil) without following redirect", status, err)
	}
}

func TestOfficialPackageUpdate(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	src := PluginTrustRoots{Registries: map[string]RegistryTrustRoot{"registry": {PublicKey: pub}}}
	active := InstalledAddonInfo{Version: "0.1.9", Origin: BundleOriginRegistry, TrustState: PluginTrusted, Provenance: ProvenanceFirstParty, registryKeyID: "registry"}
	next := catalogindex.Entry{Version: "0.1.10", SDKFloor: sdk.Version, SDKCeiling: sdk.Version}
	if !active.canUpdate(src, next) {
		t.Fatal("expected compatible newer version")
	}
	// A saved single-key configuration does not remove another bundled root.
	other, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	roots := cloneTrustRoots(src)
	roots.Registries["other"] = RegistryTrustRoot{PublicKey: other}
	manager := NewAddonManager(t.TempDir(), nil, roots)
	effective, _, err := manager.rootsForRegistry(RegistrySource{BaseURL: DefaultOfficialRegistryBaseURL, PublicKeys: map[string]string{"registry": base64.RawURLEncoding.EncodeToString(pub)}})
	if err != nil || len(effective.Registries) != 2 {
		t.Fatalf("expected both registry keys, got %d: %v", len(effective.Registries), err)
	}
	if active.canUpdate(effective, next) {
		t.Fatal("ambiguous registry signer")
	}
	for _, version := range []string{"0.1.9", "0.1.9+build", "0.1.9-rc.1", "0.1.8", "invalid"} {
		candidate := next
		candidate.Version = version
		if active.canUpdate(src, candidate) {
			t.Errorf("unexpected update to %q", version)
		}
	}
	incompatible := next
	incompatible.SDKFloor, incompatible.SDKCeiling = "99.0.0", "99.0.0"
	if active.canUpdate(src, incompatible) {
		t.Fatal("incompatible SDK")
	}
	for name, change := range map[string]func(*InstalledAddonInfo){
		"staged":       func(i *InstalledAddonInfo) { i.Staged = true },
		"executable":   func(i *InstalledAddonInfo) { i.Executable = true },
		"other signer": func(i *InstalledAddonInfo) { i.registryKeyID = "other" },
		"untrusted":    func(i *InstalledAddonInfo) { i.TrustState = PluginRevoked },
		"community":    func(i *InstalledAddonInfo) { i.Provenance = ProvenanceThirdParty },
		"unknown":      func(i *InstalledAddonInfo) { i.Version = "invalid" },
	} {
		item := active
		change(&item)
		if item.canUpdate(src, next) {
			t.Errorf("offered update for %s", name)
		}
	}
}

func TestStoreRefreshDeadlineAndRetry(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	reviewer, signingKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signed := buildManagerTestCatalog(t, priv, "registry", 1, "music", "1.0.0", "music.json", strings.Repeat("a", 64), reviewer, signingKey)
	inv, err := OpenInventory(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	author, authorKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	roots := PluginTrustRoots{
		Registries:             map[string]RegistryTrustRoot{"registry": {PublicKey: pub, ChecksVersions: map[string]struct{}{"checks-v1": {}}}},
		Authors:                map[string]ed25519.PublicKey{"author": author},
		FirstPartyAuthorKeyIDs: map[string]struct{}{"author": {}},
		ChecksVersions:         map[string]struct{}{"checks-v1": {}},
	}
	old := inventoryBundle("music")
	old.Version = "0.9.0"
	raw := inventoryArtifact(t, old)
	digest := artifactDigest(raw)
	if _, err := inv.Stage(StageBundleRequest{
		Artifact: raw, Origin: BundleOriginRegistry, Roots: roots,
		Envelope: buildCountersignedEnvelope(t, "music", old.Version, digest, "author", authorKey, "registry", priv, "checks-v1"),
		Catalog:  &catalogindex.Entry{PluginID: "music", Version: old.Version, SDKFloor: old.SDKFloor, SDKCeiling: old.SDKCeiling, ArtifactSHA256: digest, DeliveryRef: "music.json"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, applied, err := inv.Apply(); err != nil || !applied {
		t.Fatalf("apply original package: applied=%v, err=%v", applied, err)
	}
	mgr := NewAddonManager(t.TempDir(), inv, roots)
	cfg := RegistryConfig{SchemaVersion: 1}
	for _, id := range []string{"one", "two", "three"} {
		cfg.Registries = append(cfg.Registries, RegistrySource{ID: id, Name: id, BaseURL: "https://" + id + ".example.com", Enabled: true, PublicKeys: map[string]string{"registry": base64.RawURLEncoding.EncodeToString(pub)}})
	}
	cfg.Registries[0].BaseURL = DefaultOfficialRegistryBaseURL
	if _, err := mgr.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		stalled := false
		calls := 0
		mgr.SetHTTPClient(&http.Client{Timeout: 30 * time.Second, Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			if stalled {
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(signed)))}, nil
		})})
		fresh := func() {
			t.Helper()
			before := calls
			entries, stale, err := mgr.Catalog(t.Context(), "", true)
			if err != nil || stale || len(entries) != 3 || calls-before != 3 {
				t.Fatalf("refresh got %d entries, stale=%v, err=%v, requests=%d", len(entries), stale, err, calls-before)
			}
			if !entries[0].Official || !entries[0].UpdateAvailable || entries[0].InstalledVersion != old.Version {
				t.Fatal("expected an official update from the installed version")
			}
		}
		// An empty Store has no stale fallback. Retry with the same saved trust keys.
		stalled = true
		entries, _, err := mgr.Catalog(t.Context(), "one", true)
		if !errors.Is(err, ErrCatalogUnavailable) || len(entries) != 0 || calls != 1 {
			t.Fatalf("first refresh got %d entries, err=%v, requests=%d", len(entries), err, calls)
		}
		saved, err := mgr.Config()
		if err != nil || len(saved.Registries) != 3 || saved.Registries[0].PublicKeys["registry"] != base64.RawURLEncoding.EncodeToString(pub) {
			t.Fatalf("registry trust changed on timeout: %v", err)
		}
		stalled = false
		fresh()
		stalled = true
		for _, tc := range []struct {
			id              string
			caller, want    time.Duration
			count, requests int
		}{
			{"one", 30 * time.Second, 10 * time.Second, 1, 1},
			{"", 30 * time.Second, 20 * time.Second, 3, 2},
			{"one", time.Second, time.Second, 1, 1},
		} {
			ctx, cancel := context.WithTimeout(t.Context(), tc.caller)
			start, before := time.Now(), calls
			entries, stale, err := mgr.Catalog(ctx, tc.id, true)
			cancel()
			if elapsed := time.Since(start); elapsed != tc.want || calls-before != tc.requests {
				t.Errorf("registry %q waited %v, want %v, requests=%d", tc.id, elapsed, tc.want, calls-before)
			}
			if !errors.Is(err, ErrCatalogUnavailable) || !stale || len(entries) != tc.count {
				t.Fatalf("fallback got %d entries, stale=%v, err=%v", len(entries), stale, err)
			}
			for _, e := range entries {
				if e.InstalledVersion != old.Version || !e.Stale || e.UpdateAvailable || e.Entry.Version != "1.0.0" {
					t.Fatal("expected stale cached version without update")
				}
			}
		}
		stalled = false
		fresh()
	})
}

// Simulate a shared deadline whose timer callback has not yet run.
type elapsedCatalogDeadline struct {
	context.Context
	at time.Time
}

func (c elapsedCatalogDeadline) Deadline() (time.Time, bool) { return c.at, true }

func TestStoreRefreshElapsedDeadlineBeforeCancellation(t *testing.T) {
	ctx := elapsedCatalogDeadline{Context: t.Context(), at: time.Now().Add(-time.Millisecond)}
	if ctx.Err() != nil || time.Until(ctx.at) >= 0 {
		t.Fatal("expected elapsed deadline with pending cancellation")
	}
	calls := 0
	consumer := &CatalogConsumer{client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("unexpected request")
	})}}
	_, err := consumer.fetch(ctx)
	if calls != 0 || !errors.Is(err, ErrCatalogUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("requests after deadline = %d, err = %v", calls, err)
	}
}
