package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

func TestConsolePrewarmConfigAdminAuthAndRoundTrip(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	srv.prewarmEnvMode = "metadata"

	serve := func(method string, body string, setup func(*http.Request)) *httptest.ResponseRecorder {
		var req *http.Request
		if body == "" {
			req = httptest.NewRequest(method, "/api/console/prewarm-config", nil)
		} else {
			req = newJSONRequest(method, "/api/console/prewarm-config", strings.NewReader(body))
		}
		if setup != nil {
			setup(req)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. Unauthenticated -> 401.
	if rec := serve(http.MethodGet, "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous GET = %d, want 401: %s", rec.Code, rec.Body.String())
	}

	// 2. Viewer session -> 403.
	if rec := serve(http.MethodGet, "", authorizeViewer); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer GET = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// 3. Scoped developer key -> 403.
	adminKey := mintKey(t, st, "admin-key", "", store.ScopeReadCatalog, store.ScopeIngest)
	if rec := serve(http.MethodGet, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+adminKey)
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("api key GET = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// 4. PUT without CSRF header -> 403.
	if rec := serve(http.MethodPut, `{"mode":"off","pluginModes":{}}`, authorizeManager); rec.Code != http.StatusForbidden {
		t.Fatalf("PUT without CSRF = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// 5. Manager admin GET -> 200 with defaults and envOverride.
	rec := serve(http.MethodGet, "", authorizeManager)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin GET = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var got prewarmConfigPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Mode != store.PrewarmModeTranscode || got.EnvOverride != store.PrewarmModeMetadata || len(got.PluginModes) != 0 {
		t.Fatalf("initial GET = %+v", got)
	}

	// 6. Manager admin PUT with CSRF -> 200, persists and reads back.
	putBody := `{"mode":"metadata","pluginModes":{"movies":"transcode","music":"off","familyarchive":"off"}}`
	rec = serve(http.MethodPut, putBody, func(r *http.Request) {
		authorizeManager(r)
		r.Header.Set(auth.CSRFHeader, "1")
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("admin PUT = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Mode != store.PrewarmModeMetadata || got.PluginModes["movies"] != store.PrewarmModeTranscode || got.PluginModes["archive"] != store.PrewarmModeOff {
		t.Fatalf("PUT response = %+v", got)
	}

	// Read back via GET.
	rec = serve(http.MethodGet, "", authorizeManager)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin GET after PUT = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Mode != store.PrewarmModeMetadata || got.PluginModes["music"] != store.PrewarmModeOff {
		t.Fatalf("GET after PUT = %+v", got)
	}

	// 7. Invalid mode / unknown fields -> 400.
	for _, badBody := range []string{
		`{"mode":"bogus","pluginModes":{}}`,
		`{"mode":"off","pluginModes":{"movies":"nope"}}`,
		`{"mode":"off","extra":true}`,
	} {
		rec = serve(http.MethodPut, badBody, func(r *http.Request) {
			authorizeManager(r)
			r.Header.Set(auth.CSRFHeader, "1")
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("bad PUT %s = %d, want 400: %s", badBody, rec.Code, rec.Body.String())
		}
	}
}
