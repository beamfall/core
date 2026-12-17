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
	"reflect"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/pluginserver"
	sdk "github.com/beamfall/plugin-sdk"
)

func TestParseTrustRootsJSONValidAndEmpty(t *testing.T) {
	empty, err := ParseTrustRootsJSON([]byte("{}"))
	if err != nil {
		t.Fatalf("ParseTrustRootsJSON({}): %v", err)
	}
	if !reflect.DeepEqual(empty, PluginTrustRoots{}) {
		t.Fatalf("empty roots = %#v, want zero PluginTrustRoots", empty)
	}

	authPub1, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	authPub2, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	regPub1, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	regPub2, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	raw, err := json.Marshal(map[string]any{
		"authors": map[string]string{
			"auth-official": base64.RawURLEncoding.EncodeToString(authPub1),
			"auth-partner":  base64.RawURLEncoding.EncodeToString(authPub2),
		},
		"registries": map[string]any{
			"reg-2026": map[string]any{
				"publicKey":      base64.RawURLEncoding.EncodeToString(regPub1),
				"checksVersions": []string{"checks-v1"},
			},
			"reg-2027": map[string]any{
				"publicKey":      base64.RawURLEncoding.EncodeToString(regPub2),
				"checksVersions": []string{"checks-v2"},
			},
		},
		"firstPartyAuthorKeyIDs": []string{"auth-official"},
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := ParseTrustRootsJSON(raw)
	if err != nil {
		t.Fatalf("ParseTrustRootsJSON(valid): %v", err)
	}
	if len(got.Authors) != 2 || !got.Authors["auth-official"].Equal(authPub1) || !got.Authors["auth-partner"].Equal(authPub2) {
		t.Fatalf("Authors = %#v", got.Authors)
	}
	if len(got.Registries) != 2 {
		t.Fatalf("Registries len = %d, want 2", len(got.Registries))
	}
	if !got.Registries["reg-2026"].PublicKey.Equal(regPub1) || len(got.Registries["reg-2026"].ChecksVersions) != 1 {
		t.Fatalf("reg-2026 = %#v", got.Registries["reg-2026"])
	}
	if _, ok := got.ChecksVersions["checks-v1"]; !ok {
		t.Fatalf("ChecksVersions missing checks-v1: %#v", got.ChecksVersions)
	}
	if _, ok := got.ChecksVersions["checks-v2"]; !ok {
		t.Fatalf("ChecksVersions missing checks-v2: %#v", got.ChecksVersions)
	}
	if _, ok := got.FirstPartyAuthorKeyIDs["auth-official"]; !ok || len(got.FirstPartyAuthorKeyIDs) != 1 {
		t.Fatalf("FirstPartyAuthorKeyIDs = %#v", got.FirstPartyAuthorKeyIDs)
	}
}

func TestParseTrustRootsJSONRejectsMalformedInputs(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubEnc := base64.RawURLEncoding.EncodeToString(pub)
	paddedEnc := base64.StdEncoding.EncodeToString(pub)

	cases := map[string]string{
		"empty":                  ``,
		"whitespace":             " \n\t ",
		"null":                   `null`,
		"array":                  `[]`,
		"string":                 `"hello"`,
		"trailing json":          `{}{}`,
		"unknown top field":      `{"extra":true}`,
		"unknown reg field":      `{"registries":{"r":{"publicKey":"` + pubEnc + `","checksVersions":["v1"],"extra":1}}}`,
		"dup top key":            `{"authors":{},"authors":{}}`,
		"dup author key":         `{"authors":{"a":"` + pubEnc + `","a":"` + pubEnc + `"}}`,
		"dup reg key":            `{"registries":{"r":{"publicKey":"` + pubEnc + `","checksVersions":["v1"]},"r":{"publicKey":"` + pubEnc + `","checksVersions":["v1"]}}}`,
		"null authors":           `{"authors":null}`,
		"null registries":        `{"registries":null}`,
		"null firstParty":        `{"firstPartyAuthorKeyIDs":null}`,
		"null reg entry":         `{"registries":{"r":null}}`,
		"null author value":      `{"authors":{"a":null}}`,
		"bad base64":             `{"authors":{"a":"not-base64!!!"}}`,
		"padded std base64":      `{"authors":{"a":"` + paddedEnc + `"}}`,
		"short key":              `{"authors":{"a":"` + base64.RawURLEncoding.EncodeToString([]byte("short")) + `"}}`,
		"empty author kid":       `{"authors":{"":"` + pubEnc + `"}}`,
		"whitespace author kid":  `{"authors":{" a ":"` + pubEnc + `"}}`,
		"whitespace author val":  `{"authors":{"a":" ` + pubEnc + `"}}`,
		"0 checksVersions":       `{"registries":{"r":{"publicKey":"` + pubEnc + `","checksVersions":[]}}}`,
		"2 checksVersions":       `{"registries":{"r":{"publicKey":"` + pubEnc + `","checksVersions":["v1","v2"]}}}`,
		"empty checksVersion":    `{"registries":{"r":{"publicKey":"` + pubEnc + `","checksVersions":[""]}}}`,
		"dangling firstParty":    `{"authors":{"a":"` + pubEnc + `"},"firstPartyAuthorKeyIDs":["missing"]}`,
		"duplicate firstParty":   `{"authors":{"a":"` + pubEnc + `"},"firstPartyAuthorKeyIDs":["a","a"]}`,
		"empty firstParty entry": `{"authors":{"a":"` + pubEnc + `"},"firstPartyAuthorKeyIDs":[""]}`,
	}

	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseTrustRootsJSON([]byte(raw)); err == nil {
				t.Fatalf("ParseTrustRootsJSON(%s) unexpectedly succeeded", name)
			}
		})
	}
}

func TestTrustRootsFileEnvAndOfficialOverride(t *testing.T) {
	origJSON := officialTrustRootsJSON
	t.Cleanup(func() { officialTrustRootsJSON = origJSON })

	// Empty compiled-in trust roots and unset env var yield empty PluginTrustRoots{}.
	officialTrustRootsJSON = ""
	t.Setenv(EnvPluginTrustRootsFile, "")
	roots, err := DefaultTrustRoots()
	if err != nil {
		t.Fatalf("DefaultTrustRoots(empty): %v", err)
	}
	if !reflect.DeepEqual(roots, PluginTrustRoots{}) {
		t.Fatalf("DefaultTrustRoots(empty) = %#v, want zero", roots)
	}

	// Compiled-in officialTrustRootsJSON is parsed by OfficialTrustRoots and DefaultTrustRoots.
	pubBuiltin, _, _ := ed25519.GenerateKey(nil)
	officialTrustRootsJSON = `{"authors":{"builtin-author":"` + base64.RawURLEncoding.EncodeToString(pubBuiltin) + `"},"firstPartyAuthorKeyIDs":["builtin-author"]}`
	roots, err = DefaultTrustRoots()
	if err != nil {
		t.Fatalf("DefaultTrustRoots(ldflags): %v", err)
	}
	if !roots.Authors["builtin-author"].Equal(pubBuiltin) {
		t.Fatalf("expected builtin-author from officialTrustRootsJSON")
	}

	// Malformed compiled-in JSON fails closed.
	officialTrustRootsJSON = `{"bad":`
	if _, err := OfficialTrustRoots(); err == nil {
		t.Fatal("OfficialTrustRoots accepted malformed JSON")
	}

	// Env override wins over compiled-in officialTrustRootsJSON.
	pubFile, _, _ := ed25519.GenerateKey(nil)
	regFile, _, _ := ed25519.GenerateKey(nil)
	overridePath := filepath.Join(t.TempDir(), "roots.json")
	overrideRaw := `{"authors":{"file-author":"` + base64.RawURLEncoding.EncodeToString(pubFile) + `"},"registries":{"file-reg":{"publicKey":"` + base64.RawURLEncoding.EncodeToString(regFile) + `","checksVersions":["v1"]}},"firstPartyAuthorKeyIDs":["file-author"]}`
	if err := os.WriteFile(overridePath, []byte(overrideRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvPluginTrustRootsFile, overridePath)
	roots, err = DefaultTrustRoots()
	if err != nil {
		t.Fatalf("DefaultTrustRoots(env file): %v", err)
	}
	if _, ok := roots.Authors["builtin-author"]; ok {
		t.Fatal("env override should replace compiled-in trust roots")
	}
	if !roots.Authors["file-author"].Equal(pubFile) || !roots.Registries["file-reg"].PublicKey.Equal(regFile) {
		t.Fatalf("env override roots mismatch: %#v", roots)
	}

	// Missing or malformed override file fails loudly.
	t.Setenv(EnvPluginTrustRootsFile, filepath.Join(t.TempDir(), "missing.json"))
	if _, err := DefaultTrustRoots(); err == nil {
		t.Fatal("DefaultTrustRoots accepted missing file")
	}
	badFile := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badFile, []byte(`{"registries":{"r":{"checksVersions":[]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvPluginTrustRootsFile, badFile)
	if _, err := DefaultTrustRoots(); err == nil {
		t.Fatal("DefaultTrustRoots accepted malformed file")
	}
}

func TestDefaultRegistryConfigAndOfficialSignedInstallFromFileRoots(t *testing.T) {
	ctx := context.Background()

	// Empty roots stay fail-closed with no default registries.
	emptyCfg := DefaultRegistryConfig(PluginTrustRoots{})
	if emptyCfg.SchemaVersion != registryConfigSchemaVersion || len(emptyCfg.Registries) != 0 {
		t.Fatalf("DefaultRegistryConfig(empty) = %#v", emptyCfg)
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
		regKeyID      = "official-reg-2026"
		authKeyID     = "official-author-2026"
		checksVersion = "checks-v1"
	)

	rootsDoc, err := json.Marshal(map[string]any{
		"authors": map[string]string{
			authKeyID: base64.RawURLEncoding.EncodeToString(authPub),
		},
		"registries": map[string]any{
			regKeyID: map[string]any{
				"publicKey":      base64.RawURLEncoding.EncodeToString(regPub),
				"checksVersions": []string{checksVersion},
			},
		},
		"firstPartyAuthorKeyIDs": []string{authKeyID},
	})
	if err != nil {
		t.Fatal(err)
	}
	rootsPath := filepath.Join(t.TempDir(), "trust-roots.json")
	if err := os.WriteFile(rootsPath, rootsDoc, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvPluginTrustRootsFile, rootsPath)

	roots, err := DefaultTrustRoots()
	if err != nil {
		t.Fatalf("DefaultTrustRoots: %v", err)
	}

	// Build a signed official plugin artifact + catalog + revocations served via pluginserver.
	bundle := inventoryBundle("archive")
	bundle.Version = "3.0.0"
	bundle.SDKFloor = sdk.Version
	bundle.SDKCeiling = sdk.Version
	artifact := inventoryArtifact(t, bundle)
	sum := sha256.Sum256(artifact)
	hexSum := hex.EncodeToString(sum[:])
	delivery := "archive-3.0.0.json"
	envBytes := buildCountersignedEnvelope(t, string(bundle.ID), bundle.Version, hexSum, authKeyID, authPriv, regKeyID, regPriv, checksVersion)

	serverDir := t.TempDir()
	artDir := filepath.Join(serverDir, "artifacts")
	if err := os.MkdirAll(artDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artDir, delivery), artifact, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artDir, delivery+".sig.json"), envBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	catPath := filepath.Join(serverDir, "catalog-index.v2.json")
	if err := os.WriteFile(catPath, buildManagerTestCatalog(t, regPriv, regKeyID, 1, bundle.ID, bundle.Version, delivery, hexSum, revPub, revPriv), 0o600); err != nil {
		t.Fatal(err)
	}
	revPath := filepath.Join(serverDir, "revocations.json")
	if err := os.WriteFile(revPath, signedRevocationJSON(t, regPriv, regKeyID, 1, nil), 0o600); err != nil {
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
	inv, err := OpenInventory(invDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewAddonManager(dataDir, inv, roots)

	// Without registries.json on disk, Config() seeds beamfall-official from roots.
	defaultCfg, err := mgr.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if len(defaultCfg.Registries) != 1 {
		t.Fatalf("defaultCfg.Registries = %#v, want 1 official source", defaultCfg.Registries)
	}
	defReg := defaultCfg.Registries[0]
	if defReg.ID != DefaultOfficialRegistryID || defReg.Name != DefaultOfficialRegistryName ||
		defReg.BaseURL != DefaultOfficialRegistryBaseURL || defReg.CatalogURL != CatalogURL ||
		defReg.RevocationsURL != RevocationsURL || !defReg.Enabled || defReg.AllowThirdParty || defReg.AllowUnsigned {
		t.Fatalf("unexpected seeded official registry: %#v", defReg)
	}
	if !mgr.IsOfficialRegistry(defReg) {
		t.Fatal("expected seeded default registry to satisfy IsOfficialRegistry() == true")
	}

	// Changing official URLs to a non-official host must fail IsOfficialRegistry, even
	// when keeping PublicKeys intact.
	spoofURLSrc := defReg
	spoofURLSrc.BaseURL = srv.URL
	spoofURLSrc.CatalogURL = srv.URL + "/catalog-index.v2.json"
	spoofURLSrc.RevocationsURL = srv.URL + "/revocations.json"
	if mgr.IsOfficialRegistry(spoofURLSrc) {
		t.Fatal("expected modified-URL source to fail IsOfficialRegistry() == false")
	}

	// Empty PublicKeys must also fail IsOfficialRegistry on any URL.
	noKeysSrc := defReg
	noKeysSrc.PublicKeys = nil
	if mgr.IsOfficialRegistry(noKeysSrc) {
		t.Fatal("expected empty-PublicKeys source to fail IsOfficialRegistry() == false")
	}

	// Route the official registry URL constants through our local httptest pluginserver
	// so bundled file roots perform all verification against the real official URLs.
	mgr.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if strings.HasSuffix(req.URL.Path, ".json") && strings.Contains(req.URL.Path, "catalog-index") && req.URL.Path != "/catalog-index.full.v2.json" {
				t.Errorf("unexpected official catalog: %s", req.URL.Path)
			}
			clone := req.Clone(req.Context())
			clone.URL.Scheme = "http"
			clone.URL.Host = strings.TrimPrefix(srv.URL, "http://")
			// The test pluginserver exposes only the generic schema 2 path.
			if req.URL.String() == CatalogURL {
				clone.URL.Path = "/catalog-index.v2.json"
			}
			return http.DefaultTransport.RoundTrip(clone)
		}),
	})
	// Simulate a configuration saved by a pre-expansion server.
	defReg.CatalogURL = legacyCatalogURL
	if _, err := mgr.SaveConfig(RegistryConfig{
		SchemaVersion: 1,
		Registries:    []RegistrySource{defReg},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	entries, _, err := mgr.Catalog(ctx, DefaultOfficialRegistryID, true)
	if err != nil || len(entries) != 1 || !entries[0].Official {
		t.Fatalf("Catalog = (%#v, %v), want 1 Official entry", entries, err)
	}

	staged, err := mgr.InstallFromCatalog(ctx, DefaultOfficialRegistryID, string(bundle.ID), bundle.Version)
	if err != nil {
		t.Fatalf("InstallFromCatalog: %v", err)
	}
	if staged.Provenance != ProvenanceFirstParty || staged.Trust.State != PluginTrusted {
		t.Fatalf("staged standing = (%q, %q), want (First-Party, Trusted)", staged.Provenance, staged.Trust.State)
	}

	restartedInv, err := OpenInventory(invDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	appliedBundles, applied, err := restartedInv.Apply()
	if err != nil || !applied {
		t.Fatalf("Apply = (%d, %v, %v)", len(appliedBundles), applied, err)
	}
	standings, err := restartedInv.ActiveStandings()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := NewInventoryRegistry(appliedBundles, nil, standings)
	if err != nil {
		t.Fatal(err)
	}
	if !reg.IsOfficialSigned(bundle.ID) {
		t.Fatal("expected signed official plugin installed via DefaultTrustRoots to report Registry.IsOfficialSigned() == true")
	}

	// Also prove DefaultRegistryConfig URL constants route directly when transport maps registry.beamfall.com.
	_ = os.Remove(filepath.Join(dataDir, "plugins", "registries.json"))
	mgr.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			clone := req.Clone(req.Context())
			clone.URL.Scheme = "http"
			clone.URL.Host = strings.TrimPrefix(srv.URL, "http://")
			// The test pluginserver exposes only the generic schema 2 path.
			if req.URL.String() == CatalogURL {
				clone.URL.Path = "/catalog-index.v2.json"
			}
			return http.DefaultTransport.RoundTrip(clone)
		}),
	})
	defaultEntries, _, err := mgr.Catalog(ctx, "", true)
	if err != nil || len(defaultEntries) != 1 || !defaultEntries[0].Official || defaultEntries[0].RegistryID != DefaultOfficialRegistryID {
		t.Fatalf("default-seeded official Catalog = (%#v, %v)", defaultEntries, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestTrustRootsValidateRejectsMultiVersionRegistryRoot(t *testing.T) {
	multi := PluginTrustRoots{Registries: map[string]RegistryTrustRoot{
		"registry": {ChecksVersions: map[string]struct{}{"v1": {}, "v2": {}}},
	}}
	if err := multi.Validate(); !errors.Is(err, ErrMultiVersionRegistryRoot) {
		t.Fatalf("multi-version root error = %v, want ErrMultiVersionRegistryRoot", err)
	}
	single := PluginTrustRoots{Registries: map[string]RegistryTrustRoot{
		"registry": {ChecksVersions: map[string]struct{}{"v1": {}}},
	}}
	if err := single.Validate(); err != nil {
		t.Fatalf("single-version root: %v", err)
	}
	if err := (PluginTrustRoots{}).Validate(); err != nil {
		t.Fatalf("empty roots: %v", err)
	}
}
