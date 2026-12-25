package mediahttp

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/beamfall/core/internal/artwork"
)

func TestRestrictedArtworkEmitsNoStoreAndNoETag(t *testing.T) {
	handler, svc := newArtworkTestHandler(t)
	writeTestPoster(t, svc, "media-archive")
	upsertTestEntity(t, handler, "library-archive", "entity-archive")
	writeTestEntityPoster(t, svc, "entity-archive")
	mediaVer, _ := svc.ArtworkVersion("media-archive", artwork.SlotPoster)
	entityVer, _ := svc.EntityArtworkVersion("entity-archive", artwork.SlotPoster)

	for _, tc := range []struct {
		name string
		req  *http.Request
		fn   http.HandlerFunc
	}{
		{name: "media", req: artworkRequest("media-archive", "poster?v="+mediaVer), fn: handler.Artwork},
		{name: "entity", req: entityArtworkRequest("entity-archive", "poster?v="+entityVer), fn: handler.EntityArtwork},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.Header.Set("X-Beamfall-Session", "session-revealed")
			rec := httptest.NewRecorder()
			tc.fn(rec, tc.req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", got)
			}
			if got := rec.Header().Get("ETag"); got != "" {
				t.Fatalf("ETag = %q, want empty", got)
			}
		})
	}
}
