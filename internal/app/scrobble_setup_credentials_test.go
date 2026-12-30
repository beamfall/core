package app

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/apptest/plugintest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	scrobble "github.com/beamfall/plugin-sdk/scrobble"
)

// Test-only credential values: never real keys.
const (
	setupScrobbleKey    = "test-key-value" // #nosec G101 -- test fixture, not a credential.
	setupScrobbleSecret = "test-secret"    // #nosec G101 -- test fixture, not a credential.
)

type setupScrobbleAdapter struct{ service scrobble.Service }

func (a setupScrobbleAdapter) Service() scrobble.Service                     { return a.service }
func (setupScrobbleAdapter) Class() scrobble.MediaClass                      { return scrobble.ClassAudio }
func (setupScrobbleAdapter) IdentitySchemes() []string                       { return []string{"test"} }
func (setupScrobbleAdapter) DeclaredEndpoints() []string                     { return []string{"https://scrobble.example"} }
func (setupScrobbleAdapter) Submit(context.Context, scrobble.Scrobble) error { return nil }

// pairFactoryCall is what a key-and-secret factory saw: the refs it was given,
// whether the values it resolved match the fixture, and its client.
type pairFactoryCall struct {
	cfg     scrobble.AdapterConfig
	matched bool
	client  scrobble.Doer
}

// pairFactory mirrors the Last.fm factory: it needs both halves and fails on
// either one missing.
func pairFactory(calls *[]pairFactoryCall) scrobble.AdapterFactory {
	return func(client scrobble.Doer, cfg scrobble.AdapterConfig, secrets scrobble.SecretSource) (scrobble.Adapter, error) {
		key, err := secrets.Secret(cfg.APIKeyRef)
		if err != nil {
			return nil, err
		}
		secret, err := secrets.Secret(cfg.APISecretRef)
		if err != nil {
			return nil, err
		}
		*calls = append(*calls, pairFactoryCall{cfg: cfg, matched: key == setupScrobbleKey && secret == setupScrobbleSecret, client: client})
		return setupScrobbleAdapter{service: cfg.Service}, nil
	}
}

const setupScrobblePlugin = "music-test"

func setupScrobbleRegistry(t *testing.T, ids ...string) *plugin.Registry {
	t.Helper()
	bundles := make([]plugin.Bundle, 0, len(ids))
	for _, id := range ids {
		bundles = append(bundles, plugintest.Compatible(plugin.Bundle{
			ID:          plugin.ID(id),
			Version:     "1.0.0",
			DisplayName: plugin.L("Scrobble"),
			MediaLabel:  plugin.L("Item"),
			Layouts:     []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		}))
	}
	registry, err := plugin.NewBuiltinRegistry(bundles)
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func setupScrobbleHook(calls *[]pairFactoryCall) ScrobbleAdapterHook {
	return ScrobbleAdapterHook{
		PluginID:  setupScrobblePlugin,
		Service:   "pair-service",
		Factory:   pairFactory(calls),
		SetupRefs: scrobble.AdapterConfig{APIKeyRef: "pair-api-key", APISecretRef: "pair-api-secret"}, // #nosec G101 -- secret-store ref names, not credentials.
	}
}

func setScrobbleSecret(t *testing.T, files secretSetter, ref, value string) {
	t.Helper()
	if err := files.SetSecret(ref, value); err != nil {
		t.Fatal(err)
	}
}

// The adapter refs resolve from the plugin's server setup credentials in the
// store: both halves set activates the adapter through an origin-guarded
// client, half a pair or an unscoped file alone leaves it dormant (CORE-4278).
func TestScrobbleAdapterActivatesFromPluginSetupCredentials(t *testing.T) {
	t.Parallel()
	cfg := migratedTestConfig(t)
	st, err := store.Open(t.Context(), cfg.DataDir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	files := secretFiles{dir: filepath.Join(cfg.DataDir, "secrets")}
	scoped := pluginSecrets{pluginID: setupScrobblePlugin, source: files}
	registry := setupScrobbleRegistry(t, setupScrobblePlugin)
	var calls []pairFactoryCall
	hooks := []ScrobbleAdapterHook{setupScrobbleHook(&calls)}

	// Unscoped files with the same names are not the plugin's setup credentials.
	setScrobbleSecret(t, files, "pair-api-key", setupScrobbleKey)
	setScrobbleSecret(t, files, "pair-api-secret", setupScrobbleSecret)
	dispatcher, err := buildScrobbleDispatcher(cfg, st, nil, registry, hooks)
	if err != nil || dispatcher != nil || len(calls) != 0 {
		t.Fatalf("unscoped files only: dispatcher=%v err=%v factory calls=%d, want dormant", dispatcher != nil, err, len(calls))
	}

	setScrobbleSecret(t, scoped, "pair-api-key", setupScrobbleKey)
	dispatcher, err = buildScrobbleDispatcher(cfg, st, nil, registry, hooks)
	if err != nil || dispatcher != nil || len(calls) != 0 {
		t.Fatalf("half a pair: dispatcher=%v err=%v factory calls=%d, want dormant", dispatcher != nil, err, len(calls))
	}

	setScrobbleSecret(t, scoped, "pair-api-secret", setupScrobbleSecret)
	dispatcher, err = buildScrobbleDispatcher(cfg, st, nil, registry, hooks)
	if err != nil || dispatcher == nil {
		t.Fatalf("both halves: dispatcher=%v err=%v, want active", dispatcher != nil, err)
	}
	if descriptors := dispatcher.AdapterDescriptors(); len(descriptors) != 1 || descriptors[0].Service != "pair-service" {
		t.Fatalf("adapter descriptors = %+v, want pair-service", descriptors)
	}
	if len(calls) != 1 || !calls[0].matched || calls[0].cfg.APIKeyRef != "pair-api-key" || calls[0].cfg.APISecretRef != "pair-api-secret" || calls[0].cfg.Service != "pair-service" {
		t.Fatalf("factory calls = %d (refs %+v), want one resolving the scoped pair", len(calls), refsOnly(calls))
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://undeclared.example/scrobble", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := calls[0].client.Do(req); err == nil || !strings.Contains(err.Error(), "not declared") {
		t.Fatalf("undeclared origin through the setup adapter's client: err = %v, want refusal", err)
	}

	// An inactive plugin's hook activates nothing.
	calls = nil
	dispatcher, err = buildScrobbleDispatcher(cfg, st, nil, setupScrobbleRegistry(t, "other"), hooks)
	if err != nil || dispatcher != nil || len(calls) != 0 {
		t.Fatalf("inactive plugin: dispatcher=%v err=%v factory calls=%d, want dormant", dispatcher != nil, err, len(calls))
	}
}

// scrobble-adapters.json and its unscoped secret files keep working unchanged,
// and an adapter it lists is not built a second time from the setup store.
func TestScrobbleAdaptersFileStillWinsOverSetupCredentials(t *testing.T) {
	t.Parallel()
	cfg := migratedTestConfig(t)
	st, err := store.Open(t.Context(), cfg.DataDir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	files := secretFiles{dir: filepath.Join(cfg.DataDir, "secrets")}
	setScrobbleSecret(t, files, "operator-key", setupScrobbleKey)
	setScrobbleSecret(t, files, "operator-secret", setupScrobbleSecret)
	scoped := pluginSecrets{pluginID: setupScrobblePlugin, source: files}
	setScrobbleSecret(t, scoped, "pair-api-key", "other-key")
	setScrobbleSecret(t, scoped, "pair-api-secret", "other-secret")
	config := `{"adapters":[{"service":"pair-service","api_key_ref":"operator-key","api_secret_ref":"operator-secret"}],"max_attempts":2}`
	if err := os.WriteFile(filepath.Join(cfg.DataDir, "scrobble-adapters.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls []pairFactoryCall
	dispatcher, err := buildScrobbleDispatcher(cfg, st, nil, setupScrobbleRegistry(t, setupScrobblePlugin), []ScrobbleAdapterHook{setupScrobbleHook(&calls)})
	if err != nil || dispatcher == nil {
		t.Fatalf("dispatcher=%v err=%v, want the file's adapter", dispatcher != nil, err)
	}
	if len(calls) != 1 || !calls[0].matched || calls[0].cfg.APIKeyRef != "operator-key" {
		t.Fatalf("factory calls = %d (refs %+v), want one from scrobble-adapters.json", len(calls), refsOnly(calls))
	}
}

func TestScrobbleSetupCredentialPairsAndClaims(t *testing.T) {
	t.Parallel()
	var calls []pairFactoryCall
	hooks := []ScrobbleAdapterHook{
		setupScrobbleHook(&calls),
		{PluginID: "film-test", Service: "single", Factory: pairFactory(&calls), SetupRefs: scrobble.AdapterConfig{ClientIDRef: "single-client-id"}},
		{PluginID: setupScrobblePlugin, Service: "no-operator-secret", Factory: pairFactory(&calls)},
	}
	pairs := setupCredentialPairs(hooks)
	for ref, partner := range podcastIndexCredentialPairs {
		if pairs[ref] != partner {
			t.Fatalf("pairs[%q] = %q, want %q", ref, pairs[ref], partner)
		}
	}
	if pairs["pair-api-key"] != "pair-api-secret" || pairs["pair-api-secret"] != "pair-api-key" || len(pairs) != len(podcastIndexCredentialPairs)+2 {
		t.Fatalf("pairs = %v, want the podcast pair plus the scrobble key pair", pairs)
	}
	claims := scrobbleCredentialRefClaims(hooks)
	if got := claims[setupScrobblePlugin]; len(got) != 2 || got[0] != "pair-api-key" || got[1] != "pair-api-secret" {
		t.Fatalf("claims[%s] = %v", setupScrobblePlugin, got)
	}
	if got := claims["film-test"]; len(got) != 1 || got[0] != "single-client-id" {
		t.Fatalf("claims[film-test] = %v", got)
	}
}

func refsOnly(calls []pairFactoryCall) []scrobble.AdapterConfig {
	refs := make([]scrobble.AdapterConfig, 0, len(calls))
	for _, call := range calls {
		refs = append(refs, call.cfg)
	}
	return refs
}
