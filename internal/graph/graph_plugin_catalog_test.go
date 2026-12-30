//go:build !beamfall_appstore

package graph

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestFetchPluginRegistryKeys(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)

	inv, err := plugin.OpenInventory(filepath.Join(t.TempDir(), "inventory"), nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := plugin.NewAddonManager(t.TempDir(), inv, plugin.PluginTrustRoots{})
	handler.SetAddonManager(mgr)

	// Non-admin viewer session is denied Console admin access.
	_, errs := post(t, handler,
		`{"query":"query K($url: String!) { fetchPluginRegistryKeys(url: $url) { kid publicKey } }","variables":{"url":"https://registry.example"}}`,
		authorizeViewer)
	if len(errs) == 0 {
		t.Fatal("expected viewer session to be rejected for fetchPluginRegistryKeys")
	}

	openManagerAdminSession(t, st)

	// Blank URL fails cleanly with client error.
	_, errs = post(t, handler,
		`{"query":"query K($url: String!) { fetchPluginRegistryKeys(url: $url) { kid publicKey } }","variables":{"url":"   "}}`,
		authorizeManager)
	if len(errs) == 0 || !strings.Contains(errs[0].Message, "url is required") {
		t.Fatalf("blank url errs = %#v, want url required client error", errs)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/keys.json" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{
				{
					"key_id":     "key-b",
					"algorithm":  "Ed25519",
					"public_key": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
				},
				{
					"key_id":     "key-a",
					"algorithm":  "Ed25519",
					"public_key": "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB",
				},
			},
		})
	}))
	defer srv.Close()

	// Without allowLocal, loopback registry key discovery is blocked.
	if _, errs := post(t, handler,
		`{"query":"query K($url: String!) { fetchPluginRegistryKeys(url: $url) { kid publicKey } }","variables":{"url":"`+srv.URL+`"}}`,
		authorizeManager); len(errs) == 0 {
		t.Fatal("expected fetchPluginRegistryKeys against loopback without allowLocal to fail")
	}

	data, errs := post(t, handler,
		`{"query":"query K($url: String!, $allowLocal: Boolean) { fetchPluginRegistryKeys(url: $url, allowLocal: $allowLocal) { kid publicKey } }","variables":{"url":"`+srv.URL+`","allowLocal":true}}`,
		authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("fetchPluginRegistryKeys errs = %#v", errs)
	}
	var keys []PluginRegistryKeyInfo
	mustUnmarshal(t, data["fetchPluginRegistryKeys"], &keys)
	if len(keys) != 2 || keys[0].KID != "key-a" || keys[1].KID != "key-b" {
		t.Fatalf("fetchPluginRegistryKeys = %#v, want sorted [key-a key-b]", keys)
	}
}

func TestPluginCatalogDomainErrorsAndAgentTokenDenial(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	inv, err := plugin.OpenInventory(filepath.Join(t.TempDir(), "inventory"), nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := plugin.NewAddonManager(t.TempDir(), inv, plugin.PluginTrustRoots{})
	handler.SetAddonManager(mgr)
	openManagerAdminSession(t, st)

	// Invalid registry config returns sanitized client error without internal paths.
	_, errs := post(t, handler,
		`{"query":"mutation S($registries:[PluginRegistryInput!]){ setPluginRegistries(registries:$registries){ offlineMode } }","variables":{"registries":[{"id":"bad id","name":"Bad","baseURL":"https://registry.example"}]}}`,
		authorizeManager)
	if len(errs) == 0 || errs[0].Message != "invalid plugin registry configuration" {
		t.Fatalf("invalid setPluginRegistries errs = %#v", errs)
	}

	// Unknown plugin removal maps to sanitized client error.
	_, errs = post(t, handler,
		`{"query":"mutation R($id:String!,$confirm:Boolean!){ removeInstalledPlugin(pluginID:$id,confirm:$confirm){ pluginID } }","variables":{"id":"nonexistent","confirm":true}}`,
		authorizeManager)
	if len(errs) == 0 || errs[0].Message != "unknown plugin" {
		t.Fatalf("unknown removeInstalledPlugin errs = %#v", errs)
	}

	// Rollback with empty history maps to sanitized client error.
	_, errs = post(t, handler,
		`{"query":"mutation B($confirm:Boolean!){ rollbackPlugin(confirm:$confirm){ version } }","variables":{"confirm":true}}`,
		authorizeManager)
	if len(errs) == 0 || errs[0].Message != "no prior plugin inventory snapshot available for rollback" {
		t.Fatalf("empty rollbackPlugin errs = %#v", errs)
	}

	// Verify agent tokens are denied all plugin catalog/outbound/hot-reload operations.
	for _, field := range []string{
		"installpluginfromcatalog",
		"sideloadplugin",
		"removeinstalledplugin",
		"rollbackplugin",
		"applystagedplugins",
		"setpluginregistries",
		"setpluginoutboundorigin",
		"setpluginlocaloutboundorigin",
		"fetchpluginregistrykeys",
	} {
		if !agentTokenDenied[field] {
			t.Errorf("agentTokenDenied missing %q", field)
		}
	}
}

func TestPluginCatalogInstallSideloadAndApplyStaged(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	inv, err := plugin.OpenInventory(filepath.Join(t.TempDir(), "inventory"), nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := plugin.NewAddonManager(t.TempDir(), inv, plugin.PluginTrustRoots{})
	handler.SetAddonManager(mgr)
	openManagerAdminSession(t, st)

	_, errs := post(t, handler,
		`{"query":"mutation I($id:String!,$confirm:Boolean!){ installPluginFromCatalog(pluginID:$id,confirm:$confirm){ pluginID } }","variables":{"id":"nonexistent","confirm":true}}`,
		authorizeManager)
	if len(errs) == 0 {
		t.Fatal("expected error for unknown installPluginFromCatalog pluginID")
	}

	_, errs = post(t, handler,
		`{"query":"mutation L($payload:String!,$confirm:Boolean!){ sideloadPlugin(artifactBase64:$payload,confirm:$confirm){ pluginID } }","variables":{"payload":"not-valid-base64!!!","confirm":true}}`,
		authorizeManager)
	if len(errs) == 0 {
		t.Fatal("expected error for invalid sideloadPlugin payload")
	}

	if !isAppStoreBuild {
		_, errs := post(t, handler,
			`{"query":"mutation A{ applyStagedPlugins{ applied } }"}`,
			authorizeManager)
		if len(errs) == 0 || errs[0].Message != "plugin hot reload is unavailable on this server" {
			t.Fatalf("applyStagedPlugins errs = %#v", errs)
		}
	}
}

func TestSetPluginRegistriesPreservesAllowLocalWhenOmitted(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	inv, err := plugin.OpenInventory(filepath.Join(t.TempDir(), "inventory"), nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := plugin.NewAddonManager(t.TempDir(), inv, plugin.PluginTrustRoots{})
	handler.SetAddonManager(mgr)
	openManagerAdminSession(t, st)

	if _, err := mgr.SaveConfig(plugin.RegistryConfig{
		Registries: []plugin.RegistrySource{{
			ID:         "lan-reg",
			Name:       "LAN",
			BaseURL:    "https://lan.example.local",
			AllowLocal: true,
			Enabled:    true,
		}},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	// Saving the registry from an older client that omits allowLocal must keep it enabled.
	data, errs := post(t, handler,
		`{"query":"mutation S($registries:[JSON!]){ setPluginRegistries(registries:$registries){ registries { id allowLocal } } }","variables":{"registries":[{"id":"lan-reg","name":"LAN Updated","baseURL":"https://lan.example.local","enabled":true}]}}`,
		authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("setPluginRegistries omit errs = %#v", errs)
	}
	var cfg PluginRegistryConfigInfo
	mustUnmarshal(t, data["setPluginRegistries"], &cfg)
	if len(cfg.Registries) != 1 || !cfg.Registries[0].AllowLocal {
		t.Fatalf("registries after omitting allowLocal = %#v, want allowLocal=true", cfg.Registries)
	}

	// Explicit allowLocal=false clears it.
	data, errs = post(t, handler,
		`{"query":"mutation S($registries:[JSON!]){ setPluginRegistries(registries:$registries){ registries { id allowLocal } } }","variables":{"registries":[{"id":"lan-reg","name":"LAN Updated","baseURL":"https://lan.example.local","allowLocal":false,"enabled":true}]}}`,
		authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("setPluginRegistries false errs = %#v", errs)
	}
	mustUnmarshal(t, data["setPluginRegistries"], &cfg)
	if len(cfg.Registries) != 1 || cfg.Registries[0].AllowLocal {
		t.Fatalf("registries after allowLocal=false = %#v, want allowLocal=false", cfg.Registries)
	}
}
