package mediahttp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestMediaHTTPRejectsScopedAPIKey(t *testing.T) {
	st := storetest.Open(t)
	authSvc := auth.NewService(st)
	h := NewHandler(st, authSvc, nil, nil, nil)
	_, apiKey, err := st.CreateScopedAPIKey(t.Context(), "read-key", []store.APIScope{store.ScopeReadCatalog}, "", time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateScopedAPIKey: %v", err)
	}
	for _, tc := range []struct {
		name string
		req  *http.Request
		call func(http.ResponseWriter, *http.Request)
	}{
		{
			name: "Artwork",
			req:  httptest.NewRequest(http.MethodGet, "/api/media/artwork/media-alpha/poster", nil),
			call: h.Artwork,
		},
		{
			name: "EntityArtwork",
			req:  httptest.NewRequest(http.MethodGet, "/api/entity/artwork/entity-1/poster", nil),
			call: h.EntityArtwork,
		},
		{
			name: "PlaybackPrewarm",
			req:  httptest.NewRequest(http.MethodPost, "/api/playback-prewarm", strings.NewReader(`{"mediaID":"media-alpha"}`)),
			call: h.PlaybackPrewarm,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.Header.Set("Authorization", "Bearer "+apiKey)
			rec := httptest.NewRecorder()
			tc.call(rec, tc.req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s status = %d body=%q, want 403", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}
