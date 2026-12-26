package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

func TestServerEndpointsRejectScopedAPIKey(t *testing.T) {
	srv, st := newTestServerWithStore(t)
	_, apiKey, err := st.CreateScopedAPIKey(t.Context(), "read-key", []store.APIScope{store.ScopeReadCatalog}, "", time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateScopedAPIKey: %v", err)
	}
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "folder-artwork", method: http.MethodGet, path: "/api/media/folder-artwork/library-local/token-1"},
		{name: "playback-info", method: http.MethodPost, path: "/api/playback-info", body: `{"mediaID":"media-alpha"}`},
		{name: "playback-prewarm", method: http.MethodPost, path: "/api/playback-prewarm", body: `{"mediaID":"media-alpha"}`},
		{name: "resolve-player-spec", method: http.MethodPost, path: "/api/player-spec/resolve", body: `{"mediaID":"media-alpha"}`},
		{name: "preview-info", method: http.MethodPost, path: "/api/preview-info", body: `{"mediaID":"media-alpha"}`},
		{name: "group-calibrate", method: http.MethodPost, path: "/api/group/calibrate", body: `{"t1MS":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.method == http.MethodPost {
				req.Header.Set("Content-Type", "application/json")
			}
			req.Header.Set("Authorization", "Bearer "+apiKey)
			req.RemoteAddr = "127.0.0.1:12345"
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s status = %d body=%q, want 403", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}
