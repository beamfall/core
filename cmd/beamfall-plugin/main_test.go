package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginserver"
)

func execCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := runCLI(args, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func TestCLIInitValidateAllTemplates(t *testing.T) {
	templates := []struct {
		name         string
		validateFile string
		wantKind     string
	}{
		{name: "declarative", validateFile: "manifest.json", wantKind: "bfp-manifest"},
		{name: "wasm-go", validateFile: "manifest.json", wantKind: "bfp-manifest"},
		{name: "wasm-rust", validateFile: "manifest.json", wantKind: "bfp-manifest"},
		{name: "wasm-ts", validateFile: "manifest.json", wantKind: "bfp-manifest"},
		{name: "worker-provider", validateFile: "package-manifest.json", wantKind: "package-manifest"},
	}

	for _, tc := range templates {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "addon-"+tc.name)
			out, stderr, err := execCLI(t, "init", dir, "--id", "demo-"+tc.name, "--template", tc.name)
			if err != nil {
				t.Fatalf("init %s failed: %v (stderr=%s)", tc.name, err, stderr)
			}
			if !strings.Contains(out, `"demo-`+tc.name+`"`) {
				t.Fatalf("init output missing plugin id: %s", out)
			}

			// Validate bundle.json
			bOut, _, err := execCLI(t, "validate", filepath.Join(dir, "bundle.json"))
			if err != nil {
				t.Fatalf("validate bundle.json failed: %v", err)
			}
			var bReport map[string]any
			if err := json.Unmarshal([]byte(bOut), &bReport); err != nil || bReport["valid"] != true || bReport["kind"] != "bundle" {
				t.Fatalf("unexpected bundle validation report: %s", bOut)
			}

			// Validate manifest
			mOut, _, err := execCLI(t, "validate", filepath.Join(dir, tc.validateFile))
			if err != nil {
				t.Fatalf("validate %s failed: %v", tc.validateFile, err)
			}
			var mReport map[string]any
			if err := json.Unmarshal([]byte(mOut), &mReport); err != nil || mReport["valid"] != true || mReport["kind"] != tc.wantKind {
				t.Fatalf("unexpected manifest validation report: %s", mOut)
			}
		})
	}

	// Verify validate rejects a skin that fails WCAG-2.2 AA contrast.
	badManifest := filepath.Join(t.TempDir(), "bad-manifest.json")
	badJSON := `{
		"formatVersion": 1,
		"pluginID": "bad-contrast",
		"version": "1.0.0",
		"runtime": "declarative",
		"skins": [{
			"id": "low-contrast",
			"name": "Low Contrast",
			"mode": "dark",
			"tokens": {
				"bgRoot": "#202020",
				"bgSurface": "#262626",
				"text": "#303030",
				"accent": "#282828"
			}
		}]
	}`
	if err := os.WriteFile(badManifest, []byte(badJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execCLI(t, "validate", badManifest); err == nil {
		t.Fatal("expected validate to reject low-contrast skin")
	}
}

func TestCLIKeygenPackVerifyRunAndRepoBuildE2E(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()

	// 1. Keygen for registry + separate author.
	regPrefix := filepath.Join(work, "keys", "registry")
	out, _, err := execCLI(t, "keygen", "--out", regPrefix, "--kid", "reg-cli-1")
	if err != nil {
		t.Fatalf("keygen registry: %v", err)
	}
	var regKeyReport map[string]string
	if err := json.Unmarshal([]byte(out), &regKeyReport); err != nil {
		t.Fatalf("decode keygen output: %v", err)
	}
	if regKeyReport["kid"] != "reg-cli-1" || regKeyReport["public_key"] == "" {
		t.Fatalf("unexpected keygen output: %+v", regKeyReport)
	}

	authPrefix := filepath.Join(work, "keys", "author")
	authOut, _, err := execCLI(t, "keygen", "--out", authPrefix, "--kid", "auth-cli-1")
	if err != nil {
		t.Fatalf("keygen author: %v", err)
	}
	var authKeyReport map[string]string
	if err := json.Unmarshal([]byte(authOut), &authKeyReport); err != nil {
		t.Fatal(err)
	}

	// 2. Scaffold a wasm-go addon and compile it to real WASI wasm!
	addonDir := filepath.Join(work, "sample-wasm")
	if _, _, err := execCLI(t, "init", addonDir, "--id", "community-sample", "--template", "wasm-go"); err != nil {
		t.Fatalf("init wasm-go: %v", err)
	}
	wasmOut := filepath.Join(addonDir, "plugin.wasm")
	buildCmd := exec.Command("go", "build", "-o", wasmOut, ".") // #nosec G204 -- test builds its own temp fixture
	buildCmd.Dir = addonDir
	buildCmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0", "GOWORK=off")
	if buildOut, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("compile wasm-go template: %v\n%s", err, string(buildOut))
	}

	// 3. Pack + sign the WASM addon into a .bfp + .sig.json envelope.
	artifactsIn := filepath.Join(work, "dist")
	bfpPath := filepath.Join(artifactsIn, "community-sample.bfp")
	sigPath := bfpPath + ".sig.json"
	packOut, _, err := execCLI(t, "pack",
		"--bundle", filepath.Join(addonDir, "bundle.json"),
		"--manifest", filepath.Join(addonDir, "manifest.json"),
		"--wasm", wasmOut,
		"--out", bfpPath,
		"--sign-key", regKeyReport["private_key_file"],
		"--key-id", "reg-cli-1",
		"--author-key", authKeyReport["private_key_file"],
		"--author-kid", "auth-cli-1",
		"--checks-version", "cli-checks-1",
		"--envelope-out", sigPath,
	)
	if err != nil {
		t.Fatalf("pack wasm bfp: %v", err)
	}
	var packReport map[string]any
	if err := json.Unmarshal([]byte(packOut), &packReport); err != nil || packReport["plugin_id"] != "community-sample" {
		t.Fatalf("unexpected pack output: %s", packOut)
	}

	// Also pack a declarative skin addon into the same dist folder.
	declDir := filepath.Join(work, "sample-decl")
	if _, _, err := execCLI(t, "init", declDir, "--id", "community-theme", "--template", "declarative"); err != nil {
		t.Fatalf("init declarative: %v", err)
	}
	declBFP := filepath.Join(artifactsIn, "community-theme.bfp")
	if _, _, err := execCLI(t, "pack",
		"--bundle", filepath.Join(declDir, "bundle.json"),
		"--manifest", filepath.Join(declDir, "manifest.json"),
		"--out", declBFP,
	); err != nil {
		t.Fatalf("pack declarative bfp: %v", err)
	}

	// 4. Validate + Verify the signed .bfp (valid + tampered failure).
	valOut, _, err := execCLI(t, "validate", bfpPath)
	if err != nil {
		t.Fatalf("validate bfp: %v", err)
	}
	if !strings.Contains(valOut, `"kind": "bfp"`) {
		t.Fatalf("unexpected validate bfp output: %s", valOut)
	}

	verOut, _, err := execCLI(t, "verify", bfpPath,
		"--envelope", sigPath,
		"--pub-key", regKeyReport["public_key_file"],
		"--key-id", "reg-cli-1",
		"--author-pub-key", authKeyReport["public_key_file"],
		"--author-kid", "auth-cli-1",
		"--checks-version", "cli-checks-1",
	)
	if err != nil {
		t.Fatalf("verify valid bfp: %v", err)
	}
	if !strings.Contains(verOut, `"trust_state": "Trusted"`) {
		t.Fatalf("expected Trusted verify output, got: %s", verOut)
	}

	// Tampering with envelope must fail verify!
	badSigPath := filepath.Join(work, "tampered.sig.json")
	sigBytes, err := os.ReadFile(sigPath) // #nosec G304 -- test TempDir
	if err != nil {
		t.Fatal(err)
	}
	var envObj map[string]any
	_ = json.Unmarshal(sigBytes, &envObj)
	envObj["registry_countersignature"] = base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	tamperedRaw, _ := json.Marshal(envObj)
	if err := os.WriteFile(badSigPath, tamperedRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execCLI(t, "verify", bfpPath,
		"--envelope", badSigPath,
		"--pub-key", regKeyReport["public_key"],
		"--key-id", "reg-cli-1",
		"--author-pub-key", authKeyReport["public_key"],
		"--author-kid", "auth-cli-1",
		"--checks-version", "cli-checks-1",
	); err == nil {
		t.Fatal("expected verify to fail on tampered envelope")
	}

	// 5. Run the compiled WASM .bfp inside real wazero via `run` with config + persistent state-file!
	stateFile := filepath.Join(work, "state.json")
	runOut, _, err := execCLI(t, "run", bfpPath,
		"--op", "surface_query",
		"--input", `{"surfaceID":"browse","query":"aurora","mediaID":"media-42"}`,
		"--config", "greeting=Ahoy",
		"--state-file", stateFile,
	)
	if err != nil {
		t.Fatalf("run surface_query: %v", err)
	}
	if !strings.Contains(runOut, "Ahoy: aurora") || !strings.Contains(runOut, `"totalCalls": 1`) {
		t.Fatalf("unexpected run surface_query output: %s", runOut)
	}

	runActOut, _, err := execCLI(t, "run", bfpPath,
		"--op", "run_action",
		"--input", `{"actionID":"sync-now"}`,
		"--config", "greeting=Ahoy",
		"--state-file", stateFile,
	)
	if err != nil {
		t.Fatalf("run run_action: %v", err)
	}
	if !strings.Contains(runActOut, "Ahoy ran sync-now") {
		t.Fatalf("unexpected run_action output: %s", runActOut)
	}
	stateRaw, err := os.ReadFile(stateFile) // #nosec G304 -- test TempDir
	if err != nil || !strings.Contains(string(stateRaw), "last-run") {
		t.Fatalf("expected state-file to persist last-run key: err=%v raw=%s", err, string(stateRaw))
	}

	// 6. repo build -> serve via pluginserver.NewServer -> consume via plugin.AddonManager!
	repoDir := filepath.Join(work, "repo-out")
	repoOut, _, err := execCLI(t, "repo", "build", "--test-only",
		"--dir", artifactsIn,
		"--out", repoDir,
		"--base-url", "https://addons.example.invalid",
		"--sign-key", regKeyReport["private_key_file"],
		"--key-id", "reg-cli-1",
		"--author-key", authKeyReport["private_key_file"],
		"--author-kid", "auth-cli-1",
		"--checks-version", "cli-checks-1",
		"--allow-third-party",
	)
	if err != nil {
		t.Fatalf("repo build failed: %v", err)
	}
	if !strings.Contains(repoOut, `"entries": 2`) {
		t.Fatalf("unexpected repo build output: %s", repoOut)
	}

	regPub, err := loadPublicKey(regKeyReport["public_key"])
	if err != nil {
		t.Fatal(err)
	}
	authPub, err := loadPublicKey(authKeyReport["public_key"])
	if err != nil {
		t.Fatal(err)
	}

	ps, err := pluginserver.NewServer(pluginserver.ServerConfig{
		CatalogPath:     filepath.Join(repoDir, "catalog-index.v2.json"),
		RevocationsPath: filepath.Join(repoDir, "revocations.json"),
		ArtifactsDir:    filepath.Join(repoDir, "artifacts"),
		TrustedKeys:     map[string]ed25519.PublicKey{"reg-cli-1": regPub},
		AllowThirdParty: true,
	})
	if err != nil {
		t.Fatalf("pluginserver.NewServer on repo build output: %v", err)
	}
	defer func() { _ = ps.Close() }()

	srv := httptest.NewServer(ps.Handler())
	defer srv.Close()

	dataDir := filepath.Join(work, "core-data")
	inv, err := plugin.OpenInventory(filepath.Join(dataDir, "plugins", "inventory"), nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := plugin.NewAddonManager(dataDir, inv, plugin.PluginTrustRoots{
		Authors:        map[string]ed25519.PublicKey{"auth-cli-1": authPub},
		ChecksVersions: map[string]struct{}{"cli-checks-1": {}},
	})
	if _, err := mgr.SaveConfig(plugin.RegistryConfig{
		SchemaVersion: 1,
		Registries: []plugin.RegistrySource{{
			ID:              "cli-repo",
			Name:            "CLI Built Repo",
			BaseURL:         srv.URL,
			PublicKeys:      map[string]string{"reg-cli-1": regKeyReport["public_key"]},
			AuthorKeys:      map[string]string{"auth-cli-1": authKeyReport["public_key"]},
			ChecksVersion:   "cli-checks-1",
			AllowThirdParty: true,
			AllowLocal:      true,
			Enabled:         true,
		}},
	}); err != nil {
		t.Fatalf("AddonManager.SaveConfig: %v", err)
	}

	entries, stale, err := mgr.Catalog(ctx, "cli-repo", true)
	if err != nil || stale || len(entries) != 2 {
		t.Fatalf("AddonManager.Catalog = (%d entries, stale=%v, err=%v), want 2 entries", len(entries), stale, err)
	}

	installed, err := mgr.InstallFromCatalogWithOptions(ctx, plugin.CatalogInstallOptions{
		RegistryID: "cli-repo",
		PluginID:   "community-sample",
		Confirm:    true,
	})
	if err != nil {
		t.Fatalf("AddonManager.InstallFromCatalogWithOptions: %v", err)
	}
	if installed.Catalog == nil || installed.Catalog.PluginID != "community-sample" {
		t.Fatalf("unexpected installed entry: %+v", installed)
	}
}

// TestPackRefusesAManifestVersionThatDiffersFromTheBundle: the pack takes its
// version from bundle.json, so a manifest.json bumped alone must not be
// silently ignored (CORE-3968).
func TestPackRefusesAManifestVersionThatDiffersFromTheBundle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugin")
	if _, _, err := execCLI(t, "init", dir, "--id", "community-theme", "--template", "declarative"); err != nil {
		t.Fatalf("init: %v", err)
	}
	manifestPath := filepath.Join(dir, "manifest.json")
	raw, err := os.ReadFile(manifestPath) // #nosec G304 -- manifestPath is under t.TempDir()
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["version"] = "9.9.9"
	raw, err = json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = execCLI(t, "pack",
		"--bundle", filepath.Join(dir, "bundle.json"),
		"--manifest", manifestPath,
		"--out", filepath.Join(dir, "out.bfp"),
	)
	if err == nil || !strings.Contains(err.Error(), "9.9.9") {
		t.Fatalf("pack err = %v, want a version mismatch refusal", err)
	}
}
