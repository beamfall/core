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
	"math"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginserver"
	sdk "github.com/beamfall/plugin-sdk"
	"github.com/beamfall/plugin-sdk/catalogindex"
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
		cmd := exec.Command("go", "build", "-o", outPath, srcPath)
		cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			compiledSampleErr = errors.New("compile wasip1/wasm guest: " + err.Error() + "\n" + string(out))
			return
		}
		compiledSampleWASM, compiledSampleErr = os.ReadFile(outPath)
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
	if got := ProfileIDFromContext(nil); got != "" {
		t.Fatalf("ProfileIDFromContext(nil) = %q, want empty", got)
	}
	if got := ProfileIDFromContext(context.Background()); got != "" {
		t.Fatalf("ProfileIDFromContext(background) = %q, want empty", got)
	}
	pCtx := WithProfileID(nil, "profile-42")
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
	if got := LibraryIDFromContext(nil); got != "" {
		t.Fatalf("LibraryIDFromContext(nil) = %q, want empty", got)
	}
	if got := LibraryIDFromContext(WithLibraryID(nil, "lib-7")); got != "lib-7" {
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
