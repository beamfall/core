package wasmrt

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginserver"
	"github.com/beamfall/core/internal/pluginsurface"
	sdk "github.com/beamfall/plugin-sdk"
	"github.com/beamfall/plugin-sdk/catalogindex"
	"github.com/tetratelabs/wazero"
)

var (
	compiledSampleOnce sync.Once
	compiledSampleWASM []byte
	compiledSampleErr  error
)

func compileSamplePluginWASM(t *testing.T) []byte {
	t.Helper()
	compiledSampleOnce.Do(func() {
		dir, err := os.MkdirTemp("", "wasmrt-sample-*")
		if err != nil {
			compiledSampleErr = err
			return
		}
		defer os.RemoveAll(dir)
		outPath := filepath.Join(dir, "plugin.wasm")
		srcPath := filepath.Join("testdata", "sampleplugin", "main.go")
		cmd := exec.Command("go", "build", "-o", outPath, srcPath) // #nosec G204 -- test compiles wasm fixture
		cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			compiledSampleErr = errors.New("compile wasip1/wasm guest: " + err.Error() + "\n" + string(out))
			return
		}
		compiledSampleWASM, compiledSampleErr = os.ReadFile(outPath) // #nosec G304 -- test TempDir output
	})
	if compiledSampleErr != nil {
		t.Fatal(compiledSampleErr)
	}
	return compiledSampleWASM
}

func testWASMBundle(id string) plugin.Bundle {
	return plugin.Bundle{
		ID:           sdk.ID(id),
		DisplayName:  plugin.L("Sample WASM Addon"),
		MediaLabel:   plugin.L("Entry"),
		MediaClasses: []string{"video"},
		Version:      "1.0.0",
		SDKFloor:     sdk.Version,
		SDKCeiling:   sdk.Version,
		Layouts: []sdk.LayoutSpec{
			{ID: "home", Role: "browse"},
		},
	}
}

func signTestEnvelope(
	t *testing.T,
	pluginID, version, digestHex string,
	authorKeyID string, authorPriv ed25519.PrivateKey,
	regKeyID string, regPriv ed25519.PrivateKey,
	checksVersion string,
) []byte {
	t.Helper()
	issuedAt := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	manifestObj := map[string]any{
		"artifact_sha256": digestHex,
		"author_key_id":   authorKeyID,
		"issued_at":       issuedAt,
		"plugin_id":       pluginID,
		"version":         version,
	}
	canonM, err := json.Marshal(manifestObj)
	if err != nil {
		t.Fatal(err)
	}
	var genericManifest any
	if err := json.Unmarshal(canonM, &genericManifest); err != nil {
		t.Fatal(err)
	}
	authSig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(authorPriv, canonM))
	canonRegPayload, err := json.Marshal(map[string]any{
		"author_signature": authSig,
		"manifest":         genericManifest,
	})
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]any{
		"author_signed": map[string]any{
			"manifest":         genericManifest,
			"author_signature": authSig,
		},
		"checks_version":            checksVersion,
		"registry_key_id":           regKeyID,
		"registry_countersignature": base64.RawURLEncoding.EncodeToString(ed25519.Sign(regPriv, canonRegPayload)),
	}
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func signTestCatalog(
	t *testing.T,
	regPriv ed25519.PrivateKey,
	regKeyID string,
	pluginID sdk.ID,
	version, deliveryRef, artifactHex string,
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
		Sequence:      1,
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

func signTestRevocations(t *testing.T, priv ed25519.PrivateKey, keyID string) []byte {
	t.Helper()
	list := pluginserver.RevocationList{
		Version:       1,
		IssuedAt:      time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
		RevokedKeyIDs: nil,
	}
	raw, err := json.Marshal(struct {
		List          pluginserver.RevocationList `json:"list"`
		RegistryKeyID string                      `json:"registry_key_id"`
	}{List: list, RegistryKeyID: keyID})
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		t.Fatal(err)
	}
	canon, err := json.Marshal(generic)
	if err != nil {
		t.Fatal(err)
	}
	doc := pluginserver.SignedRevocationList{
		List:          list,
		RegistryKeyID: keyID,
		Signature:     base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, canon)),
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWASMRuntimeE2EPipelineAndLiveConfig(t *testing.T) {
	ctx := context.Background()
	wasmBytes := compileSamplePluginWASM(t)
	bundle := testWASMBundle("music")
	bfpBytes, err := plugin.BuildBFP(bundle, wasmBytes, []string{"parser", "scorer", "action", "webhook"})
	if err != nil {
		t.Fatalf("BuildBFP: %v", err)
	}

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
		deliveryRef   = "music-1.0.0.bfp"
	)

	sum := sha256.Sum256(bfpBytes)
	hexSum := hex.EncodeToString(sum[:])
	envBytes := signTestEnvelope(t, string(bundle.ID), bundle.Version, hexSum, authorKeyID, authPriv, regKeyID, regPriv, checksVersion)

	serverDir := t.TempDir()
	artDir := filepath.Join(serverDir, "artifacts")
	if err := os.MkdirAll(artDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artDir, deliveryRef), bfpBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artDir, deliveryRef+".sig.json"), envBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	catPath := filepath.Join(serverDir, "catalog-index.v2.json")
	if err := os.WriteFile(catPath, signTestCatalog(t, regPriv, regKeyID, bundle.ID, bundle.Version, deliveryRef, hexSum, revPub, revPriv), 0o600); err != nil {
		t.Fatal(err)
	}
	revPath := filepath.Join(serverDir, "revocations.json")
	if err := os.WriteFile(revPath, signTestRevocations(t, regPriv, regKeyID), 0o600); err != nil {
		t.Fatal(err)
	}

	ps, err := pluginserver.NewServer(pluginserver.ServerConfig{
		CatalogPath:     catPath,
		RevocationsPath: revPath,
		ArtifactsDir:    artDir,
		TrustedKeys:     map[string]ed25519.PublicKey{regKeyID: regPub},
	})
	if err != nil {
		t.Fatalf("pluginserver.NewServer: %v", err)
	}
	defer func() { _ = ps.Close() }()

	srv := httptest.NewServer(ps.Handler())
	defer srv.Close()

	dataDir := t.TempDir()
	invDir := filepath.Join(dataDir, "plugins", "inventory")
	inv, err := plugin.OpenInventory(invDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	roots := plugin.PluginTrustRoots{
		Authors:        map[string]ed25519.PublicKey{authorKeyID: authPub},
		ChecksVersions: map[string]struct{}{checksVersion: {}},
	}
	mgr := plugin.NewAddonManager(dataDir, inv, roots)
	if _, err := mgr.SaveConfig(plugin.RegistryConfig{
		SchemaVersion: 1,
		Registries: []plugin.RegistrySource{{
			ID:              "local",
			Name:            "Local",
			BaseURL:         srv.URL,
			PublicKeys:      map[string]string{regKeyID: base64.RawURLEncoding.EncodeToString(regPub)},
			ChecksVersion:   checksVersion,
			AllowThirdParty: true,
			Enabled:         true,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mgr.Catalog(ctx, "local", true); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.InstallFromCatalog(ctx, "local", string(bundle.ID), bundle.Version); err != nil {
		t.Fatal(err)
	}

	restartedInv, err := plugin.OpenInventory(invDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, applied, err := restartedInv.Apply(); err != nil || !applied {
		t.Fatalf("Apply() = (applied=%v, err=%v)", applied, err)
	}
	listed, err := plugin.NewAddonManager(dataDir, restartedInv, roots).ListInstalled()
	if err != nil || len(listed) != 1 || !listed[0].HasWASM {
		t.Fatalf("ListInstalled() = (%#v, %v), want 1 HasWASM=true entry", listed, err)
	}
	modules, err := restartedInv.ActiveWASMModules()
	if err != nil || len(modules) != 1 {
		t.Fatalf("ActiveWASMModules() = (%d, %v), want 1", len(modules), err)
	}

	var cfgMu sync.RWMutex
	cfgMode := "strict"
	host, err := NewHost(ctx, HostOptions{
		ConfigLookup: func(context.Context, sdk.ID, string) (map[string]string, error) {
			cfgMu.RLock()
			defer cfgMu.RUnlock()
			return map[string]string{"mode": cfgMode}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close(ctx) }()

	if err := host.LoadModule(ctx, modules[0].Bundle.ID, modules[0].Manifest, modules[0].WasmBytes); err != nil {
		t.Fatalf("LoadModule: %v", err)
	}

	parsed, ok, err := host.ParseFilename(ctx, bundle.ID, "lib-1", "/media/Example Work (2024).mkv", sdk.ParseProbe{})
	if err != nil || !ok {
		t.Fatalf("ParseFilename = (%+v, ok=%v, err=%v)", parsed, ok, err)
	}
	if parsed.Title != "Example Work" || parsed.Year != 2024 || parsed.Hints["cfg_mode"] != "strict" {
		t.Fatalf("unexpected ParseFilename result: %+v", parsed)
	}

	// Verify live config propagation without reloading the WASM module.
	cfgMu.Lock()
	cfgMode = "fast"
	cfgMu.Unlock()
	parsed2, ok, err := host.ParseFilename(ctx, bundle.ID, "lib-1", "/media/Example Work (2024).mkv", sdk.ParseProbe{})
	if err != nil || !ok || parsed2.Hints["cfg_mode"] != "fast" {
		t.Fatalf("live config change not reflected: (%+v, ok=%v, err=%v)", parsed2, ok, err)
	}

	score, err := host.ScoreCandidate(ctx, bundle.ID, "lib-1", sdk.Candidate{Title: "Example Work", Year: 2024}, parsed)
	if err != nil || score != 1.0 {
		t.Fatalf("ScoreCandidate = (%v, %v), want 1.0", score, err)
	}

	actionResp, err := host.RunAction(ctx, bundle.ID, "echo", map[string]string{"target": "item-7"})
	if err != nil || actionResp.Outputs["echo"] != "item-7" {
		t.Fatalf("RunAction = (%+v, %v)", actionResp, err)
	}

	hookResp, err := host.FormatWebhook(ctx, bundle.ID, FormatWebhookRequest{Event: "item.added", Title: "Example Work"})
	if err != nil || !strings.Contains(hookResp.Body, "item.added") || hookResp.Headers["X-Sample-Addon"] != "v1" {
		t.Fatalf("FormatWebhook = (%+v, %v)", hookResp, err)
	}
}

func TestWASMSandboxSecurityAndLimits(t *testing.T) {
	ctx := context.Background()
	wasmBytes := compileSamplePluginWASM(t)
	bundle := testWASMBundle("wasm-sec")

	// Load with ONLY action capability (parser capability deliberately omitted).
	bfpBytes, err := plugin.BuildBFP(bundle, wasmBytes, []string{"action"})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := plugin.ParseBFP(bfpBytes)
	if err != nil {
		t.Fatal(err)
	}

	host, err := NewHost(ctx, HostOptions{
		Timeout:        10 * time.Second,
		MaxOutputBytes: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close(ctx) }()

	if err := host.LoadModule(ctx, bundle.ID, pkg.Manifest, pkg.WasmBytes); err != nil {
		t.Fatal(err)
	}

	// Undeclared capability rejected before instantiation.
	if _, _, err := host.ParseFilename(ctx, bundle.ID, "", "file (2025).mkv", sdk.ParseProbe{}); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected ErrCapabilityDenied for parser op, got %v", err)
	}

	// No filesystem access: reading /etc/passwd inside guest must fail.
	if _, err := host.RunAction(ctx, bundle.ID, "read-fs", nil); err == nil {
		t.Fatal("expected read-fs inside sandbox to fail")
	}

	// Zero host environment variables leaked.
	envResp, err := host.RunAction(ctx, bundle.ID, "read-env", nil)
	if err != nil {
		t.Fatalf("read-env failed: %v", err)
	}
	if count, ok := envResp.Outputs["envCount"].(float64); !ok || count != 0 {
		t.Fatalf("expected 0 env vars in sandbox, got %#v", envResp.Outputs)
	}

	// Oversized stdout rejected without unbounded allocation.
	if _, err := host.RunAction(ctx, bundle.ID, "oversize-output", nil); !errors.Is(err, ErrOutputLimitExceeded) {
		t.Fatalf("expected ErrOutputLimitExceeded on oversize stdout, got %v", err)
	}

	// Infinite spin terminated promptly by execution timeout.
	spinCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	if _, err := host.RunAction(spinCtx, bundle.ID, "spin-timeout", nil); !errors.Is(err, ErrExecutionTimeout) {
		t.Fatalf("expected ErrExecutionTimeout on spin-timeout, got %v", err)
	}
}

func TestWASMRuntimeNonOfficialPluginServerThirdPartyID(t *testing.T) {
	ctx := context.Background()
	wasmBytes := compileSamplePluginWASM(t)
	bundle := testWASMBundle("wasm-demo")
	bfpBytes, err := plugin.BuildBFP(bundle, wasmBytes, []string{"parser", "scorer", "action", "webhook"})
	if err != nil {
		t.Fatalf("BuildBFP: %v", err)
	}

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
		regKeyID      = "comm-reg"
		authorKeyID   = "comm-author"
		checksVersion = "checks-v1"
		deliveryRef   = "wasm-demo-1.0.0.bfp"
	)

	sum := sha256.Sum256(bfpBytes)
	hexSum := hex.EncodeToString(sum[:])
	envBytes := signTestEnvelope(t, string(bundle.ID), bundle.Version, hexSum, authorKeyID, authPriv, regKeyID, regPriv, checksVersion)

	serverDir := t.TempDir()
	artDir := filepath.Join(serverDir, "artifacts")
	if err := os.MkdirAll(artDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artDir, deliveryRef), bfpBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artDir, deliveryRef+".sig.json"), envBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	catPath := filepath.Join(serverDir, "catalog-index.v2.json")
	if err := os.WriteFile(catPath, signTestCatalog(t, regPriv, regKeyID, bundle.ID, bundle.Version, deliveryRef, hexSum, revPub, revPriv), 0o600); err != nil {
		t.Fatal(err)
	}

	ps, err := pluginserver.NewServer(pluginserver.ServerConfig{
		CatalogPath:     catPath,
		ArtifactsDir:    artDir,
		TrustedKeys:     map[string]ed25519.PublicKey{regKeyID: regPub},
		AllowThirdParty: true,
	})
	if err != nil {
		t.Fatalf("pluginserver.NewServer: %v", err)
	}
	defer func() { _ = ps.Close() }()

	srv := httptest.NewServer(ps.Handler())
	defer srv.Close()

	dataDir := t.TempDir()
	invDir := filepath.Join(dataDir, "plugins", "inventory")
	inv, err := plugin.OpenInventory(invDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := plugin.NewAddonManager(dataDir, inv, plugin.PluginTrustRoots{})
	keys, err := mgr.FetchRegistryKeys(ctx, srv.URL)
	if err != nil {
		t.Fatalf("FetchRegistryKeys: %v", err)
	}
	if _, err := mgr.SaveConfig(plugin.RegistryConfig{
		SchemaVersion: 1,
		Registries: []plugin.RegistrySource{{
			ID:              "community-wasm",
			Name:            "Community WASM",
			BaseURL:         srv.URL,
			PublicKeys:      keys,
			AuthorKeys:      map[string]string{authorKeyID: base64.RawURLEncoding.EncodeToString(authPub)},
			ChecksVersion:   checksVersion,
			AllowThirdParty: true,
			Enabled:         true,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	staged, err := mgr.InstallFromCatalog(ctx, "community-wasm", string(bundle.ID), bundle.Version)
	if err != nil {
		t.Fatalf("InstallFromCatalog(wasm-demo): %v", err)
	}
	if staged.Provenance != plugin.ProvenanceThirdParty || staged.Trust.State != plugin.PluginTrusted {
		t.Fatalf("staged standing = (%q, %q), want (Third-Party, Trusted)", staged.Provenance, staged.Trust.State)
	}

	restartedInv, err := plugin.OpenInventory(invDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	bundles, applied, err := restartedInv.Apply()
	if err != nil || !applied {
		t.Fatalf("Apply = (%v, %v, %v)", bundles, applied, err)
	}
	reg, err := plugin.NewInventoryRegistry(bundles, nil, map[sdk.ID]plugin.PluginStanding{
		bundle.ID: {Provenance: staged.Provenance, TrustState: staged.Trust.State},
	})
	if err != nil {
		t.Fatal(err)
	}
	if reg.IsOfficialSigned(bundle.ID) {
		t.Fatal("community WASM addon must not report IsOfficialSigned == true")
	}

	modules, err := restartedInv.ActiveWASMModules()
	if err != nil || len(modules) != 1 {
		t.Fatalf("ActiveWASMModules = (%d, %v), want 1", len(modules), err)
	}
	host, err := NewHost(ctx, HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close(ctx) }()
	if err := host.LoadModule(ctx, modules[0].Bundle.ID, modules[0].Manifest, modules[0].WasmBytes); err != nil {
		t.Fatal(err)
	}
	parsed, ok, err := host.ParseFilename(ctx, bundle.ID, "lib-comm", "/media/Community Release (2026).mkv", sdk.ParseProbe{})
	if err != nil || !ok || parsed.Title != "Community Release" || parsed.Year != 2026 {
		t.Fatalf("ParseFilename = (%+v, ok=%v, err=%v)", parsed, ok, err)
	}
}

func TestWASMProfileIDContextAndConfigLookupEndToEnd(t *testing.T) {
	if got := ProfileIDFromContext(context.TODO()); got != "" {
		t.Fatalf("ProfileIDFromContext(nil) = %q, want empty", got)
	}
	if got := ProfileIDFromContext(context.Background()); got != "" {
		t.Fatalf("ProfileIDFromContext(background) = %q, want empty", got)
	}
	pCtx := WithProfileID(context.TODO(), "profile-42")
	if got := ProfileIDFromContext(pCtx); got != "profile-42" {
		t.Fatalf("ProfileIDFromContext(WithProfileID) = %q, want profile-42", got)
	}

	ctx := context.Background()
	wasmBytes := compileSamplePluginWASM(t)
	bundle := testWASMBundle("profile-cfg")
	bundle.ConfigFields = []plugin.ConfigFieldSpec{
		{
			Name:    "mode",
			Type:    "text",
			Label:   plugin.L("Mode"),
			Default: "default-mode",
			Scopes:  []string{"server", "library", "profile"},
		},
	}
	bfpBytes, err := plugin.BuildBFP(bundle, wasmBytes, []string{"parser", "scorer"})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := plugin.ParseBFP(bfpBytes)
	if err != nil {
		t.Fatal(err)
	}

	// Verify LoadModule rejects out-of-range ScorerThreshold.
	badHost, err := NewHost(ctx, HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = badHost.Close(ctx) }()
	for _, bad := range []float64{-0.1, 1.2, math.NaN(), math.Inf(1)} {
		m := pkg.Manifest
		m.ScorerThreshold = bad
		if err := badHost.LoadModule(ctx, bundle.ID, m, pkg.WasmBytes); err == nil {
			t.Fatalf("LoadModule accepted invalid ScorerThreshold %v", bad)
		}
	}

	serverVals := map[string]string{"mode": "server-mode"}
	libraryVals := map[string]string{"lib-1": "library-mode"}
	profileVals := map[string]string{"profile-42": "profile-mode"}

	var lastSeenProfile string
	host, err := NewHost(ctx, HostOptions{
		ConfigLookup: func(callCtx context.Context, _ sdk.ID, libraryID string) (map[string]string, error) {
			profID := ProfileIDFromContext(callCtx)
			lastSeenProfile = profID
			var libMap, profMap map[string]string
			if v, ok := libraryVals[libraryID]; ok {
				libMap = map[string]string{"mode": v}
			}
			if v, ok := profileVals[profID]; ok {
				profMap = map[string]string{"mode": v}
			}
			scope := plugin.ConfigScopeServer
			if profID != "" {
				scope = plugin.ConfigScopeProfile
			} else if libraryID != "" {
				scope = plugin.ConfigScopeLibrary
			}
			resolved := plugin.ResolveEffectiveConfig(bundle.ConfigFields, serverVals, libMap, profMap, scope)
			out := make(map[string]string, len(resolved))
			for _, field := range resolved {
				if field.EffectiveValue != "" {
					out[field.Spec.Name] = field.EffectiveValue
				}
			}
			return out, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close(ctx) }()

	m := pkg.Manifest
	m.ScorerThreshold = 0.72
	if err := host.LoadModule(ctx, bundle.ID, m, pkg.WasmBytes); err != nil {
		t.Fatal(err)
	}
	loadedManifest, ok := host.ManifestFor(bundle.ID)
	if !ok || loadedManifest.ScorerThreshold != 0.72 {
		t.Fatalf("ManifestFor ScorerThreshold = (%v, %v), want (0.72, true)", loadedManifest.ScorerThreshold, ok)
	}

	// Without profile in ctx -> library scope wins over server.
	parsedLib, ok, err := host.ParseFilename(ctx, bundle.ID, "lib-1", "/media/Work (2025).mkv", sdk.ParseProbe{})
	if err != nil || !ok || lastSeenProfile != "" || parsedLib.Hints["cfg_mode"] != "library-mode" {
		t.Fatalf("library-scope ParseFilename = (%+v, ok=%v, profile=%q, err=%v)", parsedLib, ok, lastSeenProfile, err)
	}

	// With profile in ctx -> profile scope wins over library and server.
	parsedProf, ok, err := host.ParseFilename(WithProfileID(ctx, "profile-42"), bundle.ID, "lib-1", "/media/Work (2025).mkv", sdk.ParseProbe{})
	if err != nil || !ok || lastSeenProfile != "profile-42" || parsedProf.Hints["cfg_mode"] != "profile-mode" {
		t.Fatalf("profile-scope ParseFilename = (%+v, ok=%v, profile=%q, err=%v)", parsedProf, ok, lastSeenProfile, err)
	}

	// Profile without override falls back to inherited library scope.
	parsedFallback, ok, err := host.ParseFilename(WithProfileID(ctx, "profile-other"), bundle.ID, "lib-1", "/media/Work (2025).mkv", sdk.ParseProbe{})
	if err != nil || !ok || lastSeenProfile != "profile-other" || parsedFallback.Hints["cfg_mode"] != "library-mode" {
		t.Fatalf("profile-fallback ParseFilename = (%+v, ok=%v, profile=%q, err=%v)", parsedFallback, ok, lastSeenProfile, err)
	}
}

func TestHostConcurrencySemaphoreBoundsExecution(t *testing.T) {
	if got := LibraryIDFromContext(context.TODO()); got != "" {
		t.Fatalf("LibraryIDFromContext(nil) = %q, want empty", got)
	}
	if got := LibraryIDFromContext(WithLibraryID(context.TODO(), "lib-7")); got != "lib-7" {
		t.Fatalf("LibraryIDFromContext = %q, want lib-7", got)
	}

	ctx := context.Background()
	bundle := testWASMBundle("conc-test")
	wasmBytes := compileSamplePluginWASM(t)
	bfpBytes, err := plugin.BuildBFP(bundle, wasmBytes, []string{"parser", "action"})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := plugin.ParseBFP(bfpBytes)
	if err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	host, err := NewHost(ctx, HostOptions{
		Timeout:            2 * time.Second,
		MaxConcurrentCalls: 1,
		ConfigLookup: func(callCtx context.Context, _ sdk.ID, _ string) (map[string]string, error) {
			entered <- struct{}{}
			<-release
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close(ctx) }()
	if err := host.LoadModule(ctx, bundle.ID, pkg.Manifest, pkg.WasmBytes); err != nil {
		t.Fatal(err)
	}

	// First call acquires the sole concurrency slot and blocks in ConfigLookup.
	firstDone := make(chan error, 1)
	go func() {
		_, _, callErr := host.ParseFilename(ctx, bundle.ID, "", "/media/First (2025).mkv", sdk.ParseProbe{})
		firstDone <- callErr
	}()
	<-entered

	// Second concurrent call must block on the saturated concurrency semaphore until its context expires.
	blockedCtx, cancelBlocked := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancelBlocked()
	_, _, blockedErr := host.ParseFilename(blockedCtx, bundle.ID, "", "/media/Blocked (2025).mkv", sdk.ParseProbe{})
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first call error: %v", err)
	}
	if !errors.Is(blockedErr, context.DeadlineExceeded) && !errors.Is(blockedErr, ErrExecutionTimeout) {
		t.Fatalf("blocked Invoke err = %v, want DeadlineExceeded/ErrExecutionTimeout", blockedErr)
	}
}

var (
	compiledCapOnce sync.Once
	compiledCapWASM []byte
	compiledCapErr  error
)

func compileCapPluginWASM(t *testing.T) []byte {
	t.Helper()
	compiledCapOnce.Do(func() {
		dir, err := os.MkdirTemp("", "wasmrt-cap-*")
		if err != nil {
			compiledCapErr = err
			return
		}
		defer os.RemoveAll(dir)
		outPath := filepath.Join(dir, "plugin.wasm")
		srcPath := filepath.Join("testdata", "capplugin", "main.go")
		cmd := exec.Command("go", "build", "-o", outPath, srcPath) // #nosec G204 -- test compiles wasm fixture
		cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			compiledCapErr = errors.New("compile capplugin wasip1/wasm guest: " + err.Error() + "\n" + string(out))
			return
		}
		compiledCapWASM, compiledCapErr = os.ReadFile(outPath) // #nosec G304 -- test TempDir output
	})
	if compiledCapErr != nil {
		t.Fatal(compiledCapErr)
	}
	return compiledCapWASM
}

type testOutboundProxy struct {
	mu           sync.Mutex
	allowedHost  string
	lastReq      WASMOutboundRequest
	secretLookup int
}

func (p *testOutboundProxy) CheckOutbound(_ context.Context, _ string, rawURL string) error {
	if !strings.Contains(rawURL, p.allowedHost) {
		return errors.New("origin blocked by policy")
	}
	return nil
}

func (p *testOutboundProxy) RequestOutbound(_ context.Context, _ string, call WASMOutboundRequest) (WASMOutboundResponse, error) {
	p.mu.Lock()
	p.lastReq = call
	p.mu.Unlock()
	if strings.Contains(call.URL, "fail-secret") {
		return WASMOutboundResponse{}, errors.New("upstream error with " + call.Headers.Get("Authorization"))
	}
	return WASMOutboundResponse{
		StatusCode: http.StatusOK,
		Headers:    http.Header{"X-Upstream": []string{"ok"}, "Set-Cookie": []string{"s=1"}},
		Body:       []byte("echo:" + call.Headers.Get("Authorization") + ":" + call.Headers.Get("X-Guest")),
	}, nil
}

type testSecretStore struct {
	mu      sync.Mutex
	secrets map[string]string
	lookups int
}

func (s *testSecretStore) ResolveSecret(_ context.Context, pluginID sdk.ID, ref string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lookups++
	val, ok := s.secrets[string(pluginID)+":"+ref]
	if !ok {
		return "", errors.New("secret not found")
	}
	return val, nil
}

type testStateStore struct {
	mu   sync.Mutex
	data map[string]pluginsurface.StateEntry
}

func (s *testStateStore) GetPluginState(_ context.Context, pluginID, key string) (pluginsurface.StateEntry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.data[pluginID+":"+key]
	return e, ok, nil
}

func (s *testStateStore) PutPluginState(_ context.Context, pluginID, key string, val json.RawMessage) (pluginsurface.StateEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := pluginsurface.StateEntry{Key: key, Value: append(json.RawMessage(nil), val...), UpdatedAt: time.Now().UTC()}
	s.data[pluginID+":"+key] = e
	return e, nil
}

func (s *testStateStore) DeletePluginState(_ context.Context, pluginID, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, pluginID+":"+key)
	return nil
}

func (s *testStateStore) ListPluginState(_ context.Context, pluginID, prefix string, limit int) ([]pluginsurface.StateEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []pluginsurface.StateEntry
	for k, v := range s.data {
		if strings.HasPrefix(k, pluginID+":"+prefix) {
			out = append(out, v)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

type testExternalLookup struct {
	matches map[string]string
}

func (l testExternalLookup) LookupExternalIDs(_ context.Context, _ sdk.ID, _ string, queries []pluginsurface.ExternalIDQuery) (map[string]string, error) {
	out := map[string]string{}
	for _, q := range queries {
		key := q.Scheme + ":" + q.Value
		if v, ok := l.matches[key]; ok {
			out[key] = v
		}
	}
	return out, nil
}

type testCatalogBridge struct {
	mu              sync.Mutex
	wroteMetadata   []string
	createdCols     []string
	addedColMedia   []string
	artworkSlots    []string
	writtenMarkers  int
	lastMarkerScope string
}

func (b *testCatalogBridge) SearchMedia(_ context.Context, _ sdk.ID, _, query string, _ int) ([]CatalogMediaItem, error) {
	return []CatalogMediaItem{{ID: "media-1", LibraryID: "lib-1", Title: "Match " + query, Year: 2025}}, nil
}

func (b *testCatalogBridge) GetMedia(_ context.Context, _ sdk.ID, _, mediaID string) (CatalogMediaItem, bool, error) {
	if mediaID == "media-1" {
		return CatalogMediaItem{ID: "media-1", LibraryID: "lib-1", Title: "Sample Entry", Year: 2025}, true, nil
	}
	return CatalogMediaItem{}, false, nil
}

func (b *testCatalogBridge) WriteMetadata(_ context.Context, _ sdk.ID, _ string, mediaIDs []string, _ []CatalogMetadataField) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.wroteMetadata = append(b.wroteMetadata, mediaIDs...)
	return "batch-1", nil
}

func (b *testCatalogBridge) CreateCollection(_ context.Context, _ sdk.ID, _, libraryID, name string) (CatalogCollection, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.createdCols = append(b.createdCols, name)
	return CatalogCollection{ID: "col-1", LibraryID: libraryID, Name: name}, nil
}

func (b *testCatalogBridge) AddCollectionMedia(_ context.Context, _ sdk.ID, _, collectionID string, mediaIDs []string) (CatalogCollection, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.addedColMedia = append(b.addedColMedia, mediaIDs...)
	return CatalogCollection{ID: collectionID, LibraryID: "lib-1", Name: "Curated Set", ItemCount: len(mediaIDs)}, nil
}

func (b *testCatalogBridge) SetArtwork(_ context.Context, _ sdk.ID, _, mediaID, slot string, _ []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.artworkSlots = append(b.artworkSlots, mediaID+":"+slot)
	return nil
}

func (b *testCatalogBridge) WriteMarkers(_ context.Context, _ sdk.ID, _, mediaID, method string, markers []CatalogMarker) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.writtenMarkers = len(markers)
	b.lastMarkerScope = mediaID + ":" + method
	return nil
}

type testPlaybackBridge struct {
	mu      sync.Mutex
	watched map[string]bool
}

func (p *testPlaybackBridge) ReadPlaybackState(_ context.Context, _ sdk.ID, _, mediaID string) (PlaybackState, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return PlaybackState{
		MediaID:         mediaID,
		Found:           true,
		PositionSeconds: 120,
		DurationSeconds: 600,
		Watched:         p.watched[mediaID],
		PlayCount:       1,
	}, nil
}

func (p *testPlaybackBridge) SetWatched(_ context.Context, _ sdk.ID, _, mediaID string, watched bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.watched[mediaID] = watched
	return nil
}

func TestWASMCapabilitiesWave1AndWave15E2E(t *testing.T) {
	ctx := context.Background()
	capWASM := compileCapPluginWASM(t)

	proxy := &testOutboundProxy{allowedHost: "api.example.com"}
	secrets := &testSecretStore{secrets: map[string]string{
		"cap-parent:service_token": "SUPER-SECRET-TOKEN",
		"cap-parent:query_key":     "QUERY-SECRET-KEY",
		"cap-parent:api_secret":    "ACTION-SECRET",
	}}
	stateStore := &testStateStore{data: map[string]pluginsurface.StateEntry{}}
	extLookup := testExternalLookup{matches: map[string]string{"extdb:999": "media-resolved-999"}}
	catBridge := &testCatalogBridge{}
	pbBridge := &testPlaybackBridge{watched: map[string]bool{}}

	host, err := NewHost(ctx, HostOptions{
		OutboundHTTP:     proxy,
		Secrets:          secrets,
		State:            stateStore,
		ExternalIDLookup: extLookup,
		Catalog:          catBridge,
		Playback:         pbBridge,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close(ctx) }()

	parentBundle := testWASMBundle("cap-parent")
	parentArchive, err := plugin.BuildBFPWithOptions(parentBundle, capWASM, plugin.AllowedBFPCapabilities(), plugin.BFPBuildOptions{
		ViewerSurfaces: []plugin.ViewerSurfaceSpec{
			{
				ID:        "search-panel",
				Placement: plugin.ViewerSurfacePlacementSearch,
				Title:     plugin.L("Search Panel"),
			},
			{
				ID:        "detail-panel",
				Placement: plugin.ViewerSurfacePlacementEntityDetail,
				Title:     plugin.L("Detail Panel"),
			},
			{
				ID:        "admin-panel",
				Placement: plugin.ViewerSurfacePlacementWorkflow,
				Title:     plugin.L("Admin Panel"),
				AdminOnly: true,
			},
		},
		Outbound: []string{"https://api.example.com"},
		ExtensionPoints: []plugin.ExtensionPointSpec{{
			ID:                 "enrich-slot",
			Interface:          "example.enrich.v1",
			APIFloor:           "1.0.0",
			APICeiling:         "2.0.0",
			DisplayName:        plugin.L("Enrich Slot"),
			MaxChildren:        4,
			MaxPayloadBytes:    8192,
			CallTimeoutSeconds: 5,
			MaxConcurrentCalls: 2,
		}},
		Schedules: []plugin.BFPManifestSchedule{{
			ID:          "sync-task",
			DisplayName: "Sync Task",
			TriggerKind: "every",
			Interval:    30,
			Unit:        "minutes",
		}},
		EventSubscriptions: []string{"playback.watched", "media.added"},
	})
	if err != nil {
		t.Fatalf("BuildBFPWithOptions parent: %v", err)
	}
	parentPkg, err := plugin.ParseBFP(parentArchive)
	if err != nil {
		t.Fatalf("ParseBFP parent: %v", err)
	}

	childBundle := testWASMBundle("cap-child")
	childArchive, err := plugin.BuildBFPWithOptions(childBundle, capWASM, []string{"extension"}, plugin.BFPBuildOptions{
		Extends: []plugin.ExtensionBindingSpec{{
			ParentPluginID:   "cap-parent",
			ExtensionPointID: "enrich-slot",
			Interface:        "example.enrich.v1",
			InterfaceVersion: "1.1.0",
		}},
	})
	if err != nil {
		t.Fatalf("BuildBFPWithOptions child: %v", err)
	}
	childPkg, err := plugin.ParseBFP(childArchive)
	if err != nil {
		t.Fatalf("ParseBFP child: %v", err)
	}

	// Atomic SyncModules loads both parent and child cleanly.
	if err := host.SyncModules(ctx, []plugin.ActiveWASMModule{
		{Bundle: parentPkg.Bundle, Manifest: parentPkg.Manifest, WasmBytes: parentPkg.WasmBytes},
		{Bundle: childPkg.Bundle, Manifest: childPkg.Manifest, WasmBytes: childPkg.WasmBytes},
	}); err != nil {
		t.Fatalf("SyncModules: %v", err)
	}

	// Failed SyncModules with corrupt WASM rolls back cleanly and keeps existing modules loaded.
	badManifest := parentPkg.Manifest
	badManifest.WasmSHA256 = strings.Repeat("a", 64)
	if err := host.SyncModules(ctx, []plugin.ActiveWASMModule{
		{Bundle: parentPkg.Bundle, Manifest: badManifest, WasmBytes: []byte{0x00, 'a', 's', 'm', 0xFF, 0xFF}},
	}); err == nil {
		t.Fatal("expected SyncModules failure on invalid WASM")
	}
	if len(host.LoadedIDs()) != 2 {
		t.Fatalf("SyncModules rollback failed, loaded=%v", host.LoadedIDs())
	}

	// Batch parser & scorer.
	batchParsed, err := host.ParseFilenameBatch(ctx, "cap-parent", "", []ParseFilenameRequest{
		{Path: "/a/Alpha.mkv"}, {Path: "/b/Beta.mkv"},
	})
	if err != nil || len(batchParsed) != 2 || batchParsed[0].Parsed.Title != "Alpha" || batchParsed[1].Parsed.Title != "Beta" {
		t.Fatalf("ParseFilenameBatch = (%+v, %v)", batchParsed, err)
	}
	batchScores, err := host.ScoreCandidateBatch(ctx, "cap-parent", "", []ScoreCandidateRequest{
		{Candidate: sdk.Candidate{Title: "Alpha"}, Parsed: sdk.ParsedMedia{Title: "Alpha"}},
		{Candidate: sdk.Candidate{Title: "Gamma"}, Parsed: sdk.ParsedMedia{Title: "Alpha"}},
	})
	if err != nil || len(batchScores) != 2 || batchScores[0] != 1.0 || batchScores[1] != 0.25 {
		t.Fatalf("ScoreCandidateBatch = (%v, %v)", batchScores, err)
	}

	// Surface descriptors including entity-detail and AdminOnly gating.
	nonAdminSurfaces := host.SurfaceDescriptors("", "en", false)
	if len(nonAdminSurfaces) != 2 {
		t.Fatalf("non-admin surfaces = %+v, want 2", nonAdminSurfaces)
	}
	detailSurfaces := host.SurfaceDescriptors(pluginsurface.PlacementEntityDetail, "en", false)
	if len(detailSurfaces) != 1 || detailSurfaces[0].SurfaceID != "detail-panel" || detailSurfaces[0].Slot != pluginsurface.PlacementEntityDetail {
		t.Fatalf("detail surfaces = %+v", detailSurfaces)
	}
	if _, err := host.QuerySurface(ctx, "cap-parent", pluginsurface.QueryRequest{SurfaceID: "admin-panel"}, false); err == nil {
		t.Fatal("expected admin-panel denial for non-admin caller")
	}

	// QuerySurface with MediaID + EntityID context & sanitization.
	detailResp, err := host.QuerySurface(ctx, "cap-parent", pluginsurface.QueryRequest{
		SurfaceID: "detail-panel",
		MediaID:   "media_99",
		EntityID:  "entity_77",
		Caller:    pluginsurface.CallerContext{ProfileID: "prof-1"},
	}, false)
	if err != nil {
		t.Fatalf("QuerySurface detail-panel: %v", err)
	}
	if detailResp.Subtitle != "ctx:media_99/entity_77" || len(detailResp.Items) != 1 || detailResp.Items[0].MediaID != "media_99" {
		t.Fatalf("detailResp = %+v", detailResp)
	}
	actResp, err := host.InvokeSurfaceAction(ctx, "cap-parent", pluginsurface.ActionRequest{
		SurfaceID: "detail-panel",
		ActionID:  "refresh-item",
		MediaID:   "media_99",
		EntityID:  "entity_77",
	}, false)
	if err != nil || !actResp.OK || actResp.MediaID != "media_99" || !strings.Contains(actResp.Message, "entity_77") {
		t.Fatalf("InvokeSurfaceAction = (%+v, %v)", actResp, err)
	}

	// Outbound HTTP with zero-exposure secret injection & scrubbing + pre-check before secret lookup.
	httpResp, err := host.QuerySurface(ctx, "cap-parent", pluginsurface.QueryRequest{
		SurfaceID: "search-panel",
		Query:     "http",
		Filter:    "https://api.example.com/v1/items",
	}, false)
	if err != nil {
		t.Fatalf("QuerySurface http: %v", err)
	}
	if strings.Contains(httpResp.Subtitle, "SUPER-SECRET-TOKEN") || !strings.Contains(httpResp.Subtitle, "[REDACTED]") {
		t.Fatalf("outbound secret leaked or not scrubbed: %q", httpResp.Subtitle)
	}
	if proxy.lastReq.Headers.Get("Authorization") != "SUPER-SECRET-TOKEN" || !strings.Contains(proxy.lastReq.URL, "api_key=QUERY-SECRET-KEY") {
		t.Fatalf("host did not inject secrets on outbound request: %+v", proxy.lastReq)
	}
	beforeLookups := secrets.lookups
	if _, err := host.RunAction(ctx, "cap-parent", "http-call", map[string]string{"url": "https://blocked.invalid/x"}); err == nil {
		t.Fatal("expected blocked origin failure")
	}
	if secrets.lookups != beforeLookups {
		t.Fatalf("secret lookup occurred for unapproved origin: before=%d after=%d", beforeLookups, secrets.lookups)
	}

	// State KV + External ID lookup + Depth-1 extensions.
	stateResp, err := host.QuerySurface(ctx, "cap-parent", pluginsurface.QueryRequest{SurfaceID: "search-panel", Query: "state"}, false)
	if err != nil || !strings.Contains(stateResp.Subtitle, `"page":2`) {
		t.Fatalf("state query = (%+v, %v)", stateResp, err)
	}
	catLookupResp, err := host.QuerySurface(ctx, "cap-parent", pluginsurface.QueryRequest{
		SurfaceID: "search-panel",
		Query:     "catalog",
		Caller:    pluginsurface.CallerContext{ProfileID: "prof-1"},
	}, false)
	if err != nil || catLookupResp.Items[0].MediaID != "media-resolved-999" {
		t.Fatalf("catalog lookup query = (%+v, %v)", catLookupResp, err)
	}
	extResp, err := host.QuerySurface(ctx, "cap-parent", pluginsurface.QueryRequest{SurfaceID: "search-panel", Query: "ext"}, false)
	if err != nil || !strings.Contains(extResp.Subtitle, "cap-child") {
		t.Fatalf("extension query = (%+v, %v)", extResp, err)
	}
	// Verify child recursion is blocked by depth-1 invariant.
	if _, err := host.InvokeWASMExtension(withExtensionDepth(ctx, 1), WASMExtensionInvokeRequest{
		ParentPluginID:   "cap-parent",
		ExtensionPointID: "enrich-slot",
		ChildPluginID:    "cap-child",
		Interface:        "example.enrich.v1",
		Input:            json.RawMessage(`{"tryRecurse":true}`),
	}); err == nil {
		t.Fatal("expected depth-1 recursion error")
	}

	// Wave 1.5 operations: Subtitle search/download (valid, oversize, invalid UTF-8).
	if ids := host.SubtitleProviderIDs(); len(ids) != 1 || ids[0] != "cap-parent" {
		t.Fatalf("SubtitleProviderIDs = %v", ids)
	}
	subs, err := host.SubtitleSearch(ctx, "cap-parent", SubtitleSearchRequest{Title: "Signal", Languages: []string{"en"}})
	if err != nil || len(subs) != 1 || subs[0].FileID != "sub-1" || subs[0].Release != "Signal.WEB" {
		t.Fatalf("SubtitleSearch = (%+v, %v)", subs, err)
	}
	subBytes, err := host.SubtitleDownload(ctx, "cap-parent", "sub-1")
	if err != nil || !strings.Contains(string(subBytes), "Hello from WASM subtitle") {
		t.Fatalf("SubtitleDownload = (%q, %v)", string(subBytes), err)
	}
	if _, err := host.SubtitleDownload(ctx, "cap-parent", "oversize"); err == nil {
		t.Fatal("expected SubtitleDownload to reject >2 MiB payload")
	}
	if _, err := host.SubtitleDownload(ctx, "cap-parent", "invalid-utf8"); err == nil {
		t.Fatal("expected SubtitleDownload to reject invalid UTF-8 payload")
	}

	// Wave 1.5 operations: Scheduled task + Event dispatch + Metadata search/fetch.
	if tasks := host.ScheduledTasks(); len(tasks) != 1 || tasks[0].Schedule.ID != "sync-task" {
		t.Fatalf("ScheduledTasks = %+v", tasks)
	}
	schedResp, err := host.RunScheduledTask(ctx, "cap-parent", RunScheduledTaskRequest{ScheduleID: "sync-task"})
	if err != nil || !schedResp.OK || schedResp.ItemsProcessed != 7 || schedResp.Summary != "Completed sync-task" {
		t.Fatalf("RunScheduledTask = (%+v, %v)", schedResp, err)
	}
	if _, err := host.RunScheduledTask(ctx, "cap-parent", RunScheduledTaskRequest{ScheduleID: "undeclared"}); err == nil {
		t.Fatal("expected error for undeclared schedule")
	}

	if subs := host.EventSubscribers("playback.watched"); len(subs) != 1 || subs[0] != "cap-parent" {
		t.Fatalf("EventSubscribers = %v", subs)
	}
	evResp, err := host.DispatchEvent(ctx, "cap-parent", EventRequest{Event: "playback.watched", MediaID: "media-1", ProfileID: "prof-1"})
	if err != nil || !evResp.OK || !evResp.Handled || evResp.Summary != "Handled playback.watched:media-1" {
		t.Fatalf("DispatchEvent = (%+v, %v)", evResp, err)
	}
	if _, err := host.DispatchEvent(ctx, "cap-parent", EventRequest{Event: "library.scanned"}); err == nil {
		t.Fatal("expected error for unsubscribed event")
	}

	metaSearch, err := host.MetadataSearch(ctx, "cap-parent", MetadataSearchRequest{Query: "Signal", Year: 2025})
	if err != nil || len(metaSearch.Candidates) != 1 || metaSearch.Candidates[0].Title != "Signal" || metaSearch.Candidates[0].Score != 1.0 {
		t.Fatalf("MetadataSearch = (%+v, %v)", metaSearch, err)
	}
	metaFetch, err := host.MetadataFetch(ctx, "cap-parent", MetadataFetchRequest{ExternalID: "meta-42"})
	if err != nil || metaFetch.Title != "Fetched Work" || len(metaFetch.Tags) != 1 || metaFetch.Tags[0] != "featured" {
		t.Fatalf("MetadataFetch = (%+v, %v)", metaFetch, err)
	}

	// Wave 1.5 hostcalls: catalog.* and playback.*
	pCtx := WithProfileID(ctx, "prof-1")
	if res, err := host.RunAction(pCtx, "cap-parent", "catalog-search", map[string]string{"query": "alpha"}); err != nil || !strings.Contains(res.Summary, "Match alpha") {
		t.Fatalf("catalog-search = (%+v, %v)", res, err)
	}
	if res, err := host.RunAction(pCtx, "cap-parent", "catalog-get", map[string]string{"mediaID": "media-1"}); err != nil || !strings.Contains(res.Summary, "Sample Entry") {
		t.Fatalf("catalog-get = (%+v, %v)", res, err)
	}
	if _, err := host.RunAction(pCtx, "cap-parent", "catalog-write-meta", map[string]string{"mediaID": "media-1"}); err != nil || len(catBridge.wroteMetadata) != 1 {
		t.Fatalf("catalog-write-meta err=%v wrote=%v", err, catBridge.wroteMetadata)
	}
	if _, err := host.RunAction(pCtx, "cap-parent", "catalog-collections", map[string]string{"libraryID": "lib-1", "mediaID": "media-1"}); err != nil || len(catBridge.createdCols) != 1 || len(catBridge.addedColMedia) != 1 {
		t.Fatalf("catalog-collections err=%v cols=%v added=%v", err, catBridge.createdCols, catBridge.addedColMedia)
	}
	validArt := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	if _, err := host.RunAction(pCtx, "cap-parent", "catalog-artwork", map[string]string{"mediaID": "media-1", "imageBase64": validArt}); err != nil || len(catBridge.artworkSlots) != 1 {
		t.Fatalf("catalog-artwork err=%v slots=%v", err, catBridge.artworkSlots)
	}
	// Oversized artwork (> 700 KiB) rejected.
	oversizeArt := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xAB}, (700<<10)+64))
	if _, err := host.RunAction(pCtx, "cap-parent", "catalog-artwork", map[string]string{"mediaID": "media-1", "imageBase64": oversizeArt}); err == nil {
		t.Fatal("expected catalog.set_artwork >700 KiB rejection")
	}
	if _, err := host.RunAction(pCtx, "cap-parent", "catalog-markers", map[string]string{"mediaID": "media-1"}); err != nil || catBridge.writtenMarkers != 2 || catBridge.lastMarkerScope != "media-1:wasm:cap-parent:chapters" {
		t.Fatalf("catalog-markers err=%v count=%d scope=%q", err, catBridge.writtenMarkers, catBridge.lastMarkerScope)
	}
	if _, err := host.RunAction(pCtx, "cap-parent", "catalog-markers", map[string]string{"mediaID": "media-1", "oversize": "1"}); err == nil {
		t.Fatal("expected catalog.write_markers >500 rejection")
	}
	if res, err := host.RunAction(pCtx, "cap-parent", "playback-sync", map[string]string{"mediaID": "media-1"}); err != nil || !strings.Contains(res.Summary, `"positionSeconds":120`) || !pbBridge.watched["media-1"] {
		t.Fatalf("playback-sync = (%+v, %v) watched=%v", res, err, pbBridge.watched)
	}

	// Telemetry verification: counters + redacted logs + 64-entry ring cap.
	diag, ok := host.Diagnostics("cap-parent")
	if !ok || !diag.Loaded || diag.TotalCalls == 0 || diag.OutboundCalls == 0 || diag.StateOps == 0 || diag.ExtensionCalls == 0 || diag.CatalogOps == 0 || diag.PlaybackOps == 0 {
		t.Fatalf("unexpected diagnostics: %+v", diag)
	}
	foundRedacted := false
	for _, entry := range diag.RecentLogs {
		if entry.Fields["api_token"] == "[REDACTED]" {
			foundRedacted = true
		}
		if strings.Contains(entry.Fields["api_token"], "must-be-redacted") {
			t.Fatalf("sensitive log field leaked: %+v", entry)
		}
	}
	if !foundRedacted {
		t.Fatalf("expected redacted log field in %+v", diag.RecentLogs)
	}
	if all := host.AllDiagnostics(); len(all) != 2 {
		t.Fatalf("AllDiagnostics len = %d, want 2", len(all))
	}

	// Verify capability denial when child lacks catalog/playback/subtitle/schedule/event/metadata caps.
	if _, err := host.SubtitleSearch(ctx, "cap-child", SubtitleSearchRequest{Title: "X"}); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected ErrCapabilityDenied for child SubtitleSearch, got %v", err)
	}
	if _, err := host.MetadataSearch(ctx, "cap-child", MetadataSearchRequest{Query: "X"}); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected ErrCapabilityDenied for child MetadataSearch, got %v", err)
	}
}

type pausedCompiler struct {
	wazero.Runtime
	entered chan struct{}
	resume  chan struct{}
}

func (p *pausedCompiler) CompileModule(ctx context.Context, wasm []byte) (wazero.CompiledModule, error) {
	close(p.entered)
	select {
	case <-p.resume:
		return p.Runtime.CompileModule(ctx, wasm)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestRevokePluginDuringSync(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	host, err := NewHost(ctx, HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close(context.Background()) }()
	target := plugin.ActiveWASMModule{
		Bundle:    testWASMBundle("revoked"),
		Manifest:  plugin.BFPManifest{Runtime: plugin.BFPRuntimeWasmWASIV1, ABIVersion: plugin.BFPABIVersion},
		WasmBytes: []byte{0, 'a', 's', 'm', 1, 0, 0, 0},
	}
	other := target
	other.Bundle = testWASMBundle("other")
	if err := host.SyncModules(ctx, []plugin.ActiveWASMModule{target}); err != nil {
		t.Fatal(err)
	}
	barrier := &pausedCompiler{host.rt, make(chan struct{}), make(chan struct{})}
	host.rt = barrier
	done := make(chan error, 1)
	stale := []plugin.ActiveWASMModule{target, other}
	go func() { done <- host.SyncModules(ctx, stale) }()
	select {
	case <-barrier.entered: // target reused; bystander still compiling
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := host.RevokePlugin(string(target.Bundle.ID)); err != nil {
		t.Fatal(err)
	}
	close(barrier.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	host.rt = barrier.Runtime
	check := func() {
		t.Helper()
		if got := host.LoadedIDs(); !slices.Equal(got, []sdk.ID{other.Bundle.ID}) {
			t.Fatalf("loaded: %v", got)
		}
	}
	check()
	if err := host.SyncModules(ctx, stale); err != nil {
		t.Fatal(err)
	}
	check()
	if err := host.LoadModule(ctx, target.Bundle.ID, target.Manifest, target.WasmBytes); !errors.Is(err, ErrModuleNotLoaded) {
		t.Fatalf("reload revoked: %v", err)
	}
	check()
}

func TestRevokeSignerHaltsSupersededCalls(t *testing.T) {
	ctx := t.Context()
	host, err := NewHost(ctx, HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close(context.Background()) }()
	old := plugin.RegistrySigner{RegistryID: "custom", AuthorKeyID: "old"}
	module := plugin.ActiveWASMModule{
		Signer:    old,
		Bundle:    testWASMBundle("swapped"),
		Manifest:  plugin.BFPManifest{Runtime: plugin.BFPRuntimeWasmWASIV1, ABIVersion: plugin.BFPABIVersion},
		WasmBytes: []byte{0, 'a', 's', 'm', 1, 0, 0, 0},
	}
	sync := func(signer plugin.RegistrySigner) {
		t.Helper()
		module.Signer = signer
		if err := host.SyncModules(ctx, []plugin.ActiveWASMModule{module}); err != nil {
			t.Fatal(err)
		}
	}
	sync(old)
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	id := module.Bundle.ID
	entry := host.modules[id]
	if _, ok := host.registerInFlight(id, entry, cancel); !ok {
		t.Fatal("call not registered")
	}
	replacement := plugin.RegistrySigner{RegistryID: "official", AuthorKeyID: "new"}
	sync(replacement)
	if err := host.RevokeSigner(old); err != nil {
		t.Fatal(err)
	}
	if callCtx.Err() == nil {
		t.Fatal("superseded call still running")
	}
	if got := host.LoadedIDs(); !slices.Equal(got, []sdk.ID{id}) {
		t.Fatalf("replacement unloaded: %v", got)
	}
	sync(old)
	if got := host.LoadedIDs(); len(got) != 0 {
		t.Fatalf("revoked signer reloaded: %v", got)
	}
}

func TestRevokePluginLiveHalt(t *testing.T) {
	ctx := context.Background()
	wasmBytes := compileSamplePluginWASM(t)

	targetBundle := testWASMBundle("revoke-target")
	targetBFP, err := plugin.BuildBFP(targetBundle, wasmBytes, []string{"action"})
	if err != nil {
		t.Fatalf("BuildBFP target: %v", err)
	}
	targetPkg, err := plugin.ParseBFP(targetBFP)
	if err != nil {
		t.Fatalf("ParseBFP target: %v", err)
	}

	bystanderBundle := testWASMBundle("revoke-bystander")
	bystanderBFP, err := plugin.BuildBFP(bystanderBundle, wasmBytes, []string{"action"})
	if err != nil {
		t.Fatalf("BuildBFP bystander: %v", err)
	}
	bystanderPkg, err := plugin.ParseBFP(bystanderBFP)
	if err != nil {
		t.Fatalf("ParseBFP bystander: %v", err)
	}

	blockedEntered := make(chan struct{})
	spinEntered := make(chan struct{})
	var spinOnce sync.Once
	var callNum int
	var callMu sync.Mutex

	spinLogger := slog.New(&guestLogSignalHandler{
		onMessage: func(msg string) {
			if msg == "spin-entered" {
				spinOnce.Do(func() { close(spinEntered) })
			}
		},
	})

	host, err := NewHost(ctx, HostOptions{
		Timeout:            10 * time.Second,
		MaxConcurrentCalls: 4,
		Logger:             spinLogger,
		ConfigLookup: func(callCtx context.Context, pluginID sdk.ID, _ string) (map[string]string, error) {
			if pluginID != targetBundle.ID {
				return nil, nil
			}
			callMu.Lock()
			callNum++
			n := callNum
			callMu.Unlock()
			if n == 1 {
				close(blockedEntered)
				<-callCtx.Done()
				return nil, callCtx.Err()
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	defer func() { _ = host.Close(ctx) }()

	if err := host.LoadModule(ctx, targetBundle.ID, targetPkg.Manifest, targetPkg.WasmBytes); err != nil {
		t.Fatalf("LoadModule target: %v", err)
	}
	if err := host.LoadModule(ctx, bystanderBundle.ID, bystanderPkg.Manifest, bystanderPkg.WasmBytes); err != nil {
		t.Fatalf("LoadModule bystander: %v", err)
	}

	blockedDone := make(chan error, 1)
	go func() {
		_, callErr := host.RunAction(ctx, targetBundle.ID, "read-env", nil)
		blockedDone <- callErr
	}()
	<-blockedEntered

	spinDone := make(chan error, 1)
	go func() {
		_, callErr := host.RunAction(ctx, targetBundle.ID, "spin-timeout", nil)
		spinDone <- callErr
	}()
	<-spinEntered

	if err := host.RevokePlugin(string(targetBundle.ID)); err != nil {
		t.Fatalf("RevokePlugin: %v", err)
	}

	select {
	case callErr := <-blockedDone:
		if !errors.Is(callErr, context.Canceled) {
			t.Fatalf("blocked call err = %v, want context.Canceled", callErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked call was not cancelled promptly by RevokePlugin")
	}

	select {
	case callErr := <-spinDone:
		if !errors.Is(callErr, context.Canceled) {
			t.Fatalf("spinning WASM call err = %v, want context.Canceled", callErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("spinning WASM call was not cancelled promptly by RevokePlugin")
	}

	if got := host.LoadedIDs(); !slices.Equal(got, []sdk.ID{bystanderBundle.ID}) {
		t.Fatalf("LoadedIDs after RevokePlugin = %v, want [%s]", got, bystanderBundle.ID)
	}
	if _, err := host.RunAction(ctx, targetBundle.ID, "read-env", nil); !errors.Is(err, ErrModuleNotLoaded) {
		t.Fatalf("post-revoke RunAction err = %v, want ErrModuleNotLoaded", err)
	}
	if _, err := host.RunAction(ctx, bystanderBundle.ID, "read-env", nil); err != nil {
		t.Fatalf("bystander RunAction after target revocation failed: %v", err)
	}
}

type guestLogSignalHandler struct {
	onMessage func(string)
}

func (h *guestLogSignalHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *guestLogSignalHandler) Handle(_ context.Context, r slog.Record) error {
	if h.onMessage != nil {
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "message" {
				h.onMessage(a.Value.String())
				return false
			}
			return true
		})
	}
	return nil
}
func (h *guestLogSignalHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *guestLogSignalHandler) WithGroup(string) slog.Handler      { return h }

func TestNewCapabilityOperationsThroughPackagedBFP(t *testing.T) {
	ctx := context.Background()
	wasmBytes := compileSamplePluginWASM(t)

	bundle := testWASMBundle("new-ops-addon")
	caps := []string{"library-setup", "live-source", "scrobble", "importer"}
	bfpBytes, err := plugin.BuildBFP(bundle, wasmBytes, caps)
	if err != nil {
		t.Fatalf("BuildBFP(%v): %v", caps, err)
	}
	pkg, err := plugin.ParseBFP(bfpBytes)
	if err != nil {
		t.Fatalf("ParseBFP: %v", err)
	}

	host, err := NewHost(ctx, HostOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	defer func() { _ = host.Close(ctx) }()

	if err := host.LoadModule(ctx, bundle.ID, pkg.Manifest, pkg.WasmBytes); err != nil {
		t.Fatalf("LoadModule: %v", err)
	}

	var validateResp ValidateLibrarySetupResponse
	if err := host.Invoke(ctx, bundle.ID, OpValidateLibrarySetup, "", ValidateLibrarySetupRequest{TypeID: "movies"}, &validateResp); err != nil || validateResp.Refusals == nil || len(validateResp.Refusals) != 0 {
		t.Fatalf("OpValidateLibrarySetup = (%+v, %v), want empty refusals", validateResp, err)
	}

	var applyResp ApplyLibrarySetupResponse
	if err := host.Invoke(ctx, bundle.ID, OpApplyLibrarySetup, "", ApplyLibrarySetupRequest{LibraryID: "lib", TypeID: "movies"}, &applyResp); err != nil || !applyResp.Applied {
		t.Fatalf("OpApplyLibrarySetup = (%+v, %v), want applied=true", applyResp, err)
	}

	var lineupResp LiveLineupResponse
	if err := host.Invoke(ctx, bundle.ID, OpLiveLineup, "", LiveLineupRequest{}, &lineupResp); err != nil || len(lineupResp.Sources) != 1 || lineupResp.Sources[0].Key != "ch-1" {
		t.Fatalf("OpLiveLineup = (%+v, %v), want 1 channel", lineupResp, err)
	}

	var schedResp LiveScheduleResponse
	if err := host.Invoke(ctx, bundle.ID, OpLiveSchedule, "", LiveScheduleRequest{From: time.Unix(1700000000, 0), To: time.Unix(1700003600, 0)}, &schedResp); err != nil || len(schedResp.Slots) != 1 || schedResp.Slots[0].SourceKey != lineupResp.Sources[0].Key {
		t.Fatalf("OpLiveSchedule = (%+v, %v), want 1 program", schedResp, err)
	}

	var resolveResp LiveResolveResponse
	if err := host.Invoke(ctx, bundle.ID, OpLiveResolve, "", LiveResolveRequest{Locator: lineupResp.Sources[0].Locator}, &resolveResp); err != nil || resolveResp.URL == "" {
		t.Fatalf("OpLiveResolve = (%+v, %v), want URL", resolveResp, err)
	}

	var scrobbleResp ScrobbleSubmitResponse
	if err := host.Invoke(ctx, bundle.ID, OpScrobbleSubmit, "", ScrobbleSubmitRequest{Event: "play", MediaID: "movie-1"}, &scrobbleResp); err != nil || !scrobbleResp.Accepted {
		t.Fatalf("OpScrobbleSubmit = (%+v, %v), want accepted=true", scrobbleResp, err)
	}

	var importResp ImportItemsResponse
	if err := host.Invoke(ctx, bundle.ID, OpImportItems, "", ImportItemsRequest{ImporterID: "sample", Limit: 1}, &importResp); err != nil || len(importResp.Items) != 1 || importResp.Items[0].Title != "Sample" {
		t.Fatalf("OpImportItems = (%+v, %v), want one item", importResp, err)
	}
}

func TestPreflightRejectsUnavailableImport(t *testing.T) {
	// (module (import "x" "f" (func)))
	mod := plugin.ActiveWASMModule{
		Bundle:    testWASMBundle("missing-import"),
		Manifest:  plugin.BFPManifest{Runtime: plugin.BFPRuntimeWasmWASIV1, ABIVersion: plugin.BFPABIVersion},
		WasmBytes: []byte{0, 'a', 's', 'm', 1, 0, 0, 0, 1, 4, 1, 96, 0, 0, 2, 7, 1, 1, 'x', 1, 'f', 0, 0},
	}
	if err := PreflightModule(context.Background(), mod); err == nil || !strings.Contains(err.Error(), "instantiate staged WASM") {
		t.Fatalf("preflight missing import: %v", err)
	}
}

func TestSyncModulesResetsChangedAndRemovedBreakersOnly(t *testing.T) {
	ctx := context.Background()
	wasmBytes := compileSamplePluginWASM(t)

	unchangedBundle := testWASMBundle("sync-unchanged")
	changedBundle := testWASMBundle("sync-changed")
	removedBundle := testWASMBundle("sync-removed")

	buildMod := func(b plugin.Bundle, caps []string) plugin.ActiveWASMModule {
		raw, err := plugin.BuildBFP(b, wasmBytes, caps)
		if err != nil {
			t.Fatalf("BuildBFP(%s): %v", b.ID, err)
		}
		pkg, err := plugin.ParseBFP(raw)
		if err != nil {
			t.Fatalf("ParseBFP(%s): %v", b.ID, err)
		}
		return plugin.ActiveWASMModule{
			Bundle:    pkg.Bundle,
			Manifest:  pkg.Manifest,
			WasmBytes: pkg.WasmBytes,
		}
	}

	unchangedMod := buildMod(unchangedBundle, []string{"action"})
	changedModV1 := buildMod(changedBundle, []string{"action"})
	removedMod := buildMod(removedBundle, []string{"action"})

	host, err := NewHost(ctx, HostOptions{
		Timeout:                 time.Second,
		CircuitBreakerThreshold: 1,
		CircuitBreakerCooldown:  time.Minute,
	})
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	defer func() { _ = host.Close(ctx) }()

	if err := host.SyncModules(ctx, []plugin.ActiveWASMModule{unchangedMod, changedModV1, removedMod}); err != nil {
		t.Fatalf("SyncModules initial: %v", err)
	}

	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if _, err := host.RunAction(short, unchangedBundle.ID, "spin-timeout", nil); !errors.Is(err, ErrExecutionTimeout) || host.breaker.state(unchangedBundle.ID) != circuitClosed {
		t.Fatalf("caller deadline charged to breaker: %v", err)
	}
	// Trip the circuit breaker on all 3 modules via guest execution timeout.
	for _, id := range []sdk.ID{unchangedBundle.ID, changedBundle.ID, removedBundle.ID} {
		if _, err := host.RunAction(ctx, id, "spin-timeout", nil); !errors.Is(err, ErrExecutionTimeout) {
			t.Fatalf("RunAction(%s, spin-timeout) = %v, want ErrExecutionTimeout", id, err)
		}
		if _, err := host.RunAction(ctx, id, "read-env", nil); !errors.Is(err, ErrCircuitOpen) {
			t.Fatalf("RunAction(%s) after trip = %v, want ErrCircuitOpen", id, err)
		}
	}

	// Sync with unchangedMod kept, changedBundle updated (different manifest caps), and removedBundle dropped.
	changedModV2 := buildMod(changedBundle, []string{"action", "parser"})
	if err := host.SyncModules(ctx, []plugin.ActiveWASMModule{unchangedMod, changedModV2}); err != nil {
		t.Fatalf("SyncModules reload: %v", err)
	}

	// Unchanged module MUST retain its open breaker.
	if _, err := host.RunAction(ctx, unchangedBundle.ID, "read-env", nil); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("unchanged module after SyncModules = %v, want ErrCircuitOpen", err)
	}
	// Changed module MUST have its breaker reset.
	if _, err := host.RunAction(ctx, changedBundle.ID, "read-env", nil); err != nil {
		t.Fatalf("changed module after SyncModules failed: %v", err)
	}
	// Removed module's breaker must be cleared so re-adding it starts fresh.
	if err := host.SyncModules(ctx, []plugin.ActiveWASMModule{unchangedMod, changedModV2, removedMod}); err != nil {
		t.Fatalf("SyncModules re-add: %v", err)
	}
	if _, err := host.RunAction(ctx, removedBundle.ID, "read-env", nil); err != nil {
		t.Fatalf("re-added module after removal failed: %v", err)
	}
}

func TestHostAndQueueErrorsDoNotOpenCircuitBreaker(t *testing.T) {
	ctx := context.Background()
	wasmBytes := compileSamplePluginWASM(t)

	healthyBundle := testWASMBundle("cb-healthy")
	hogBundle := testWASMBundle("cb-hog")

	healthyBFP, err := plugin.BuildBFP(healthyBundle, wasmBytes, []string{"action"})
	if err != nil {
		t.Fatalf("BuildBFP healthy: %v", err)
	}
	healthyPkg, err := plugin.ParseBFP(healthyBFP)
	if err != nil {
		t.Fatalf("ParseBFP healthy: %v", err)
	}
	hogBFP, err := plugin.BuildBFP(hogBundle, wasmBytes, []string{"action"})
	if err != nil {
		t.Fatalf("BuildBFP hog: %v", err)
	}
	hogPkg, err := plugin.ParseBFP(hogBFP)
	if err != nil {
		t.Fatalf("ParseBFP hog: %v", err)
	}

	var failConfigLookup bool
	host, err := NewHost(ctx, HostOptions{
		Timeout:                 5 * time.Second,
		MaxConcurrentCalls:      1,
		MaxInputBytes:           256,
		CircuitBreakerThreshold: 2,
		CircuitBreakerCooldown:  time.Minute,
		ConfigLookup: func(_ context.Context, pluginID sdk.ID, _ string) (map[string]string, error) {
			if pluginID == healthyBundle.ID && failConfigLookup {
				return nil, errors.New("db unavailable")
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	defer func() { _ = host.Close(ctx) }()

	if err := host.LoadModule(ctx, healthyBundle.ID, healthyPkg.Manifest, healthyPkg.WasmBytes); err != nil {
		t.Fatalf("LoadModule healthy: %v", err)
	}
	if err := host.LoadModule(ctx, hogBundle.ID, hogPkg.Manifest, hogPkg.WasmBytes); err != nil {
		t.Fatalf("LoadModule hog: %v", err)
	}

	// 1. ConfigLookup errors must not open healthy plugin's breaker.
	failConfigLookup = true
	for i := 0; i < 3; i++ {
		if _, err := host.RunAction(ctx, healthyBundle.ID, "read-env", nil); err == nil {
			t.Fatalf("expected ConfigLookup error on attempt %d", i+1)
		}
	}
	failConfigLookup = false

	// 2. Input limit errors must not open healthy plugin's breaker.
	oversize := map[string]string{"big": strings.Repeat("a", 512)}
	for i := 0; i < 3; i++ {
		if _, err := host.RunAction(ctx, healthyBundle.ID, "read-env", oversize); !errors.Is(err, ErrInputLimitExceeded) {
			t.Fatalf("expected ErrInputLimitExceeded on attempt %d, got %v", i+1, err)
		}
	}

	// 3. Semaphore queue timeouts caused by another plugin must not open healthy plugin's breaker.
	release, err := host.admit(ctx, hogBundle.ID, false, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		qCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		_, callErr := host.RunAction(qCtx, healthyBundle.ID, "read-env", nil)
		cancel()
		if !errors.Is(callErr, ErrExecutionTimeout) {
			t.Fatalf("queue wait attempt %d err = %v, want ErrExecutionTimeout", i+1, callErr)
		}
	}
	release()

	// Healthy plugin must still run normally without ErrCircuitOpen.
	if _, err := host.RunAction(ctx, healthyBundle.ID, "read-env", nil); err != nil {
		t.Fatalf("healthy plugin should not have tripped breaker, got %v", err)
	}
}
