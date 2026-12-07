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
			"keys": map[string]string{
				"key-b": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
				"key-a": "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB",
			},
		})
	}))
	defer srv.Close()

	data, errs := post(t, handler,
		`{"query":"query K($url: String!) { fetchPluginRegistryKeys(url: $url) { kid publicKey } }","variables":{"url":"`+srv.URL+`"}}`,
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
